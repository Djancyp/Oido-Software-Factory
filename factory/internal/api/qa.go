package api

// Manual QA gate (OSF-129, board.md ADR-B12): for projects whose deployments
// don't move tasks, a member passes or fails a merged task's QA and marks it
// released. Everything runs under the project lock.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/notify"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/syncer"
)

// gateErr: the gate refuses, with the status and message to answer.
type gateErr struct {
	status int
	msg    string
}

func (e *gateErr) Error() string { return e.msg }

// qaPlace is where a column stands in the release part of the board.
type qaPlace struct {
	merged bool        // the on_merge column or an active one after it (without one: from the first active column with a deploy_env)
	passed bool        // at or past the qa column
	next   pgtype.UUID // where a QA pass moves it: the qa column, else the next active one; invalid = nowhere further
}

// placeOf: statuses in board order. The storefront's releaseStep mirrors it.
func placeOf(statuses []store.BoardStatus, current pgtype.UUID) qaPlace {
	active := slices.DeleteFunc(slices.Clone(statuses), func(s store.BoardStatus) bool { return s.Category != store.StatusCategoryActive })
	at := slices.IndexFunc(active, func(s store.BoardStatus) bool { return s.ID == current })
	start := slices.IndexFunc(active, func(s store.BoardStatus) bool { return s.OnMerge })
	if start < 0 {
		start = slices.IndexFunc(active, func(s store.BoardStatus) bool { return s.DeployEnv.Valid })
	}
	if at < 0 || start < 0 || at < start {
		return qaPlace{}
	}
	p := qaPlace{merged: true}
	switch qa := slices.IndexFunc(active, func(s store.BoardStatus) bool { return s.Qa }); {
	case qa > at:
		p.next = active[qa].ID
	case qa >= 0:
		p.passed = true
	case at+1 < len(active):
		p.next = active[at+1].ID
	}
	return p
}

// gate runs fn on a merged, unarchived task and answers with the task as fn
// left it. No claim to check: moving a task out of the claimed column drops it
// (migration 000009).
func (s *Server) gate(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, q *store.Queries, t store.Task, p qaPlace) (store.Task, error)) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	var t store.Task
	var tags []pgtype.UUID
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		ctx := r.Context()
		if t, err = q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); err != nil {
			return err
		}
		statuses, err := q.ListStatuses(ctx, store.ListStatusesParams{ProjectID: pid, UserID: userID(ctx)})
		if err != nil {
			return err
		}
		p := placeOf(statuses, t.StatusID)
		switch {
		case t.ArchivedAt.Valid:
			return &gateErr{http.StatusConflict, "this task is archived"}
		case !p.merged:
			return &gateErr{http.StatusConflict, "this task isn't in a merged column (the one merged PRs land in, or an active one after it)"}
		}
		if t, err = fn(ctx, q, t, p); err != nil {
			return err
		}
		tags, err = q.ListTaskTagIDs(ctx, tid)
		return err
	})
	var refused *gateErr
	if errors.As(err, &refused) {
		http.Error(w, refused.msg, refused.status)
		return
	}
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, taskJSON{Task: t, TagIDs: orEmpty(tags)})
}

// qaTask: {"result": "pass"|"fail", "note"?, "override"?}, by a member.
// pass: every acceptance criterion must be ticked (else 422), or the owner
// gives a reason (override); the task moves to the qa column. fail: note says
// what to fix (required); the task goes back to the coding queue with it as
// feedback, or past MaxFeedbackRounds to the first plain todo column.
func (s *Server) qaTask(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Result   string `json:"result"`
		Note     string `json:"note"`
		Override string `json:"override"`
	}
	if !decode(w, r, &b) {
		return
	}
	b.Note, b.Override = strings.TrimSpace(b.Note), strings.TrimSpace(b.Override)
	switch {
	case b.Result != "pass" && b.Result != "fail":
		badRequest(w, "result must be pass or fail")
		return
	case b.Result == "fail" && b.Note == "":
		badRequest(w, "note required: say what failed, the next agent gets it")
		return
	case b.Result == "fail" && b.Override != "":
		badRequest(w, "override is only for pass")
		return
	case utf8.RuneCountInString(b.Note) > 4000 || utf8.RuneCountInString(b.Override) > 4000:
		badRequest(w, "note and override must be at most 4000 characters")
		return
	}
	s.gate(w, r, func(ctx context.Context, q *store.Queries, t store.Task, p qaPlace) (store.Task, error) {
		if b.Result == "fail" {
			return qaFail(ctx, q, t, b.Note)
		}
		return qaPass(ctx, q, t, p, b.Note, b.Override)
	})
}

