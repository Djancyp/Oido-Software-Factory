// Package triage sorts new board tickets with TypeSafe's Jev
// (docs/architecture/triage.md). Jev answers typed questions about a ticket
// (questions.go); code decides what to do with them (decide.go). The worker
// applies what is clear and stores the rest as suggestions, with the exact
// request and response of every run.
package triage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

type Service struct {
	DB   *pgxpool.Pool
	Q    *store.Queries
	Keys *Sealer
	TS   *Client
}

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

// maxAttempts before a job gives up and shows its error in the task panel.
const maxAttempts = 8

// triageTimeout bounds one TypeSafe request.
const triageTimeout = 60 * time.Second

// Run triages due jobs until ctx ends.
func (s *Service) Run(ctx context.Context) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		for ctx.Err() == nil {
			ok, err := s.RunOne(ctx)
			if err != nil {
				slog.Warn("triage failed", "err", err)
			}
			if !ok {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// RunOne triages one due job, else checks one due refinement. ok=false when
// none is due.
func (s *Service) RunOne(ctx context.Context) (ok bool, err error) {
	lease, err := s.Q.LeaseTriage(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.runRefineCheck(ctx)
	} else if err != nil {
		return false, err
	}
	if err := s.triage(ctx, lease.TaskID); err != nil {
		retry := backoff(lease.Attempts, err)
		if ferr := s.Q.TriageFailed(ctx, store.TriageFailedParams{TaskID: lease.TaskID, Error: friendly(err), RetrySecs: retry.Seconds()}); ferr != nil {
			err = errors.Join(err, ferr)
		}
		return true, fmt.Errorf("task %s: %w", lease.TaskID, err)
	}
	return true, nil
}

func (s *Service) triage(ctx context.Context, taskID pgtype.UUID) error {
	t, err := s.Q.TriageTask(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Q.DeleteTriageJob(ctx, taskID) // deleted meanwhile (job cascades anyway)
	} else if err != nil {
		return err
	}
	if t.ArchivedAt.Valid || t.Category == store.StatusCategoryDone {
		return s.Q.DeleteTriageJob(ctx, taskID) // nothing to sort
	}
	cfg, err := s.Q.TriageKey(ctx, t.ProjectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.Q.DeleteTriageJob(ctx, taskID) // key removed: triage off
	} else if err != nil {
		return err
	}
	key, err := s.Keys.Open(cfg.KeyEnc, t.ProjectID.Bytes[:])
	if err != nil {
		return err
	}
	in, err := s.input(ctx, t)
	if err != nil {
		return err
	}
	req := BuildRequest(in)
	ctx, cancel := context.WithTimeout(ctx, triageTimeout)
	defer cancel()
	res, raw, err := s.TS.Ask(ctx, key, req)
	if err != nil {
		return err
	}
	reqJSON, err := json.Marshal(req)
	if err != nil {
		return err
	}

	// Decide and apply on fresh task state, under the project lock the
	// board API takes. Not MarkSyncWrites: tag changes must push to GitHub.
	return s.inProject(ctx, t.ProjectID, func(q *store.Queries) error {
		t, err := q.TriageTask(ctx, taskID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		cur, err := current(ctx, q, t)
		if err != nil {
			return err
		}
		dismissed, err := dismissals(ctx, q, taskID)
		if err != nil {
			return err
		}
		applied, suggested, err := Decide(in, cur, res.Answers, dismissed)
		if err != nil {
			return err
		}
		if !cfg.AutoApply { // approval required: sure changes become suggestions too
			applied, suggested = nil, append(Suggest(applied), suggested...)
		}
		var done []Action
		for _, a := range applied {
			if err := apply(ctx, q, t.ProjectID, taskID, a); errors.Is(err, ErrConflict) && a.Kind == KindDependency {
				suggested = append(suggested, Suggest([]Action{a})...) // would close a cycle: leave it to a person
				continue
			} else if err != nil {
				return err
			}
			done = append(done, a)
		}
		applied = done
		runID, err := q.CreateTriageRun(ctx, store.CreateTriageRunParams{
			ProjectID: t.ProjectID, TaskID: taskID, Model: res.Model,
			Request: reqJSON, Response: raw, Applied: mustJSON(applied), Suggested: mustJSON(suggested),
		})
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, q, t.ProjectID, taskID, audit.Triage, "triage.run", map[string]any{
			"run_id": runID, "model": res.Model, "applied": kinds(applied), "suggested": len(suggested),
		}); err != nil {
			return err
		}
		return q.DeleteTriageJob(ctx, taskID)
	})
}

func (s *Service) input(ctx context.Context, t store.TriageTaskRow) (Input, error) {
	in := Input{Ticket: Ticket{
		Key:   fmt.Sprintf("%s-%d", t.ProjectKey, t.Number),
		Title: t.Title, Description: t.Description, Source: Source(t.Repo),
	}}
	sts, err := s.Q.TriageStatuses(ctx, t.ProjectID)
	if err != nil {
		return in, err
	}
	for _, o := range sts {
		in.Statuses = append(in.Statuses, Option{ID: o.ID.String(), Name: o.Name, Hint: o.Hint})
	}
	tags, err := s.Q.TriageTags(ctx, t.ProjectID)
	if err != nil {
		return in, err
	}
	for _, o := range tags {
		in.Tags = append(in.Tags, Option{ID: o.ID.String(), Name: o.Name, Hint: o.Hint})
	}
	dups, err := s.Q.DuplicateCandidates(ctx, store.DuplicateCandidatesParams{ProjectID: t.ProjectID, Number: t.Number, Title: t.Title, TaskID: t.ID})
	if err != nil {
		return in, err
	}
	for _, d := range dups {
		in.Dups = append(in.Dups, Candidate{
			ID: d.ID.String(), Key: fmt.Sprintf("%s-%d", t.ProjectKey, d.Number), Title: d.Title, Description: d.Description,
		})
	}
	return in, nil
}

// ---- suggestions and undo (API, owner-scoped)

// Accept applies suggestion i of a run.
func (s *Service) Accept(ctx context.Context, ownerID, projectID, runID pgtype.UUID, i int) error {
	return s.editRun(ctx, ownerID, projectID, runID, "triage.accept", func(q *store.Queries, run store.TriageRun, applied, suggested []Action) ([]Action, []Action, error) {
		if i < 0 || i >= len(suggested) || suggested[i].State != StateOpen {
			return nil, nil, ErrConflict
		}
		t, err := q.TriageTask(ctx, run.TaskID)
		if err != nil {
			return nil, nil, err
		}
		a := suggested[i]
		switch a.Kind { // undo data as of now
		case KindStatus:
			a.From = t.StatusID.String()
			// a person's move, so an enforced WIP limit holds (auto-apply is not stopped)
			if a.TargetID != a.From && !t.ArchivedAt.Valid {
				sid, err := uuid(a.TargetID)
				if err != nil {
					return nil, nil, err
				}
				st, err := q.GetStatus(ctx, store.GetStatusParams{ID: sid, ProjectID: projectID})
				if err != nil {
					return nil, nil, err
				}
				if err := q.WipRoom(ctx, st, 1); err != nil {
					return nil, nil, err
				}
			}
		case KindPriority:
			a.From = string(t.Priority)
		case KindActionable:
			a.From = boolText(t.Actionable)
		}
		if err := apply(ctx, q, projectID, run.TaskID, a); err != nil {
			return nil, nil, err
		}
		suggested[i].State = StateAccepted
		return applied, suggested, nil
	})
}

func (s *Service) Dismiss(ctx context.Context, ownerID, projectID, runID pgtype.UUID, i int) error {
	return s.editRun(ctx, ownerID, projectID, runID, "triage.dismiss", func(q *store.Queries, _ store.TriageRun, applied, suggested []Action) ([]Action, []Action, error) {
		if i < 0 || i >= len(suggested) || suggested[i].State != StateOpen {
			return nil, nil, ErrConflict
		}
		suggested[i].State = StateDismissed
		return applied, suggested, nil
	})
}

// Undo reverts a run's automatic changes, each only if a person hasn't
// changed that field since.
func (s *Service) Undo(ctx context.Context, ownerID, projectID, runID pgtype.UUID) error {
	return s.editRun(ctx, ownerID, projectID, runID, "triage.undo", func(q *store.Queries, run store.TriageRun, applied, suggested []Action) ([]Action, []Action, error) {
		if run.UndoneAt.Valid {
			return nil, nil, ErrConflict
		}
		for i, a := range applied {
			if a.State != StateApplied {
				continue
			}
			if err := revert(ctx, q, projectID, run.TaskID, a); err != nil {
				return nil, nil, err
			}
			applied[i].State = StateUndone
		}
		return applied, suggested, nil
	})
}

// editRun: a person's change to a run (accept, dismiss, undo), recorded as
// action by that person in the same tx.
func (s *Service) editRun(ctx context.Context, ownerID, projectID, runID pgtype.UUID, action string,
	fn func(q *store.Queries, run store.TriageRun, applied, suggested []Action) ([]Action, []Action, error)) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Q.WithTx(tx)
	if _, err := q.LockProject(ctx, store.LockProjectParams{ID: projectID, UserID: ownerID}); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	run, err := q.GetTriageRunForUpdate(ctx, store.GetTriageRunForUpdateParams{ID: runID, ProjectID: projectID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return err
	}
	var applied, suggested []Action
	if err := json.Unmarshal(run.Applied, &applied); err != nil {
		return err
	}
	if err := json.Unmarshal(run.Suggested, &suggested); err != nil {
		return err
	}
	undoneBefore := run.UndoneAt.Valid
	if applied, suggested, err = fn(q, run, applied, suggested); err != nil {
		return err
	}
	undone := run.UndoneAt
	if !undoneBefore && allUndone(applied) && len(applied) > 0 {
		undone = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	}
	if err := q.UpdateTriageRun(ctx, store.UpdateTriageRunParams{ID: runID, Applied: mustJSON(applied), Suggested: mustJSON(suggested), UndoneAt: undone}); err != nil {
		return err
	}
	if err := audit.Record(ctx, q, projectID, run.TaskID, audit.User(ownerID), action, map[string]any{"run_id": runID}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// kinds: what a run changed, for the record ("status", "priority", …).
func kinds(as []Action) []string {
	out := []string{}
	for _, a := range as {
		out = append(out, a.Kind)
	}
	return out
}

func allUndone(as []Action) bool {
	for _, a := range as {
		if a.State != StateUndone {
			return false
		}
	}
	return true
}

// ---- writing actions

func apply(ctx context.Context, q *store.Queries, projectID, taskID pgtype.UUID, a Action) error {
	switch a.Kind {
	case KindStatus:
		return moveToTop(ctx, q, projectID, taskID, a.TargetID)
	case KindTag:
		tag, err := uuid(a.TargetID)
		if err != nil {
			return err
		}
		_, err = q.AddTaskTag(ctx, store.AddTaskTagParams{ProjectID: projectID, TaskID: taskID, TagID: tag})
		if isFK(err) {
			return nil // tag deleted meanwhile
		}
		return err
	case KindPriority:
		return q.SetTaskPriority(ctx, store.SetTaskPriorityParams{ID: taskID, Priority: store.TaskPriority(a.Value)})
	case KindDuplicate, KindNotTicket:
		return q.SetTaskArchived(ctx, store.SetTaskArchivedParams{ID: taskID, Archived: true})
	case KindActionable:
		return q.SetTaskActionable(ctx, store.SetTaskActionableParams{ID: taskID, Actionable: pgtype.Bool{Bool: a.Value == "true", Valid: true}})
	case KindDependency:
		blocker, err := uuid(a.TargetID)
		if err != nil {
			return err
		}
		// Same rule as the API: no cycles. The board changed since the run?
		// Then accepting conflicts instead of making a loop.
		if cycle, err := q.WouldCycle(ctx, store.WouldCycleParams{TaskID: taskID, BlockerID: blocker}); err != nil {
			return err
		} else if cycle {
			return ErrConflict
		}
		_, err = q.AddDependency(ctx, store.AddDependencyParams{ProjectID: projectID, TaskID: taskID, BlockerID: blocker, Source: "triage"})
		if isFK(err) {
			return ErrConflict // blocker deleted meanwhile
		}
		return err
	}
	return fmt.Errorf("triage: unknown action %q", a.Kind)
}

func revert(ctx context.Context, q *store.Queries, projectID, taskID pgtype.UUID, a Action) error {
	t, err := q.TriageTask(ctx, taskID)
	if err != nil {
		return err
	}
	switch a.Kind {
	case KindStatus:
		if t.StatusID.String() != a.TargetID {
			return nil // moved by a person since
		}
		err := moveToTop(ctx, q, projectID, taskID, a.From)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // original column deleted
		}
		return err
	case KindTag:
		tag, err := uuid(a.TargetID)
		if err != nil {
			return err
		}
		return q.RemoveTaskTag(ctx, store.RemoveTaskTagParams{TaskID: taskID, TagID: tag})
	case KindPriority:
		if string(t.Priority) != a.Value {
			return nil
		}
		return q.SetTaskPriority(ctx, store.SetTaskPriorityParams{ID: taskID, Priority: store.TaskPriority(a.From)})
	case KindDuplicate, KindNotTicket:
		return q.SetTaskArchived(ctx, store.SetTaskArchivedParams{ID: taskID, Archived: false})
	case KindDependency:
		blocker, err := uuid(a.TargetID)
		if err != nil {
			return err
		}
		return q.RemoveTriageDependency(ctx, store.RemoveTriageDependencyParams{TaskID: taskID, BlockerID: blocker})
	case KindActionable:
		if boolText(t.Actionable) != a.Value {
			return nil // set by a person since
		}
		return q.SetTaskActionable(ctx, store.SetTaskActionableParams{ID: taskID, Actionable: pgtype.Bool{Bool: a.From == "true", Valid: a.From != ""}})
	}
	return nil
}

func boolText(b pgtype.Bool) string {
	if !b.Valid {
		return ""
	}
	return strconv.FormatBool(b.Bool)
}

// moveToTop: columns read newest first (OSF-101), so a triaged move lands on
// top of the target column.
func moveToTop(ctx context.Context, q *store.Queries, projectID, taskID pgtype.UUID, statusID string) error {
	sid, err := uuid(statusID)
	if err != nil {
		return err
	}
	return q.MoveTaskToTop(ctx, projectID, taskID, sid)
}

// ---- helpers

func current(ctx context.Context, q *store.Queries, t store.TriageTaskRow) (Current, error) {
	c := Current{StatusID: t.StatusID.String(), StatusCategory: string(t.Category), Priority: string(t.Priority),
		Actionable: boolText(t.Actionable), TagIDs: map[string]bool{}, BlockerIDs: map[string]bool{}}
	ids, err := q.ListTaskTagIDs(ctx, t.ID)
	if err != nil {
		return c, err
	}
	for _, id := range ids {
		c.TagIDs[id.String()] = true
	}
	blockers, err := q.ListTaskBlockers(ctx, t.ID)
	if err != nil {
		return c, err
	}
	for _, id := range blockers {
		c.BlockerIDs[id.String()] = true
	}
	c.Linked, err = q.TaskLinked(ctx, t.ID)
	return c, err
}

func dismissals(ctx context.Context, q *store.Queries, taskID pgtype.UUID) (map[string]bool, error) {
	rows, err := q.PastSuggestions(ctx, taskID)
	m := map[string]bool{}
	for _, raw := range rows {
		var as []Action
		if err := json.Unmarshal(raw, &as); err != nil {
			return nil, err
		}
		for _, a := range as {
			if a.State == StateDismissed {
				m[a.Key()] = true
			}
		}
	}
	return m, err
}

func (s *Service) inProject(ctx context.Context, projectID pgtype.UUID, fn func(q *store.Queries) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := s.Q.WithTx(tx)
	if _, err := q.LockProjectByID(ctx, projectID); err != nil {
		return err
	}
	if err := fn(q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// backoff: < 0 = give up. Retry-After if given, else 10 s doubling to 1 h.
func backoff(attempts int32, err error) time.Duration {
	var api *APIError
	switch {
	case errors.Is(err, ErrSealed), errors.As(err, &api) && !api.Retryable():
		return -1
	case attempts >= maxAttempts:
		return -1
	case api != nil && api.RetryAfter > 0:
		return api.RetryAfter
	}
	return min(10*time.Second<<min(attempts, 9), time.Hour)
}

// friendly turns errors into text for the task panel.
func friendly(err error) string {
	var api *APIError
	if errors.As(err, &api) {
		switch api.Status {
		case 401:
			return "TypeSafe rejected this project's API key. Paste a new key in project settings."
		case 429, 529:
			return "TypeSafe is busy or this key hit its rate limit; retrying."
		}
	}
	return err.Error()
}

func uuid(s string) (pgtype.UUID, error) {
	var id pgtype.UUID
	return id, id.Scan(s)
}

func isFK(err error) bool {
	var pg interface{ SQLState() string }
	return errors.As(err, &pg) && pg.SQLState() == "23503"
}

func mustJSON(as []Action) []byte {
	if as == nil {
		as = []Action{}
	}
	b, _ := json.Marshal(as)
	return b
}
