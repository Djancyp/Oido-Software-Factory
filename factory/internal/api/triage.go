package api

// Ticket triage endpoints (docs/architecture/triage.md).

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/triage"
)

// maxBulkTriage bounds one "Triage untriaged" click (cost guard).
const maxBulkTriage = 500

func (s *Server) triageRoutes(mux *http.ServeMux) {
	mux.Handle("GET /projects/{id}/triage", requireUser(s.getTriage))
	mux.Handle("PUT /projects/{id}/triage-key", requireUser(s.setTriageKey))
	mux.Handle("DELETE /projects/{id}/triage-key", requireUser(s.deleteTriageKey))
	mux.Handle("PATCH /projects/{id}/triage", requireUser(s.patchTriage))
	mux.Handle("POST /projects/{id}/triage", requireUser(s.triageUntriaged))
	mux.Handle("POST /projects/{id}/statuses/{sid}/triage", requireUser(s.triageStatus))
	mux.Handle("POST /projects/{id}/tasks/{tid}/triage", requireUser(s.triageTask))
	mux.Handle("GET /projects/{id}/tasks/{tid}/triage", requireUser(s.getTaskTriage))
	mux.Handle("POST /projects/{id}/triage-runs/{rid}/suggestions/{i}/{op}", requireUser(s.editSuggestion))
	mux.Handle("POST /projects/{id}/triage-runs/{rid}/undo", requireUser(s.undoTriage))
}

func (s *Server) triageOff(w http.ResponseWriter) bool {
	if s.Triage == nil {
		http.Error(w, "triage isn't configured on this server", http.StatusServiceUnavailable)
		return true
	}
	return false
}

// getTriage: {available, enabled, auto_apply}. The key itself is never returned.
func (s *Server) getTriage(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	enabled, err := s.triageEnabled(r.Context(), pid)
	if s.boardErr(w, r, err, "") {
		return
	}
	auto := true // the default a new key gets
	if enabled {
		if auto, err = s.Q.TriageAutoApply(r.Context(), pid); s.boardErr(w, r, err, "") {
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"available": s.Triage != nil, "enabled": enabled, "auto_apply": auto})
}