func qaPass(ctx context.Context, q *store.Queries, t store.Task, p qaPlace, note, override string) (store.Task, error) {
	if p.passed {
		return t, &gateErr{http.StatusConflict, "this task already passed QA"}
	}
	detail := map[string]any{"result": "pass", "note": note}
	open, err := q.CountOpenAcceptance(ctx, t.ID)
	if err != nil {
		return t, err
	}
	if open > 0 {
		if override == "" {
			return t, &gateErr{http.StatusUnprocessableEntity, fmt.Sprintf("%d acceptance criteria not ticked yet; tick them, or the project owner can override with a reason", open)}
		}
		if _, err := q.OwnedProject(ctx, store.OwnedProjectParams{ID: t.ProjectID, OwnerID: userID(ctx)}); errors.Is(err, pgx.ErrNoRows) {
			return t, &gateErr{http.StatusForbidden, "only the project owner can override unticked acceptance criteria"}
		} else if err != nil {
			return t, err
		}
		detail["override"], detail["unticked"] = override, open
	}
	actor := audit.User(userID(ctx))
	if err := audit.Record(ctx, q, t.ProjectID, t.ID, actor, "task.qa", detail); err != nil {
		return t, err
	}
	if !p.next.Valid { // no column after this one: recorded, it stays until released
		return t, nil
	}
	return moveTaskTx(ctx, q, t.ProjectID, t.ID, p.next, pgtype.UUID{}, actor)
}

// qaFail records the note twice: task.qa is the verdict, pr.feedback is what
// the next claim, the round cap, the watchdog and the metrics read.
func qaFail(ctx context.Context, q *store.Queries, t store.Task, note string) (store.Task, error) {
	actor := audit.User(userID(ctx))
	if err := audit.Record(ctx, q, t.ProjectID, t.ID, actor, "task.qa", map[string]any{"result": "fail", "note": note}); err != nil {
		return t, err
	}
	feedback := map[string]any{"source": "qa", "summary": "QA failed: " + note}
	if err := audit.Record(ctx, q, t.ProjectID, t.ID, actor, "pr.feedback", feedback); err != nil {
		return t, err
	}
	if err := notify.Fanout(ctx, q, t.ProjectID, t.ID, "pr.feedback", feedback, actor); err != nil {
		return t, err
	}
	if err := q.UntickAcceptance(ctx, t.ID); err != nil {
		return t, err
	}
	rounds, err := q.CountFeedback(ctx, t.ID)
	if err != nil {
		return t, err
	}
	var to pgtype.UUID
	if rounds > syncer.MaxFeedbackRounds { // a person has to look
		if to, err = q.FirstPlainTodoStatus(ctx, t.ProjectID); err == nil {
			err = q.SetTaskNotActionable(ctx, t.ID)
		}
	} else {
		to, err = q.FirstRoleStatus(ctx, store.FirstRoleStatusParams{ProjectID: t.ProjectID, AgentRole: store.NullAgentRole{AgentRole: store.AgentRoleCode, Valid: true}})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return t, &gateErr{http.StatusConflict, "the board has no column to send the task back to"}
	} else if err != nil {
		return t, err
	}
	return moveTaskTx(ctx, q, t.ProjectID, t.ID, to, pgtype.UUID{}, actor)
}

// releaseTask marks a task that passed QA as released: it moves to the first
// done column, which closes its GitHub issue like any move to done.
func (s *Server) releaseTask(w http.ResponseWriter, r *http.Request) {
	s.gate(w, r, func(ctx context.Context, q *store.Queries, t store.Task, p qaPlace) (store.Task, error) {
		closeOn, err := q.ProjectCloseOn(ctx, t.ProjectID)
		if err != nil {
			return t, err
		}
		if closeOn == "merge" {
			return t, &gateErr{http.StatusConflict, "this project closes issues on merge: there is no release step"}
		}
		if p.next.Valid {
			return t, &gateErr{http.StatusConflict, "this task hasn't passed QA yet"}
		}
		to, err := q.FirstDoneStatus(ctx, t.ProjectID)
		if errors.Is(err, pgx.ErrNoRows) {
			return t, &gateErr{http.StatusConflict, "the board has no done column"}
		} else if err != nil {
			return t, err
		}
		actor := audit.User(userID(ctx))
		if err := audit.Record(ctx, q, t.ProjectID, t.ID, actor, "task.release", nil); err != nil {
			return t, err
		}
		return moveTaskTx(ctx, q, t.ProjectID, t.ID, to, pgtype.UUID{}, actor)
	})
}

// tickAcceptance: {"done": bool} for one acceptance criterion (1-based ord).
func (s *Server) tickAcceptance(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	ord, err := strconv.ParseInt(r.PathValue("ord"), 10, 32)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var b struct {
		Done *bool `json:"done"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.Done == nil {
		badRequest(w, "done must be true or false")
		return
	}
	err = s.inProject(r, pid, func(q *store.Queries) error {
		n, err := q.SetAcceptanceDone(r.Context(), store.SetAcceptanceDoneParams{TaskID: tid, ProjectID: pid, Ord: int32(ord), Done: *b.Done})
		if err != nil {
			return err
		}
		if n == 0 {
			return pgx.ErrNoRows
		}
		return record(r, q, pid, tid, "task.acceptance", map[string]any{"item": ord, "done": *b.Done})
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// setAcceptance replaces a task's criteria with a new refinement's, unticked.
func setAcceptance(ctx context.Context, q *store.Queries, pid, tid pgtype.UUID, items []string) error {
	if err := q.ClearAcceptance(ctx, tid); err != nil {
		return err
	}
	for i, a := range items { // at most 30 (refineBody.validate)
		if err := q.AddAcceptance(ctx, store.AddAcceptanceParams{TaskID: tid, ProjectID: pid, Ord: int32(i + 1), Text: strings.TrimSpace(a)}); err != nil {
			return err
		}
	}
	return nil
}
