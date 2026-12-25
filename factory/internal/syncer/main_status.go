package syncer

// Main-green gate (OSF-134, pipeline.md ADR-P10): the CI state of the branch
// each repo's agents start from, for queue.Gate and the board's banner.

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// mainReadBatch: repos re-read per pass (once a minute), at most 3 GETs each
// plus extra check-run pages.
// ponytail: more than 300 allocated repos are read less often than every
// 15 min; webhooks still cover them.
const mainReadBatch = 20

// mainState judges a commit by its check runs (latest per name): failure as
// soon as one failed, with its link; success once all finished and none was
// cut short; "" when there are none. A cancelled or stale run says nothing
// about the code, so it counts as pending. Commit statuses (the older API)
// aren't read, as in auto-merge.
func mainState(runs []github.CheckRun) (state, url string) {
	if len(runs) == 0 {
		return "", ""
	}
	state = "success"
	for _, r := range runs {
		c := ""
		if r.Status == "completed" && r.Conclusion != nil {
			c = *r.Conclusion
		}
		switch {
		case failing[c]:
			return "failure", r.HTMLURL
		case c != "success" && c != "neutral" && c != "skipped":
			state = "pending"
		}
	}
	return state, ""
}

// mainChecked: a check on branch finished. For every project whose agents
// start from that branch, its state is read afresh. The event is only a
// trigger: one suite isn't the whole commit, events arrive out of order, and
// a fork's branch may be called main too. Errors are logged, not retried:
// the poll catches up.
func (s *Syncer) mainChecked(ctx context.Context, repoID int64, branch, defaultBranch string) {
	if branch == "" {
		return
	}
	projects, err := s.Q.MainProjects(ctx, repoID)
	if err != nil {
		slog.Warn("main status: projects", "repo", repoID, "err", err)
		return
	}
	for _, p := range projects {
		base := defaultBranch
		if p.BaseBranch.Valid {
			base = p.BaseBranch.String
		}
		if branch != base {
			continue
		}
		if err := s.readMain(ctx, p, base); err != nil {
			slog.Warn("main status: read", "repo", repoID, "branch", base, "err", err)
		}
	}
}

// readMain reads the CI state of branch's head from GitHub and stores it;
// branch "" = the repo's default branch.
func (s *Syncer) readMain(ctx context.Context, p store.MainProjectsRow, branch string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := time.Now() // orders concurrent reads (webhook, poll): the later one wins
	repo := github.Repo{InstallationID: p.InstallationID, ID: p.GithubRepoID, Checks: true}
	var err error
	if branch == "" {
		if branch, err = s.GH.DefaultBranch(ctx, repo); err != nil {
			return err
		}
	}
	sha, err := s.GH.BranchSHA(ctx, repo, branch)
	if err != nil {
		return err
	}
	runs, err := s.GH.ListCheckRuns(ctx, repo, sha)
	if err != nil {
		return err
	}
	state, url := mainState(runs)
	var prev *store.MainStatusBeforeRow // what was stored before this read: red that was green then is a regression
	if b, err := s.Q.MainStatusBefore(ctx, store.MainStatusBeforeParams{ProjectID: p.ProjectID, GithubRepoID: p.GithubRepoID}); err == nil {
		prev = &b
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err := s.Q.SetMainStatus(ctx, store.SetMainStatusParams{
		ProjectID: p.ProjectID, GithubRepoID: p.GithubRepoID, Branch: branch, Sha: sha, State: state, Url: url,
		ReadAt: pgtype.Timestamptz{Time: start, Valid: true},
	}); err != nil || state != "failure" {
		return err
	}
	check := "CI"
	for _, r := range runs {
		if r.HTMLURL == url {
			check = r.Name
		}
	}
	return s.mainRed(ctx, p, branch, sha, check, url, prev)
}

// ReadMainsDue re-reads every repo whose state is 15 minutes old, so a missed
// webhook can't leave claims paused (or running) for long. Shares the PR
// poll's rate-limit pause. A failed read keeps the known state and waits its
// turn again.
func (s *Syncer) ReadMainsDue(ctx context.Context) {
	if time.Now().Before(s.prPausedUntil) {
		return
	}
	due, err := s.Q.MainsDueForRead(ctx, mainReadBatch)
	if err != nil {
		slog.Warn("main status: list", "err", err)
		return
	}
	for _, d := range due {
		err := s.readMain(ctx, store.MainProjectsRow(d), d.BaseBranch.String)
		if err == nil {
			continue
		}
		if rateLimited(err) {
			s.prPausedUntil = time.Now().Add(max(backoff(0, err), time.Minute))
			slog.Warn("main status: rate limited", "until", s.prPausedUntil)
			return
		}
		slog.Warn("main status: read", "repo", d.GithubRepoID, "err", err)
		if err := s.Q.TouchMainStatus(ctx, store.TouchMainStatusParams{ProjectID: d.ProjectID, GithubRepoID: d.GithubRepoID}); err != nil {
			slog.Warn("main status: mark", "err", err)
		}
	}
}
