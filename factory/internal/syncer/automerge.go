package syncer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/queue"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Auto-merge (OSF-30, pipeline.md ADR-P05). A project's owner opts in and
// sets the criteria; the factory, never an agent, merges a task's PR once all
// of them hold. Everything but the tasks' predicted scope is read from GitHub
// right before the merge, not from pr_checks or review_state.

var blastRank = map[store.BlastRadius]int{store.BlastRadiusLow: 1, store.BlastRadiusMedium: 2, store.BlastRadiusHigh: 3}

// okRun: a finished check run that doesn't block a merge.
var okRun = map[string]bool{"success": true, "neutral": true, "skipped": true}

// mergeCase is everything one auto-merge decision reads.
type mergeCase struct {
	project store.AutoMergeProjectsRow
	tasks   []store.AutoMergeTasksRow
	pull    github.Pull
	files   []string
	runs    []github.CheckRun
	reviews []github.PullReview
}

// blocker says why the PR must not merge; "" means merge it.
func blocker(c mergeCase) string {
	if len(c.tasks) == 0 {
		return "no linked task"
	}
	var touches []string
	for _, t := range c.tasks {
		if !t.BlastRadius.Valid {
			return "a task isn't refined (no blast radius)"
		}
		if blastRank[t.BlastRadius.BlastRadius] > blastRank[c.project.AutoMergeMaxBlast] {
			return "blast radius above the maximum"
		}
		if len(t.Touches) == 0 {
			return "a task has no predicted touches"
		}
		touches = append(touches, t.Touches...)
	}
	base := c.pull.Base.Repo.DefaultBranch // NULL base_branch: the repo's default
	if c.project.BaseBranch.Valid {
		base = c.project.BaseBranch.String
	}
	switch {
	case c.pull.State != "open":
		return "not open"
	case c.pull.Draft:
		return "draft"
	case c.pull.Base.Ref == "" || c.pull.Base.Ref != base:
		return "base isn't the configured base branch"
	case len(c.files) == 0:
		return "no changed files"
	case len(queue.Outside(c.files, touches)) > 0:
		return "changes files outside the predicted touches"
	case queue.Overlaps(c.files, c.project.ProtectedPaths):
		return "changes a protected path"
	case len(c.runs) == 0:
		return "no check runs"
	}
	for _, r := range c.runs {
		if r.HeadSHA != c.pull.Head.SHA || r.Status != "completed" || r.Conclusion == nil || !okRun[*r.Conclusion] {
			return "check " + r.Name + " isn't green"
		}
	}
	latest := map[string]string{} // reviewer → latest deciding review
	for _, r := range c.reviews {
		if st := strings.ToUpper(r.State); st == "APPROVED" || st == "CHANGES_REQUESTED" || st == "DISMISSED" {
			latest[strings.ToLower(r.User.Login)] = st
		}
	}
	approved := false
	for who, st := range latest {
		if st == "CHANGES_REQUESTED" {
			return "changes requested"
		}
		approved = approved || st == "APPROVED" && who != strings.ToLower(c.pull.User.Login)
	}
	if c.project.AutoMergeRequireApproval && !approved {
		return "no approval"
	}
	return ""
}

// errMergedNoAudit: GitHub merged the PR, but its pr.auto_merge event failed.
var errMergedNoAudit = errors.New("auto-merge: merged, but recording pr.auto_merge failed")

// MergeResult is one project's auto-merge decision on one PR: Merged, or
// Blocker (not eligible yet: the criterion that fails), or Err (GitHub or the
// factory failed: reading the PR, or GitHub refused the merge, its status and
// message in the error). Merged comes with Err only for errMergedNoAudit.
type MergeResult struct {
	ProjectID pgtype.UUID
	PR        int
	Merged    bool
	Blocker   string
	Err       error
}

// tryMerge merges the PR for every project that has auto-merge on and whose
// criteria all hold. It only logs failures: GitHub refusing (not mergeable,
// head moved, branch protection, permissions not accepted) or being down must
// not fail the webhook it rides on, whose retry would re-apply it. The next
// webhook re-evaluates.
func (s *Syncer) tryMerge(ctx context.Context, repoID int64, number int) {
	for _, r := range s.EvaluateMerge(ctx, repoID, number) {
		switch {
		case r.Err != nil:
			slog.Warn("auto-merge failed", "repo", repoID, "pr", number, "project", r.ProjectID.String(),
				"status", github.Status(r.Err), "err", r.Err)
		case r.Blocker != "":
			slog.Info("auto-merge: not yet", "repo", repoID, "pr", number, "project", r.ProjectID.String(), "why", r.Blocker)
		case r.Merged:
			slog.Info("auto-merge: merged", "repo", repoID, "pr", number, "project", r.ProjectID.String())
		}
	}
}

