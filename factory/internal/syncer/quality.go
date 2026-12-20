package syncer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Quality stage (docs/architecture/pipeline.md step 6). The factory runs no
// checks: the repo's CI does. A failed check suite or a "changes requested"
// review sends the PR's tasks back to the coding queue with the failure
// attached; after MaxFeedbackRounds a person has to look.

// MaxFeedbackRounds bounds the fix loop: the next failure parks the task in
// the first plain todo column, not actionable.
const MaxFeedbackRounds = 3

var failing = map[string]bool{"failure": true, "timed_out": true, "action_required": true, "startup_failure": true}

func (s *Syncer) ApplyCheckSuite(ctx context.Context, repoID int64, cs github.CheckSuite) error {
	app := cs.App.Slug
	if app == "" {
		app = "ci"
	}
	var conclusion pgtype.Text
	if cs.Status == "completed" && cs.Conclusion != nil {
		conclusion = pgtype.Text{String: *cs.Conclusion, Valid: true}
	}
	for _, pr := range cs.PullRequests {
		n, err := s.Q.UpsertPRCheck(ctx, store.UpsertPRCheckParams{
			GithubRepoID: repoID, PrNumber: int32(pr.Number), App: clip(app, 100), HeadSha: clip(cs.HeadSHA, 64),
			Conclusion: conclusion, UpdatedAt: pgtype.Timestamptz{Time: cs.UpdatedAt, Valid: true},
		})
		if err != nil {
			return err
		}
		if n == 0 || !failing[conclusion.String] { // stale event, or not a failure
			continue
		}
		name := cs.App.Name
		if name == "" {
			name = app
		}
		if err := s.feedback(ctx, repoID, pr.Number, map[string]any{
			"source": "ci", "app": app, "sha": cs.HeadSHA,
			"summary": fmt.Sprintf("%s: %s on %s", name, conclusion.String, short(cs.HeadSHA)),
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) ApplyReview(ctx context.Context, repoID int64, prNumber int, rv github.Review) error {
	state := strings.ToLower(rv.State)
	if state != "approved" && state != "changes_requested" && state != "commented" {
		return nil // dismissed, pending
	}
	if err := s.Q.SetPRReview(ctx, store.SetPRReviewParams{GithubRepoID: repoID, Number: int32(prNumber), ReviewState: pgtype.Text{String: state, Valid: true}}); err != nil {
		return err
	}
	if state != "changes_requested" {
		return nil
	}
	body := ""
	if rv.Body != nil {
		body = clip(*rv.Body, 4000)
	}
	return s.feedback(ctx, repoID, prNumber, map[string]any{
		"source": "review", "reviewer": rv.User.Login, "url": rv.HTMLURL,
		"summary": "Changes requested by @" + rv.User.Login + ":\n" + body,
	})
}

// feedback records detail on every open task the PR is linked to and routes
// it: claimed → the agent is still on it, just recorded; under the round cap
// → first code column; past it → parked for a person.
func (s *Syncer) feedback(ctx context.Context, repoID int64, prNumber int, detail map[string]any) error {
	tasks, err := s.Q.TasksForPR(ctx, store.TasksForPRParams{GithubRepoID: repoID, Number: int32(prNumber)})
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.Category == store.StatusCategoryDone {
			continue
		}
		detail["pr_url"] = t.Url
		err := s.inProject(ctx, t.ProjectID, func(q *store.Queries) error {
			if err := audit.Record(ctx, q, t.ProjectID, t.TaskID, audit.GitHub, "pr.feedback", detail); err != nil {
				return err
			}
			if t.Claimed {
				return nil
			}
			rounds, err := q.CountFeedback(ctx, t.TaskID)
			if err != nil {
				return err
			}
			var to pgtype.UUID
			if rounds > MaxFeedbackRounds {
				if to, err = q.FirstPlainTodoStatus(ctx, t.ProjectID); err == nil {
					err = q.SetTaskNotActionable(ctx, t.TaskID)
				}
			} else {
				to, err = q.FirstRoleStatus(ctx, store.FirstRoleStatusParams{ProjectID: t.ProjectID, AgentRole: store.NullAgentRole{AgentRole: store.AgentRoleCode, Valid: true}})
			}
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // nowhere to route it: the event still shows in the task panel
			} else if err != nil {
				return err
			}
			pos, err := endOf(ctx, q, to)
			if err != nil {
				return err
			}
			_, err = q.MoveTask(ctx, store.MoveTaskParams{Position: pos, ID: t.TaskID, ProjectID: t.ProjectID, StatusID: to})
			return err
		})
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	return nil
}

func short(sha string) string { return sha[:min(len(sha), 7)] }
