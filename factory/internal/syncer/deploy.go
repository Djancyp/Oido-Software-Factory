package syncer

// Deploy signals (OSF-128, board.md ADR-B10): GitHub deployment_status
// events move merged tasks on through the release columns. A column's
// deploy_env names the environment whose successful deployments move
// tasks into it ("staging" → On staging, "production" → Released).

import (
	"context"
	"errors"
	"log/slog"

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

// ApplyDeployment records one deployment state for every project that has
// the repo and maps the environment to a column; nothing happens for
// projects that map no column to it. On success it moves each task whose
// merged PR's merge commit the deployed SHA contains into that column; on
// failure or error it records a deploy.failed event on those tasks and
// moves nothing. Only forward: a task is moved only out of an active column
// that sits before the target. close_on = manual projects record the
// event but are never moved (a person moves them).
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
	var matched []pgtype.UUID
	if act {
		// GitHub calls outside the project lock: board writes don't wait on them.
		repo := github.Repo{InstallationID: p.InstallationID, ID: repoID, Deploy: true}
		matched, err = s.shippedTasks(ctx, repo, p, d.SHA)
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
		for _, taskID := range matched {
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
			detail := map[string]any{"environment": d.Environment, "sha": d.SHA, "state": state, "deployment": d.ID, "url": url}
			if deployFailed(state) {
				if err := audit.Record(ctx, q, p.ProjectID, taskID, audit.GitHub, "deploy.failed", detail); err != nil {
					return err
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
		return nil
	})
}

// shippedTasks returns the candidate tasks (in an active column before the
// target, with a PR merged in this repo) whose merge commit deployed
// contains. Never by name or title: only commit ancestry, through the
// compare API, once per distinct merge commit.
func (s *Syncer) shippedTasks(ctx context.Context, repo github.Repo, p store.DeployProjectsRow, deployed string) ([]pgtype.UUID, error) {
	cands, err := s.Q.DeployCandidates(ctx, store.DeployCandidatesParams{ProjectID: p.ProjectID, GithubRepoID: repo.ID, Before: p.Position})
	if err != nil {
		return nil, err
	}
	verdict := map[string]bool{}
	var out []pgtype.UUID
	added := map[pgtype.UUID]bool{}
	for _, c := range cands {
		if added[c.TaskID] {
			continue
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
			if err := s.Q.SetMergeSha(ctx, store.SetMergeShaParams{GithubRepoID: repo.ID, Number: c.Number, MergeSha: pgtype.Text{String: sha, Valid: true}}); err != nil {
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
		if ok {
			added[c.TaskID] = true
			out = append(out, c.TaskID)
		}
	}
	return out, nil
}
