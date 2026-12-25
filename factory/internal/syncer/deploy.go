package syncer

// Deploy signals (OSF-128, board.md ADR-B10): GitHub deployment_status
// events move merged tasks on through the release columns. A column's
// deploy_env names the environment whose successful deployments move
// tasks into it ("staging" → On staging, "production" → Released).

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// maxDeployCompares caps the compare calls one deployment may cost a
// project. ponytail: tasks waiting past the cap are matched by the next
// deployment (a later SHA ships everything an earlier one did).
const maxDeployCompares = 100

// shipped reports whether a compare base...head status means base (a
// task's merge commit) is part of head (the deployed commit).
func shipped(compareStatus string) bool {
	return compareStatus == "identical" || compareStatus == "ahead"
}

// rateLimited: GitHub's rate limit (403/429 with a reset), as the PR poll
// reads it (ReconcilePRsDue).
func rateLimited(err error) bool {
	var ae *github.APIError
	return errors.As(err, &ae) && (ae.RetryAfter > 0 || ae.Status == 429)
}

// deployFailed: a deployment that did not ship (inactive just means a newer
// deployment replaced it).
func deployFailed(state string) bool {
	return state == "failure" || state == "error"
}

// isRelease: a successful deployment to production, meaning an environment
// named production (or prod), or one the project maps to a done column.
func isRelease(state, environment string, target store.StatusCategory) bool {
	if state != "success" {
		return false
	}
	env := strings.ToLower(environment)
	return target == store.StatusCategoryDone || env == "production" || env == "prod"
}

// createRelease writes the release notes of one production deployment
// (board.md ADR-B11): the release, and a link to each shipped task that no
// earlier release has.
func createRelease(ctx context.Context, q *store.Queries, projectID pgtype.UUID, repoID int64, repoName string, d github.Deployment, url string, tasks []shippedTask) error {
	prev, err := q.PreviousSha(ctx, store.PreviousShaParams{ProjectID: projectID, GithubRepoID: repoID, Sha: d.SHA, Environment: d.Environment})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	id, err := q.CreateRelease(ctx, store.CreateReleaseParams{
		ProjectID: projectID, GithubRepoID: repoID, DeploymentID: d.ID, Repo: repoName,
		Sha: d.SHA, PreviousSha: pgtype.Text{String: prev, Valid: prev != ""}, Url: url,
	})
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if err := q.AddReleaseTask(ctx, store.AddReleaseTaskParams{ID: t.id, ProjectID: projectID, ReleaseID: id, Prs: t.prs}); err != nil {
			return err
		}
	}
	return nil
}

// ApplyDeployment records one deployment state for every project that has
// the repo and maps the environment to a column; nothing happens for
// projects that map no column to it. On success it moves each task whose
// merged PR's merge commit the deployed SHA contains into that column; on
// failure or error it records a deploy.failed event on those tasks and
// moves nothing. Only forward: a task is moved only out of an active column
// that sits before the target. close_on = manual projects record the
// event but are never moved (a person moves them). A successful production
// deployment also creates a release (isRelease, createRelease).
//
// Replay (GitHub redelivery, retry queue): the deployment row is unique per
// project, deployment and state, so a replay finds it and changes nothing.
// A rate-limited compare drops the event for that project (logged, nothing
// recorded): the next deployment to the environment ships a superset and
// catches the task up, like the 15 min PR poll waits out a limit.
func (s *Syncer) ApplyDeployment(ctx context.Context, repoID int64, repoName string, d github.Deployment, state, url, delivery string) error {
	if d.ID == 0 || d.SHA == "" || d.Environment == "" || state == "" {
		return nil
	}
	projects, err := s.Q.DeployProjects(ctx, store.DeployProjectsParams{GithubRepoID: repoID, Environment: d.Environment})
	if err != nil {
		return err
	}
	for _, p := range projects {
		if err := s.applyDeployment(ctx, p, repoID, repoName, d, state, url, delivery); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
}

func (s *Syncer) applyDeployment(ctx context.Context, p store.DeployProjectsRow, repoID int64, repoName string, d github.Deployment, state, url, delivery string) error {
	seen, err := s.Q.DeploymentSeen(ctx, store.DeploymentSeenParams{ProjectID: p.ProjectID, GithubRepoID: repoID, DeploymentID: d.ID, State: state})
	if err != nil || seen {
		return err // a replay: no GitHub calls either
	}
	act := state == "success" || deployFailed(state)
	release := isRelease(state, d.Environment, p.Category)
	var matched []shippedTask
	if act {
		// GitHub calls outside the project lock: board writes don't wait on them.
		repo := github.Repo{InstallationID: p.InstallationID, ID: repoID, Deploy: true}
		matched, err = s.shippedTasks(ctx, repo, p, d.SHA, release)
		if rateLimited(err) {
			slog.Warn("deploy: rate limited; a later deployment catches up", "repo", repoName, "deployment", d.ID, "err", err)
			return nil
		} else if err != nil {
			return err
		}
	}
	return s.inProject(ctx, p.ProjectID, func(q *store.Queries) error {
		n, err := q.RecordDeployment(ctx, store.RecordDeploymentParams{
			ProjectID: p.ProjectID, GithubRepoID: repoID, DeploymentID: d.ID, Repo: repoName,
			Environment: d.Environment, Sha: d.SHA, State: state, Url: url, DeliveryID: delivery,
		})
		if err != nil || n == 0 {
			return err // n == 0: applied meanwhile
		}
		if release {
			if err := createRelease(ctx, q, p.ProjectID, repoID, repoName, d, url, matched); err != nil {
				return err
			}
		}
		var culprits []suspect // deploy failed: the merged tasks it was to ship
		for _, t := range matched {
			taskID := t.id
			col, err := q.TaskColumn(ctx, store.TaskColumnParams{ID: taskID, ProjectID: p.ProjectID})
			if errors.Is(err, pgx.ErrNoRows) {
				continue // deleted or archived meanwhile
			} else if err != nil {
				return err
			}
			// forward only, and only what is still in flight
			if col.Category != store.StatusCategoryActive || col.Position >= p.Position {
				continue
			}
			// failed QA: back with an agent, the merged code isn't what ships it
			if failed, err := q.QAFailed(ctx, taskID); err != nil {
				return err
			} else if failed {
				continue
			}
			detail := map[string]any{"environment": d.Environment, "sha": d.SHA, "state": state, "deployment": d.ID, "url": url}
			if deployFailed(state) {
				if err := audit.Record(ctx, q, p.ProjectID, taskID, audit.GitHub, "deploy.failed", detail); err != nil {
					return err
				}
				pr, err := q.TaskMergedPR(ctx, store.TaskMergedPRParams{TaskID: taskID, GithubRepoID: repoID})
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				} else if err == nil {
					culprits = append(culprits, suspect{taskID, pr.Number, pr.Title, pr.Url, pr.MergeSha})
				}
				continue
			}
			if p.CloseOn != "manual" {
				if err := moveTask(ctx, q, p.ProjectID, taskID, p.StatusID, p.Category); err != nil {
					return err
				}
				detail["to"] = p.StatusName
			}
			if err := audit.Record(ctx, q, p.ProjectID, taskID, audit.GitHub, "deploy.shipped", detail); err != nil {
				return err
			}
		}
		if len(culprits) == 0 {
			return nil
		}
		return fileRegression(ctx, q, p.ProjectID, regressionSource{repoID: repoID, repo: repoName, kind: "deploy", sha: d.SHA, branch: d.Environment,
			check: "deploy to " + d.Environment, url: url, exact: true, culprits: culprits})
	})
}