// EvaluateMerge decides (and does) the auto-merge of PR number for each
// project of the repo that has auto-merge on and a task linked to that PR;
// projects without a linked task are skipped (no result). Exported for tests.
func (s *Syncer) EvaluateMerge(ctx context.Context, repoID int64, number int) []MergeResult {
	if s.GH == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	projects, err := s.Q.AutoMergeProjects(ctx, repoID)
	if err != nil {
		slog.Warn("auto-merge: projects", "repo", repoID, "err", err)
		return nil
	}
	var out []MergeResult
	for _, p := range projects {
		tasks, err := s.Q.AutoMergeTasks(ctx, store.AutoMergeTasksParams{ProjectID: p.ID, GithubRepoID: repoID, Number: int32(number)})
		if err != nil {
			out = append(out, MergeResult{ProjectID: p.ID, PR: number, Err: fmt.Errorf("auto-merge: linked tasks: %w", err)})
			continue
		}
		if len(tasks) == 0 { // not this project's PR (not linked to a task): skip the GitHub reads
			continue
		}
		repo := github.Repo{InstallationID: p.InstallationID, ID: repoID, Merge: true}
		r := MergeResult{ProjectID: p.ID, PR: number}
		r.Blocker, r.Err = s.mergeIfClean(ctx, repo, number, mergeCase{project: p, tasks: tasks})
		r.Merged = r.Blocker == "" && (r.Err == nil || errors.Is(r.Err, errMergedNoAudit))
		if err := s.Q.SetAutoMergeBlocker(ctx, store.SetAutoMergeBlockerParams{ProjectID: p.ID, GithubRepoID: repoID,
			Number: int32(number), Blocker: blockerText(r)}); err != nil {
			slog.Warn("auto-merge: store blocker", "repo", repoID, "pr", number, "project", p.ID.String(), "err", err)
		}
		out = append(out, r)
	}
	return out
}

// blockerText: what the board shows for r (OSF-95); NULL once merged.
func blockerText(r MergeResult) pgtype.Text {
	switch {
	case r.Merged:
		return pgtype.Text{}
	case r.Blocker != "":
		return pgtype.Text{String: r.Blocker, Valid: true}
	case github.Status(r.Err) != 0:
		return pgtype.Text{String: fmt.Sprintf("GitHub answered %d (retried on the next event)", github.Status(r.Err)), Valid: true}
	}
	return pgtype.Text{String: "couldn't be checked (retried on the next event)", Valid: true}
}

// mergeIfClean: why the PR can't merge yet, or the error reading or merging
// it; both empty: merged and audited.
func (s *Syncer) mergeIfClean(ctx context.Context, repo github.Repo, number int, c mergeCase) (why string, err error) {
	if c.pull, err = s.GH.GetPull(ctx, repo, number); err != nil {
		return "", fmt.Errorf("auto-merge: read PR: %w", err)
	}
	if c.files, err = s.GH.ListPullFiles(ctx, repo, number); err != nil {
		return "", fmt.Errorf("auto-merge: list PR files: %w", err)
	}
	if c.runs, err = s.GH.ListCheckRuns(ctx, repo, c.pull.Head.SHA); err != nil {
		return "", fmt.Errorf("auto-merge: list check runs: %w", err)
	}
	if c.reviews, err = s.GH.ListReviews(ctx, repo, number); err != nil {
		return "", fmt.Errorf("auto-merge: list reviews: %w", err)
	}
	if why := blocker(c); why != "" {
		return why, nil
	}
	if err := s.GH.MergePull(ctx, repo, number, c.pull.Head.SHA, string(c.project.AutoMergeMethod)); err != nil {
		return "", fmt.Errorf("auto-merge: merge %s: %w", c.pull.Head.SHA, err)
	}
	checks := make([]map[string]string, len(c.runs))
	for i, r := range c.runs {
		checks[i] = map[string]string{"name": r.Name, "conclusion": *r.Conclusion}
	}
	blast := make([]string, len(c.tasks))
	for i, t := range c.tasks {
		blast[i] = string(t.BlastRadius.BlastRadius)
	}
	slices.Sort(blast)
	detail := map[string]any{"repo_id": repo.ID, "pr": number, "sha": c.pull.Head.SHA, "method": c.project.AutoMergeMethod,
		"checks": checks, "blast_radius": slices.Compact(blast), "files": c.files}
	ids := make([]string, len(c.tasks))
	for i, t := range c.tasks {
		ids[i] = t.ID.String()
	}
	detail["tasks"] = ids
	// one event, on the first task; the rest are listed
	if err := s.inProject(ctx, c.project.ID, func(q *store.Queries) error {
		return audit.Record(ctx, q, c.project.ID, c.tasks[0].ID, audit.GitHub, "pr.auto_merge", detail)
	}); err != nil {
		return "", fmt.Errorf("%w: %w", errMergedNoAudit, err)
	}
	return "", nil
}
