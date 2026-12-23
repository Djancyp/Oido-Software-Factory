package syncer

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/notify"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Quality stage (docs/architecture/pipeline.md section 5, step 6). The
// factory runs no checks: the repo's CI does (ADR-P04). Each check run is
// sorted into static (lint, types, SAST) or dynamic (tests, coverage, DAST)
// by its name, or other (ADR-P07). A failed check or a "changes requested"
// review sends the PR's tasks back to the coding queue with the failure
// attached; after MaxFeedbackRounds a person has to look.

// MaxFeedbackRounds bounds the fix loop: the next failure parks the task in
// the first plain todo column, not actionable.
const MaxFeedbackRounds = 3

var failing = map[string]bool{"failure": true, "timed_out": true, "action_required": true, "startup_failure": true}

// Default categories: a word of the check run's name or app slug. First
// word that matches wins; a project overrides by name (check_categories).
var categoryWords = map[string]string{}

func init() {
	for _, w := range strings.Fields("lint lints linter eslint golangci vet fmt gofmt prettier format typecheck tsc types mypy pyright clippy staticcheck codeql semgrep sast gosec gitleaks sonar sonarcloud sonarqube") {
		categoryWords[w] = "static"
	}
	for _, w := range strings.Fields("test tests jest vitest pytest coverage codecov e2e playwright cypress integration dast zap") {
		categoryWords[w] = "dynamic"
	}
}

func classify(name, app string) string {
	words := strings.FieldsFunc(strings.ToLower(name+" "+app), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, w := range words {
		if c, ok := categoryWords[w]; ok {
			return c
		}
	}
	return "other"
}

// check is one check suite (name "") or check run, as pr_checks keeps it.
type check struct {
	app, appName, name, url, sha, status string
	conclusion                           *string
	at                                   time.Time
	prs                                  []github.CheckPR
}

func (s *Syncer) ApplyCheckSuite(ctx context.Context, repoID int64, cs github.CheckSuite, delivery string) error {
	return s.applyCheck(ctx, repoID, delivery, check{app: cs.App.Slug, appName: cs.App.Name, sha: cs.HeadSHA, status: cs.Status,
		conclusion: cs.Conclusion, at: cs.UpdatedAt, prs: cs.PullRequests})
}

func (s *Syncer) ApplyCheckRun(ctx context.Context, repoID int64, cr github.CheckRun, delivery string) error {
	at := cr.StartedAt
	if cr.CompletedAt != nil {
		at = *cr.CompletedAt
	}
	return s.applyCheck(ctx, repoID, delivery, check{app: cr.App.Slug, appName: cr.App.Name, name: clip(cr.Name, 200), url: clip(cr.HTMLURL, 500),
		sha: cr.HeadSHA, status: cr.Status, conclusion: cr.Conclusion, at: at, prs: cr.PullRequests})
}

func (s *Syncer) applyCheck(ctx context.Context, repoID int64, delivery string, c check) error {
	app := c.app
	if app == "" {
		app = "ci"
	}
	category := classify(c.name, app)
	var conclusion pgtype.Text
	if c.status == "completed" && c.conclusion != nil {
		conclusion = pgtype.Text{String: *c.conclusion, Valid: true}
	}
	for _, pr := range c.prs {
		n, err := s.Q.UpsertPRCheck(ctx, store.UpsertPRCheckParams{
			GithubRepoID: repoID, PrNumber: int32(pr.Number), App: clip(app, 100), Name: c.name, Category: category, Url: c.url,
			HeadSha: clip(c.sha, 64), Conclusion: conclusion, UpdatedAt: pgtype.Timestamptz{Time: c.at, Valid: true},
		})
		if err != nil {
			return err
		}
		if n == 0 || !failing[conclusion.String] { // stale event, or not a failure
			continue
		}
		// One failure per push and category is enough to send the task back.
		// ponytail: dedup uses the default category, not a project's override.
		var fed bool
		if c.name == "" {
			fed, err = s.Q.HasCheckRuns(ctx, store.HasCheckRunsParams{GithubRepoID: repoID, PrNumber: int32(pr.Number), HeadSha: clip(c.sha, 64)})
		} else {
			fed, err = s.Q.OtherCheckFailed(ctx, store.OtherCheckFailedParams{GithubRepoID: repoID, PrNumber: int32(pr.Number),
				HeadSha: clip(c.sha, 64), Category: category, App: clip(app, 100), Name: c.name})
		}
		if err != nil {
			return err
		} else if fed {
			continue
		}
		label := c.appName
		if label == "" {
			label = app
		}
		if c.name != "" {
			label = c.name + " (" + label + ")"
		}
		detail := map[string]any{"source": "ci", "app": app, "sha": c.sha,
			"summary": fmt.Sprintf("%s: %s on %s", label, conclusion.String, short(c.sha))}
		if c.name != "" {
			detail["check"] = c.name
		}
		if c.url != "" {
			detail["url"] = c.url
		}
		if err := s.feedback(ctx, repoID, pr.Number, c.name, category, delivery, detail); err != nil {
			return err
		}
	}
	return nil
}

func (s *Syncer) ApplyReview(ctx context.Context, repoID int64, prNumber int, rv github.Review, delivery string) error {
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
	return s.feedback(ctx, repoID, prNumber, "", "", delivery, map[string]any{
		"source": "review", "reviewer": rv.User.Login, "url": rv.HTMLURL,
		"summary": "Changes requested by @" + rv.User.Login + ":\n" + body,
	})
}

// feedback records detail on every open task the PR is linked to and routes
// it: claimed → the agent is still on it, just recorded; under the round cap
// → first code column; past it → parked for a person. category ("" for a
// review) is the check's default; the task's project may override it by
// checkName, and a static or dynamic one leads the summary.
// delivery (X-GitHub-Delivery, "" = none) makes a replayed event a no-op per
// task: the mark shares the task's transaction with the effects, so a failed
// attempt leaves none and its retry applies them.
func (s *Syncer) feedback(ctx context.Context, repoID int64, prNumber int, checkName, category, delivery string, detail map[string]any) error {
	tasks, err := s.Q.TasksForPR(ctx, store.TasksForPRParams{GithubRepoID: repoID, Number: int32(prNumber), CheckName: checkName})
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if t.Category == store.StatusCategoryDone {
			continue
		}
		detail := maps.Clone(detail)
		detail["pr_url"] = t.Url
		if category != "" {
			cat := category
			if t.CheckCategory != "" {
				cat = t.CheckCategory
			}
			detail["category"] = cat
			if cat != "other" {
				detail["summary"] = cat + " check failed: " + detail["summary"].(string)
			}
		}
		err := s.inProject(ctx, t.ProjectID, func(q *store.Queries) error {
			if delivery != "" {
				if n, err := q.MarkDelivery(ctx, store.MarkDeliveryParams{DeliveryID: delivery, TaskID: t.TaskID}); err != nil {
					return err
				} else if n == 0 {
					return nil // replayed: already applied
				}
			}
			if err := audit.Record(ctx, q, t.ProjectID, t.TaskID, audit.GitHub, "pr.feedback", detail); err != nil {
				return err
			}
			if err := notify.Fanout(ctx, q, t.ProjectID, t.TaskID, "pr.feedback", detail, audit.GitHub); err != nil {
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
			pos, err := topOf(ctx, q, to)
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
