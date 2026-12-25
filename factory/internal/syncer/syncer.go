// Package syncer keeps project boards and GitHub issues in step
// (docs/architecture/github-issues.md). It applies issue events (RabbitMQ,
// ADR-I01), pushes queued board edits (outbox, ADR-I03) and reconciles each
// synced repo periodically (ADR-I06). Every write runs under the project row
// lock the board API also takes.
package syncer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/ghsync"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

type Syncer struct {
	DB *pgxpool.Pool
	Q  *store.Queries
	GH *github.Client

	kick chan struct{}

	prPausedUntil time.Time // PR reconcile and the main status poll wait out a GitHub rate limit; only Run's goroutine touches it
}

func New(db *pgxpool.Pool, gh *github.Client) *Syncer {
	return &Syncer{DB: db, Q: store.New(db), GH: gh, kick: make(chan struct{}, 1)}
}

// Kick wakes the push/reconcile loop now (after an API change).
func (s *Syncer) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Run pushes the outbox and reconciles due repos until ctx ends.
func (s *Syncer) Run(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	lastReconcile := time.Time{}
	for {
		for {
			ok, err := s.PushOne(ctx)
			if err != nil {
				slog.Warn("issue push failed", "err", err)
			}
			if !ok || ctx.Err() != nil {
				break
			}
		}
		if time.Since(lastReconcile) > time.Minute || len(s.kick) > 0 {
			lastReconcile = time.Now()
			s.ReconcileDue(ctx)
			s.ReconcilePRsDue(ctx)
			s.ReadMainsDue(ctx)
			if n, err := s.Q.PruneDeliveries(ctx); err != nil {
				slog.Warn("prune processed deliveries", "err", err)
			} else if n > 0 {
				slog.Info("pruned processed deliveries", "rows", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.kick:
			lastReconcile = time.Time{}
		}
	}
}

// ---- applying GitHub → board

// ApplyIssue mirrors one issue (from a webhook or a listing) onto the board.
// No-op for repos without sync. action "deleted" deletes the linked task;
// "transferred" unlinks it. Issues whose task was deleted on the board are
// not re-imported.
func (s *Syncer) ApplyIssue(ctx context.Context, repoID int64, is github.Issue, action string) error {
	if is.PullRequest != nil {
		return nil
	}
	rs, err := s.Q.SyncedRepo(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	} else if err != nil {
		return err
	}
	return s.inProject(ctx, rs.ProjectID, func(q *store.Queries) error {
		link, err := q.GetLinkByIssue(ctx, store.GetLinkByIssueParams{GithubRepoID: repoID, IssueNumber: int32(is.Number)})
		linked := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if action == "deleted" || action == "transferred" { // gone from this repo: forget a board delete
			if err := q.UnignoreIssue(ctx, store.UnignoreIssueParams{GithubRepoID: repoID, IssueNumber: int32(is.Number)}); err != nil {
				return err
			}
		}
		switch {
		case action == "deleted":
			if linked {
				if err := audit.Record(ctx, q, rs.ProjectID, link.TaskID, audit.GitHub, "issue.deleted", map[string]any{"issue": is.Number}); err != nil {
					return err
				}
				return q.DeleteTaskByID(ctx, link.TaskID)
			}
			return nil
		case action == "transferred":
			if linked {
				if err := audit.Record(ctx, q, rs.ProjectID, link.TaskID, audit.GitHub, "issue.transferred", map[string]any{"issue": is.Number}); err != nil {
					return err
				}
				return q.DeleteLink(ctx, link.TaskID)
			}
			return nil
		case !linked:
			if is.State != "open" { // closed issues are imported only once linked
				return nil
			}
			// its task was deleted on the board (ADR-I07)
			if ignored, err := q.IssueIgnored(ctx, store.IssueIgnoredParams{GithubRepoID: repoID, IssueNumber: int32(is.Number)}); err != nil || ignored {
				return err
			}
			return s.importIssue(ctx, q, rs, is)
		case is.UpdatedAt.Before(link.RemoteUpdatedAt.Time): // out-of-order delivery
			return nil
		}
		var snap ghsync.Fields
		if err := json.Unmarshal(link.Snapshot, &snap); err != nil {
			return err
		}
		local, err := localFields(ctx, q, link.TaskID)
		if err != nil {
			return err
		}
		remote := remoteFields(is)
		r := ghsync.Merge(snap, local, remote)
		closedOK, err := applyLocal(ctx, q, rs.ProjectID, link.TaskID, r, labelColors(is))
		if err != nil {
			return err
		}
		if changed := localChanges(r.Local); len(changed) > 0 {
			if err := audit.Record(ctx, q, rs.ProjectID, link.TaskID, audit.GitHub, "issue.updated", map[string]any{"issue": is.Number, "fields": changed}); err != nil {
				return err
			}
		}
		next := remote
		if !closedOK { // see applyLocal: keep the push from undoing GitHub's state
			next.Closed = local.Closed
		}
		if err := saveLink(ctx, q, link.TaskID, rs.ProjectID, repoID, is, next); err != nil {
			return err
		}
		if err := syncBlockers(ctx, q, rs, link.TaskID, is); err != nil {
			return err
		}
		if !r.Remote.Empty() { // board had unpushed edits: push them
			return q.EnqueuePush(ctx, link.TaskID)
		}
		return nil
	})
}

// importIssue creates a task for an open, unlinked issue at the end of the
// first open status.
func (s *Syncer) importIssue(ctx context.Context, q *store.Queries, rs store.SyncedRepoRow, is github.Issue) error {
	sid, err := q.FirstStatusFor(ctx, store.FirstStatusForParams{ProjectID: rs.ProjectID, Closed: false})
	if errors.Is(err, pgx.ErrNoRows) { // only 'done' statuses: use the first one
		sid, err = q.FirstStatusFor(ctx, store.FirstStatusForParams{ProjectID: rs.ProjectID, Closed: true})
	}
	if err != nil {
		return err
	}
	num, err := q.NextTaskNumberByID(ctx, rs.ProjectID)
	if err != nil {
		return err
	}
	pos, err := topOf(ctx, q, sid)
	if err != nil {
		return err
	}
	remote := remoteFields(is)
	t, err := q.CreateTask(ctx, store.CreateTaskParams{
		ProjectID: rs.ProjectID, Number: num, StatusID: sid, Position: pos,
		Title: clip(remote.Title, 500), Description: clip(remote.Body, 100_000), Priority: store.TaskPriorityNone,
	})
	if err != nil {
		return err
	}
	if err := setTags(ctx, q, rs.ProjectID, t.ID, remote.Labels, labelColors(is)); err != nil {
		return err
	}
	if err := saveLink(ctx, q, t.ID, rs.ProjectID, rs.GithubRepoID, is, remote); err != nil {
		return err
	}
	if err := audit.Record(ctx, q, rs.ProjectID, t.ID, audit.GitHub, "issue.imported", map[string]any{"issue": is.Number, "url": is.HTMLURL}); err != nil {
		return err
	}
	return syncBlockers(ctx, q, rs, t.ID, is)
}

// syncBlockers mirrors "blocked by #N" / "depends on #N" in the issue body
// onto the board as github-sourced dependencies: adds the ones named (if
// #N is linked here and no cycle forms), removes github-sourced ones no
// longer named. Edges a person or triage added are never touched.
// ponytail: a blocker issue not imported yet is skipped until the blocked
// issue's next event or reconcile; scan backwards on import if that bites.
func syncBlockers(ctx context.Context, q *store.Queries, rs store.SyncedRepoRow, taskID pgtype.UUID, is github.Issue) error {
	body := ""
	if is.Body != nil {
		body = *is.Body
	}
	want := map[pgtype.UUID]bool{}
	for _, n := range ghsync.BlockedBy(body, rs.FullName) {
		l, err := q.GetLinkByIssue(ctx, store.GetLinkByIssueParams{GithubRepoID: rs.GithubRepoID, IssueNumber: int32(n)})
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (l.ProjectID != rs.ProjectID || l.TaskID == taskID) {
			continue
		} else if err != nil {
			return err
		}
		want[l.TaskID] = true
	}
	have, err := q.GithubBlockers(ctx, taskID)
	if err != nil {
		return err
	}
	for _, b := range have {
		if !want[b] {
			if err := q.DeleteDependency(ctx, store.DeleteDependencyParams{TaskID: taskID, BlockerID: b}); err != nil {
				return err
			}
		}
		delete(want, b)
	}
	for b := range want {
		if cycle, err := q.WouldCycle(ctx, store.WouldCycleParams{TaskID: taskID, BlockerID: b}); err != nil {
			return err
		} else if cycle {
			slog.Info("issue dependency skipped: would form a cycle", "repo", rs.FullName, "issue", is.Number)
			continue
		}
		if _, err := q.AddDependency(ctx, store.AddDependencyParams{ProjectID: rs.ProjectID, TaskID: taskID, BlockerID: b, Source: "github"}); err != nil {
			return err
		}
	}
	return nil
}

// applyLocal writes the task side of a merge. closedOK is false when the
// board has no status for the wanted state (no 'done' column, say); the
// caller then records the task's actual state in the snapshot, so the next
// push doesn't reopen/close the issue to match the board.
func applyLocal(ctx context.Context, q *store.Queries, projectID, taskID pgtype.UUID, r ghsync.Result, colors map[string]string) (closedOK bool, err error) {
	c, m := r.Local, r.Merged
	if c.Title != nil || c.Body != nil {
		if err := q.SetTaskText(ctx, store.SetTaskTextParams{ID: taskID, Title: clip(m.Title, 500), Description: clip(m.Body, 100_000)}); err != nil {
			return false, err
		}
	}
	if c.Labels != nil {
		if err := setTags(ctx, q, projectID, taskID, m.Labels, colors); err != nil {
			return false, err
		}
	}
	if c.Closed == nil {
		return true, nil
	}
	sid, err := q.FirstStatusFor(ctx, store.FirstStatusForParams{ProjectID: projectID, Closed: m.Closed})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	pos, err := topOf(ctx, q, sid)
	if err != nil {
		return false, err
	}
	_, err = q.MoveTask(ctx, store.MoveTaskParams{Position: pos, ID: taskID, ProjectID: projectID, StatusID: sid})
	return err == nil, err
}

// localChanges names the fields a GitHub edit changed on the board.
func localChanges(c ghsync.Changes) []string {
	out := []string{}
	if c.Title != nil {
		out = append(out, "title")
	}
	if c.Body != nil {
		out = append(out, "description")
	}
	if c.Labels != nil {
		out = append(out, "labels")
	}
	if c.Closed != nil {
		out = append(out, map[bool]string{true: "closed", false: "reopened"}[*c.Closed])
	}
	return out
}

// prAction: "" before = first seen (linked); else the new state.
func prAction(before, state string) string {
	if before == "" {
		return "linked"
	}
	return state // open (reopened) | closed | merged
}

// ---- pushing board → GitHub

// PushOne pushes one due outbox entry. ok=false when none is due.
func (s *Syncer) PushOne(ctx context.Context) (ok bool, err error) {
	lease, err := s.Q.LeasePush(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := s.push(ctx, lease.TaskID); err != nil {
		retry := backoff(lease.Attempts, err)
		if ferr := s.Q.PushFailed(ctx, store.PushFailedParams{TaskID: lease.TaskID, Error: friendly(err), RetrySecs: retry.Seconds()}); ferr != nil {
			return true, errors.Join(err, ferr)
		}
		return true, fmt.Errorf("task %s: %w (retry in %s)", lease.TaskID, err, retry)
	}
	return true, nil
}

// push holds the project lock across the GitHub calls, so the merge base
// can't move underneath it. ponytail: blocks board writes on that project
// for one GET+PATCH (~1 s); split into lease/merge/commit if that hurts.
func (s *Syncer) push(ctx context.Context, taskID pgtype.UUID) error {
	link, err := s.Q.GetLinkByTask(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // unlinked meanwhile; outbox row went with it
	} else if err != nil {
		return err
	}
	rs, err := s.Q.SyncedRepo(ctx, link.GithubRepoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Q.DeletePush(ctx, taskID) // sync turned off
	} else if err != nil {
		return err
	}
	repo := github.Repo{InstallationID: rs.InstallationID, ID: rs.GithubRepoID}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return s.inProject(ctx, rs.ProjectID, func(q *store.Queries) error {
		link, err := q.GetLinkByTask(ctx, taskID) // re-read under the lock
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		is, err := s.GH.GetIssue(ctx, repo, int(link.IssueNumber))
		if st := github.Status(err); st == 404 || st == 410 {
			return q.DeleteLink(ctx, taskID) // issue gone: task stays, unlinked
		} else if err != nil {
			return err
		}
		var snap ghsync.Fields
		if err := json.Unmarshal(link.Snapshot, &snap); err != nil {
			return err
		}
		local, err := localFields(ctx, q, taskID)
		if err != nil {
			return err
		}
		r := ghsync.Merge(snap, local, remoteFields(is))
		closedOK, err := applyLocal(ctx, q, rs.ProjectID, taskID, r, labelColors(is))
		if err != nil {
			return err
		}
		if !r.Remote.Empty() {
			if r.Remote.Labels != nil {
				colors, err := tagColors(ctx, q, taskID)
				if err != nil {
					return err
				}
				for _, name := range r.Merged.Labels {
					if err := s.GH.EnsureLabel(ctx, repo, github.Label{Name: name, Color: colors[name]}); err != nil {
						return err
					}
				}
			}
			if is, err = s.GH.UpdateIssue(ctx, repo, int(link.IssueNumber), patch(r.Remote)); err != nil {
				return err
			}
		}
		next := r.Merged
		if !closedOK {
			next.Closed = local.Closed
		}
		if err := saveLink(ctx, q, taskID, rs.ProjectID, rs.GithubRepoID, is, next); err != nil {
			return err
		}
		return q.DeletePush(ctx, taskID)
	})
}

// ---- reconcile (ADR-I06)

// ReconcileDue reconciles every synced repo that is new, asked for, or 6 h old.
func (s *Syncer) ReconcileDue(ctx context.Context) {
	repos, err := s.Q.ReposDueForReconcile(ctx)
	if err != nil {
		slog.Warn("reconcile: list repos", "err", err)
		return
	}
	for _, rs := range repos {
		if err := s.Reconcile(ctx, store.SyncedRepoRow(rs)); err != nil {
			slog.Warn("reconcile failed", "repo", rs.FullName, "err", err)
		}
	}
}

// prReconcileBatch: open PRs re-read per pass (once a minute).
// ponytail: ≤1200 GETs/h, under the installation's 5000/h; a queue of more
// open PRs than 300 is re-read less often than every 15 min.
const prReconcileBatch = 20

// ReconcilePRsDue re-reads open PRs from GitHub that no webhook has touched
// for 15 minutes and applies each through ApplyPullRequest, so a missed
// delivery can't leave a task in Review. No auto-merge: webhooks drive it.
func (s *Syncer) ReconcilePRsDue(ctx context.Context) {
	if time.Now().Before(s.prPausedUntil) {
		return
	}
	due, err := s.Q.OpenPRsDueForReconcile(ctx, prReconcileBatch)
	if err != nil {
		slog.Warn("reconcile PRs: list", "err", err)
		return
	}
	for _, d := range due {
		repo := github.Repo{InstallationID: d.InstallationID, ID: d.GithubRepoID}
		pr, err := s.GH.GetPullRequest(ctx, repo, int(d.Number))
		var ae *github.APIError
		if errors.As(err, &ae) && (ae.RetryAfter > 0 || ae.Status == 429) {
			s.prPausedUntil = time.Now().Add(max(ae.RetryAfter, time.Minute))
			slog.Warn("reconcile PRs: rate limited", "until", s.prPausedUntil)
			return
		}
		if st := github.Status(err); err != nil && st != 404 && st != 403 {
			slog.Warn("reconcile PRs: read", "repo", d.GithubRepoID, "pr", d.Number, "err", err)
			continue // not marked: tried again next pass
		} else if err != nil {
			slog.Warn("reconcile PRs: gone or forbidden", "repo", d.GithubRepoID, "pr", d.Number, "status", st)
		} else if err = s.ApplyPullRequest(ctx, d.GithubRepoID, pr); err != nil {
			slog.Warn("reconcile PRs: apply", "repo", d.GithubRepoID, "pr", d.Number, "err", err)
			continue
		}
		if err := s.Q.MarkPRChecked(ctx, store.MarkPRCheckedParams{
			GithubRepoID: d.GithubRepoID, Number: d.Number, CheckedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
		}); err != nil {
			slog.Warn("reconcile PRs: mark", "err", err)
		}
	}
}

// Reconcile lists issues updated since the last run (all, the first time)
// and applies each like a webhook: open unlinked ones are imported, linked
// ones merged. Errors are stored on the repo for the overview page.
func (s *Syncer) Reconcile(ctx context.Context, rs store.SyncedRepoRow) error {
	start := time.Now()
	repo := github.Repo{InstallationID: rs.InstallationID, ID: rs.GithubRepoID}
	issues, err := s.GH.ListIssues(ctx, repo, "all", rs.IssuesSyncedAt.Time)
	if err == nil {
		for _, is := range issues {
			if err = s.ApplyIssue(ctx, rs.GithubRepoID, is, ""); err != nil {
				break
			}
		}
	}
	if err != nil {
		if ferr := s.Q.MarkSyncError(ctx, store.MarkSyncErrorParams{
			ProjectID: rs.ProjectID, GithubRepoID: rs.GithubRepoID, IssuesSyncError: pgtype.Text{String: friendly(err), Valid: true},
		}); ferr != nil {
			err = errors.Join(err, ferr)
		}
		return err
	}
	// start, not now: issues edited during the listing are picked up next time
	return s.Q.MarkReconciled(ctx, store.MarkReconciledParams{
		ProjectID: rs.ProjectID, GithubRepoID: rs.GithubRepoID, IssuesSyncedAt: pgtype.Timestamptz{Time: start.Add(-time.Minute), Valid: true},
	})
}

// ---- create an issue from a task (opt-in, user-initiated)

var (
	ErrNotFound    = errors.New("not found")
	ErrLinked      = errors.New("task is already linked to an issue")
	ErrSyncOff     = errors.New("issue sync is off for that repository")
	ErrTooLongBody = errors.New("GitHub allows titles up to 256 and descriptions up to 65536 characters")
)

// CreateIssue creates an issue from the task and links it. ownerID scopes
// the project; the repo must sync issues into this project.
// No "created by" footer: the body must equal the description, or the next
// sync would see a difference and push the footer away again.
func (s *Syncer) CreateIssue(ctx context.Context, ownerID, projectID, taskID pgtype.UUID, repoID int64) (github.Issue, error) {
	var is github.Issue
	rs, err := s.Q.SyncedRepo(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && rs.ProjectID != projectID) {
		return is, ErrSyncOff
	} else if err != nil {
		return is, err
	}
	if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: projectID, UserID: ownerID}); errors.Is(err, pgx.ErrNoRows) {
		return is, ErrNotFound
	} else if err != nil {
		return is, err
	}
	repo := github.Repo{InstallationID: rs.InstallationID, ID: repoID}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err = s.inProject(ctx, projectID, func(q *store.Queries) error {
		t, err := q.TaskSyncState(ctx, taskID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && t.ProjectID != projectID) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if linked, err := q.TaskLinked(ctx, taskID); err != nil {
			return err
		} else if linked {
			return ErrLinked
		}
		local, err := localFields(ctx, q, taskID)
		if err != nil {
			return err
		}
		if utf8.RuneCountInString(local.Title) > 256 || utf8.RuneCountInString(local.Body) > 65536 {
			return ErrTooLongBody
		}
		colors, err := tagColors(ctx, q, taskID)
		if err != nil {
			return err
		}
		for _, name := range local.Labels {
			if err := s.GH.EnsureLabel(ctx, repo, github.Label{Name: name, Color: colors[name]}); err != nil {
				return err
			}
		}
		state := "open"
		p := patch(ghsync.Changes{Title: &local.Title, Body: &local.Body, Labels: local.Labels})
		if is, err = s.GH.CreateIssue(ctx, repo, p); err != nil {
			return err
		}
		if local.Closed { // created closed: GitHub can't create closed issues directly
			state = "closed"
			if is, err = s.GH.UpdateIssue(ctx, repo, is.Number, github.IssuePatch{State: &state}); err != nil {
				return err
			}
		}
		if err := saveLink(ctx, q, taskID, projectID, repoID, is, remoteFields(is)); err != nil {
			return err
		}
		return audit.Record(ctx, q, projectID, taskID, audit.User(ownerID), "issue.created", map[string]any{"issue": is.Number, "url": is.HTMLURL})
	})
	return is, err
}

// ---- helpers

func (s *Syncer) inProject(ctx context.Context, projectID pgtype.UUID, fn func(q *store.Queries) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Q.WithTx(tx)
	if err := q.MarkSyncWrites(ctx); err != nil {
		return err
	}
	if _, err := q.LockProjectByID(ctx, projectID); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	if err := fn(q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func localFields(ctx context.Context, q *store.Queries, taskID pgtype.UUID) (ghsync.Fields, error) {
	t, err := q.TaskSyncState(ctx, taskID)
	if err != nil {
		return ghsync.Fields{}, err
	}
	tags, err := q.TaskTags(ctx, taskID)
	if err != nil {
		return ghsync.Fields{}, err
	}
	f := ghsync.Fields{Title: t.Title, Body: t.Description, Closed: t.Category == store.StatusCategoryDone}
	for _, g := range tags {
		f.Labels = append(f.Labels, g.Name)
	}
	return f.Normalize(), nil
}

func remoteFields(is github.Issue) ghsync.Fields {
	f := ghsync.Fields{Title: is.Title, Closed: is.State == "closed"}
	if is.Body != nil {
		f.Body = *is.Body
	}
	for _, l := range is.Labels {
		f.Labels = append(f.Labels, clip(l.Name, 50))
	}
	return f.Normalize()
}

func patch(c ghsync.Changes) github.IssuePatch {
	p := github.IssuePatch{Title: c.Title, Body: c.Body}
	if c.Closed != nil {
		st := "open"
		if *c.Closed {
			st = "closed"
		}
		p.State = &st
	}
	if c.Labels != nil {
		l := c.Labels
		p.Labels = &l
	}
	return p
}

func saveLink(ctx context.Context, q *store.Queries, taskID, projectID pgtype.UUID, repoID int64, is github.Issue, snap ghsync.Fields) error {
	b, err := json.Marshal(snap.Normalize())
	if err != nil {
		return err
	}
	updated := is.UpdatedAt
	if updated.IsZero() {
		updated = time.Now()
	}
	return q.UpsertLink(ctx, store.UpsertLinkParams{
		TaskID: taskID, ProjectID: projectID, GithubRepoID: repoID, IssueNumber: int32(is.Number),
		IssueNodeID: is.NodeID, Snapshot: b, RemoteUpdatedAt: pgtype.Timestamptz{Time: updated, Valid: true},
	})
}

// setTags makes the task's tags exactly names, creating missing project tags
// with the GitHub label colour.
func setTags(ctx context.Context, q *store.Queries, projectID, taskID pgtype.UUID, names []string, colors map[string]string) error {
	for _, n := range names {
		color := "#87909e"
		if c, ok := colors[n]; ok && len(c) == 6 {
			color = "#" + strings.ToLower(c)
		}
		if err := q.EnsureTag(ctx, store.EnsureTagParams{ProjectID: projectID, Name: n, Color: color}); err != nil {
			return err
		}
	}
	return q.ReplaceTaskTags(ctx, store.ReplaceTaskTagsParams{TaskID: taskID, ProjectID: projectID, Names: append([]string{}, names...)})
}

func labelColors(is github.Issue) map[string]string {
	m := map[string]string{}
	for _, l := range is.Labels {
		m[clip(l.Name, 50)] = l.Color
	}
	return m
}

// tagColors: tag name → GitHub colour (rrggbb).
func tagColors(ctx context.Context, q *store.Queries, taskID pgtype.UUID) (map[string]string, error) {
	tags, err := q.TaskTags(ctx, taskID)
	m := map[string]string{}
	for _, g := range tags {
		m[g.Name] = strings.TrimPrefix(g.Color, "#")
	}
	return m, err
}

// moveTask is the sync worker's own board move (a merged PR; deploy events
// later), not a mirror of GitHub. inProject marks writes as sync writes, so
// the outbox trigger stays quiet; a move into a done column must still close
// a linked issue, so it queues the push itself. The push is a 3-way merge
// against the last agreed snapshot: an issue already closed is not closed
// again, however often this runs (board.md ADR-B09).
func moveTask(ctx context.Context, q *store.Queries, projectID, taskID, statusID pgtype.UUID, category store.StatusCategory) error {
	pos, err := topOf(ctx, q, statusID)
	if err != nil {
		return err
	}
	if _, err := q.MoveTask(ctx, store.MoveTaskParams{Position: pos, ID: taskID, ProjectID: projectID, StatusID: statusID}); err != nil {
		return err
	}
	if category != store.StatusCategoryDone {
		return nil
	}
	return q.EnqueuePush(ctx, taskID) // github_enqueue: no-op unless linked
}

// topOf: columns read newest first (OSF-101), so synced tasks go on top.
func topOf(ctx context.Context, q *store.Queries, statusID pgtype.UUID) (string, error) {
	return q.TopTaskPosition(ctx, statusID)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// backoff: GitHub's Retry-After if given, else 10 s doubling up to 1 h.
func backoff(attempts int32, err error) time.Duration {
	var api *github.APIError
	if errors.As(err, &api) && api.RetryAfter > 0 {
		return api.RetryAfter
	}
	d := 10 * time.Second << min(attempts, 9)
	return min(d, time.Hour)
}

// friendly turns sync errors into text for the UI.
func friendly(err error) string {
	switch st := github.Status(err); {
	case errors.Is(err, github.ErrNoInstallation):
		return "The GitHub App installation is suspended or was removed."
	case st == 403 || st == 502:
		return "GitHub refused access to issues. Accept the App's new Issues permission on GitHub (installation settings)."
	case st == 410:
		return "Issues are disabled for this repository on GitHub."
	case st == 422:
		return "GitHub rejected the change: " + err.Error()
	}
	return err.Error()
}

// ---- pull requests (agent-queue.md step 5)

// ApplyPullRequest links a PR to every task whose key (OSF-42) is in its
// title or branch, in every project that has the repo. A merged PR moves
// the task on (a person merged it: a claim never does): with close_on =
// merge to the first done column, which closes a linked issue; otherwise to
// the on_merge column (Merged), and the issue stays open until the task
// reaches a done column (board.md ADR-B09).
func (s *Syncer) ApplyPullRequest(ctx context.Context, repoID int64, pr github.PullRequest) error {
	refs := ghsync.TaskRefs(pr.Title, pr.Head.Ref)
	if len(refs) == 0 {
		return nil
	}
	projects, err := s.Q.ProjectsWithRepo(ctx, repoID)
	if err != nil {
		return err
	}
	state := pr.State
	var mergeSHA, mergedBy pgtype.Text // deploy signals match on the SHA (OSF-128), release notes name the merger
	if pr.Merged {
		state = "merged"
		mergedBy = pgtype.Text{String: pr.Merger(), Valid: pr.Merger() != ""}
		mergeSHA = pgtype.Text{String: pr.MergeCommitSHA, Valid: pr.MergeCommitSHA != ""}
	}
	for _, p := range projects {
		for _, ref := range refs {
			if ref.Key != p.Key {
				continue
			}
			err := s.inProject(ctx, p.ID, func(q *store.Queries) error {
				t, err := q.TaskForPR(ctx, store.TaskForPRParams{ProjectID: p.ID, Number: int32(ref.Number)})
				if errors.Is(err, pgx.ErrNoRows) {
					return nil // no such task: a stray match
				} else if err != nil {
					return err
				}
				before, err := q.TaskPRState(ctx, store.TaskPRStateParams{TaskID: t.ID, GithubRepoID: repoID, Number: int32(pr.Number)})
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				n, err := q.UpsertTaskPR(ctx, store.UpsertTaskPRParams{
					TaskID: t.ID, ProjectID: p.ID, GithubRepoID: repoID, Number: int32(pr.Number),
					Title: clip(pr.Title, 500), Url: pr.HTMLURL, State: state, UpdatedAt: pgtype.Timestamptz{Time: pr.UpdatedAt, Valid: true},
					MergeSha: mergeSHA, MergedBy: mergedBy,
				})
				if err != nil {
					return err
				}
				if n > 0 && before != state { // a new link or a state change; not every edit
					if err := audit.Record(ctx, q, p.ID, t.ID, audit.GitHub, "pr."+prAction(before, state), map[string]any{"pr": pr.Number, "url": pr.HTMLURL}); err != nil {
						return err
					}
				}
				if state != "merged" || t.Category == store.StatusCategoryDone {
					return nil
				}
				// a replayed event of the merge a person failed in QA (OSF-129)
				if failed, err := q.QAFailed(ctx, t.ID); err != nil || failed {
					return err
				}
				target, err := q.MergeTarget(ctx, t.ID)
				if errors.Is(err, pgx.ErrNoRows) {
					return nil // no done / on_merge column, or already past it
				} else if err != nil {
					return err
				}
				return moveTask(ctx, q, p.ID, t.ID, target.ID, target.Category)
			})
			if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
	}
	return nil
}