// patchTriage: {"auto_apply"}. Off = triage only suggests.
func (s *Server) patchTriage(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok || !s.needTriage(w, r, pid) {
		return
	}
	var b struct {
		AutoApply *bool `json:"auto_apply"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.AutoApply == nil {
		http.Error(w, "auto_apply is required", http.StatusBadRequest)
		return
	}
	n, err := s.recordedRows(r, pid, noTask, "triage.auto_apply", map[string]any{"auto_apply": *b.AutoApply}, func(q *store.Queries) (int64, error) {
		return q.SetTriageAutoApply(r.Context(), store.SetTriageAutoApplyParams{ProjectID: pid, OwnerID: userID(r.Context()), AutoApply: *b.AutoApply})
	})
	s.writeRows(w, r, n, err) // 0 rows: a member, not the owner
}

// triageEnabled is member-scoped: a project you're not in → ErrNoRows.
func (s *Server) triageEnabled(ctx context.Context, pid pgtype.UUID) (bool, error) {
	if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); err != nil {
		return false, err
	}
	return s.Q.TriageEnabled(ctx, pid)
}

// setTriageKey: {"key"}. Checked with TypeSafe first, then stored sealed.
func (s *Server) setTriageKey(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok || s.triageOff(w) {
		return
	}
	var b struct {
		Key string `json:"key"`
	}
	if !decode(w, r, &b) {
		return
	}
	key := strings.TrimSpace(b.Key)
	if !runeLen(key, 1, 500) || strings.ContainsAny(key, " \r\n\t") {
		http.Error(w, "key must be 1-500 characters, no spaces", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	// Owner check before the key leaves for TypeSafe.
	if _, err := s.Q.OwnedProject(ctx, store.OwnedProjectParams{ID: pid, OwnerID: userID(ctx)}); s.boardErr(w, r, err, "") {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := s.Triage.TS.CheckKey(cctx, key); err != nil {
		var api *triage.APIError
		if errors.As(err, &api) && (api.Status == 401 || api.Status == 403) {
			http.Error(w, "TypeSafe rejected this key", http.StatusBadRequest)
			return
		}
		http.Error(w, "couldn't reach TypeSafe to check the key; try again", http.StatusBadGateway)
		return
	}
	n, err := s.recordedRows(r, pid, noTask, "triage.key_set", nil, func(q *store.Queries) (int64, error) { // never the key
		return q.SetTriageKey(ctx, store.SetTriageKeyParams{
			KeyEnc: s.Triage.Keys.Seal(key, pid.Bytes[:]), ProjectID: pid, OwnerID: userID(ctx),
		})
	})
	s.writeRows(w, r, n, err)
}

func (s *Server) deleteTriageKey(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	err := s.tx(r.Context(), func(q *store.Queries) error {
		n, err := q.DeleteTriageKey(r.Context(), store.DeleteTriageKeyParams{ID: pid, OwnerID: userID(r.Context())})
		if err != nil || n == 0 {
			return err
		}
		return record(r, q, pid, noTask, "triage.key_delete", nil)
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	// idempotent; 404 only for a project you don't own
	if _, err := s.Q.OwnedProject(r.Context(), store.OwnedProjectParams{ID: pid, OwnerID: userID(r.Context())}); s.boardErr(w, r, err, "") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// needTriage: 404 not yours, 409 no key, 503 not configured. true = go on.
func (s *Server) needTriage(w http.ResponseWriter, r *http.Request, pid pgtype.UUID) bool {
	if s.triageOff(w) {
		return false
	}
	enabled, err := s.triageEnabled(r.Context(), pid)
	if s.boardErr(w, r, err, "") {
		return false
	}
	if !enabled {
		http.Error(w, "add a TypeSafe API key in project settings first", http.StatusConflict)
		return false
	}
	return true
}

func (s *Server) triageTask(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok || !s.needTriage(w, r, pid) {
		return
	}
	n, err := s.recordedRows(r, pid, tid, "triage.request", nil, func(q *store.Queries) (int64, error) {
		return q.EnqueueTriage(r.Context(), store.EnqueueTriageParams{ID: tid, ID_2: pid, UserID: userID(r.Context())})
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	if n == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// triageUntriaged queues open tasks that never had a run.
func (s *Server) triageUntriaged(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok || !s.needTriage(w, r, pid) {
		return
	}
	n, err := s.enqueueRecorded(r, pid, map[string]any{"scope": "untriaged"}, func(q *store.Queries) (int64, error) {
		return q.EnqueueUntriaged(r.Context(), store.EnqueueUntriagedParams{ProjectID: pid, UserID: userID(r.Context()), MaxTasks: maxBulkTriage})
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"queued": n})
}

// triageStatus queues every open task in one column, triaged or not.
func (s *Server) triageStatus(w http.ResponseWriter, r *http.Request) {
	pid, sid, ok := pathIDs(w, r, "sid")
	if !ok || !s.needTriage(w, r, pid) {
		return
	}
	n, err := s.enqueueRecorded(r, pid, map[string]any{"scope": "status", "status_id": sid}, func(q *store.Queries) (int64, error) {
		return q.EnqueueStatus(r.Context(), store.EnqueueStatusParams{ProjectID: pid, UserID: userID(r.Context()), StatusID: sid, MaxTasks: maxBulkTriage})
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int64{"queued": n})
}

// getTaskTriage: the latest run and the pending job, if any.
func (s *Server) getTaskTriage(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := s.Q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); s.boardErr(w, r, err, "") {
		return
	}
	out := map[string]any{"run": nil, "job": nil}
	run, err := s.Q.LatestTriageRun(ctx, store.LatestTriageRunParams{TaskID: tid, ID: pid, UserID: userID(ctx)})
	switch {
	case err == nil:
		out["run"] = map[string]any{
			"id": run.ID, "model": run.Model, "created_at": run.CreatedAt, "undone_at": run.UndoneAt,
			"applied": run.Applied, "suggested": run.Suggested,
		}
	case errors.Is(err, pgx.ErrNoRows):
		// owner check for the no-run case
		if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
			return
		}
	default:
		s.fail(w, r, err)
		return
	}
	out["refine_check"] = nil
	switch rc, err := s.Q.LatestRefineCheckRun(ctx, store.LatestRefineCheckRunParams{TaskID: tid, ProjectID: pid, UserID: userID(ctx)}); {
	case err == nil:
		out["refine_check"] = map[string]any{
			"model": rc.Model, "created_at": rc.CreatedAt, "spec_addresses_ticket": rc.SpecAddressesTicket,
			"acceptance_observable": rc.AcceptanceObservable, "no_scope_creep": rc.NoScopeCreep,
			"touches_sensitive": rc.TouchesSensitive,
		}
	case !errors.Is(err, pgx.ErrNoRows):
		s.fail(w, r, err)
		return
	}
	job, err := s.Q.TriageJobState(ctx, tid)
	switch {
	case err == nil:
		out["job"] = map[string]any{"attempts": job.Attempts, "error": job.LastError.String, "gave_up": job.GaveUp}
	case !errors.Is(err, pgx.ErrNoRows):
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) editSuggestion(w http.ResponseWriter, r *http.Request) {
	pid, rid, ok := pathIDs(w, r, "rid")
	if !ok || s.triageOff(w) {
		return
	}
	i, err := strconv.Atoi(r.PathValue("i"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	switch r.PathValue("op") {
	case "accept":
		err = s.Triage.Accept(ctx, userID(ctx), pid, rid, i)
	case "dismiss":
		err = s.Triage.Dismiss(ctx, userID(ctx), pid, rid, i)
	default:
		http.NotFound(w, r)
		return
	}
	s.triageResult(w, r, err, "suggestion is no longer open")
}

func (s *Server) undoTriage(w http.ResponseWriter, r *http.Request) {
	pid, rid, ok := pathIDs(w, r, "rid")
	if !ok || s.triageOff(w) {
		return
	}
	err := s.Triage.Undo(r.Context(), userID(r.Context()), pid, rid)
	s.triageResult(w, r, err, "already undone")
}

func (s *Server) triageResult(w http.ResponseWriter, r *http.Request, err error, conflict string) {
	switch {
	case errors.Is(err, triage.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, triage.ErrConflict):
		http.Error(w, conflict, http.StatusConflict)
	case !s.boardErr(w, r, err, ""):
		w.WriteHeader(http.StatusNoContent)
	}
}

// enqueueRecorded: a bulk triage request, recorded when it queued anything
// (0 is a valid answer, not a 404).
func (s *Server) enqueueRecorded(r *http.Request, pid pgtype.UUID, detail map[string]any, enqueue func(q *store.Queries) (int64, error)) (n int64, err error) {
	err = s.tx(r.Context(), func(q *store.Queries) (err error) {
		if n, err = enqueue(q); err != nil || n == 0 {
			return err
		}
		detail["queued"] = n
		return record(r, q, pid, noTask, "triage.request", detail)
	})
	return n, err
}

// readHint: trimmed; "" or null clears.
func readHint(o opt[string]) (pgtype.Text, string) {
	h := strings.TrimSpace(o.or(""))
	if h == "" {
		return pgtype.Text{}, ""
	}
	if !runeLen(h, 1, 500) {
		return pgtype.Text{}, "triage_hint must be at most 500 characters"
	}
	return pgtype.Text{String: h, Valid: true}, ""
}