// shippedTask: a task a deployment contains, with its PRs that are in it.
type shippedTask struct {
	id  pgtype.UUID
	prs []int32
}

// shippedTasks returns the candidate tasks (in an active column before the
// target, with a PR merged in this repo; for a release also those no release
// has yet) of which deployed contains a merge commit. Never by name or title:
// only commit ancestry, through the compare API, once per distinct merge
// commit.
func (s *Syncer) shippedTasks(ctx context.Context, repo github.Repo, p store.DeployProjectsRow, deployed string, release bool) ([]shippedTask, error) {
	cands, err := s.Q.DeployCandidates(ctx, store.DeployCandidatesParams{ProjectID: p.ProjectID, GithubRepoID: repo.ID, Before: p.Position, Release: release})
	if err != nil {
		return nil, err
	}
	verdict := map[string]bool{}
	var out []shippedTask
	added := map[pgtype.UUID]int{} // task → its index in out
	for _, c := range cands {
		i, seen := added[c.TaskID]
		if seen && !release {
			continue // only release notes need every PR
		}
		sha := c.MergeSha
		if sha == "" { // merged before merge_sha was stored: read it once
			pr, err := s.GH.GetPullRequest(ctx, repo, int(c.Number))
			if rateLimited(err) {
				return nil, err
			} else if st := github.Status(err); st == 404 || st == 403 {
				continue
			} else if err != nil {
				return nil, err
			}
			if !pr.Merged || pr.MergeCommitSHA == "" {
				continue
			}
			sha = pr.MergeCommitSHA
			if err := s.Q.SetMergeSha(ctx, store.SetMergeShaParams{GithubRepoID: repo.ID, Number: c.Number, MergeSha: pgtype.Text{String: sha, Valid: true},
				MergedBy: pgtype.Text{String: pr.Merger(), Valid: pr.Merger() != ""}}); err != nil {
				return nil, err
			}
		}
		ok, known := verdict[sha]
		if !known {
			if len(verdict) >= maxDeployCompares {
				slog.Warn("deploy: compare cap reached; the rest wait for the next deployment", "repo", repo.ID, "cap", maxDeployCompares)
				break
			}
			status, err := s.GH.Compare(ctx, repo, sha, deployed)
			if rateLimited(err) {
				return nil, err
			} else if st := github.Status(err); st == 404 || st == 422 {
				status = "" // a commit GitHub doesn't know (force-pushed away): not shipped
			} else if err != nil {
				return nil, err
			}
			ok = shipped(status)
			verdict[sha] = ok
		}
		switch {
		case ok && seen:
			out[i].prs = append(out[i].prs, c.Number)
		case ok:
			added[c.TaskID] = len(out)
			out = append(out, shippedTask{id: c.TaskID, prs: []int32{c.Number}})
		}
	}
	return out, nil
}
