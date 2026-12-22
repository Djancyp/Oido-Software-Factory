package api

import (
	"errors"
	"net/http"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Audit trail for people's actions (docs/architecture/audit.md, step 2).
// Every route that changes data records in the same transaction;
// TestEveryWriteIsAudited holds new routes to that.

var noTask pgtype.UUID

// record writes the signed-in user's action to the audit trail, in q's tx.
func record(r *http.Request, q *store.Queries, pid, tid pgtype.UUID, action string, detail any) error {
	return audit.Record(r.Context(), q, pid, tid, audit.User(userID(r.Context())), action, detail)
}

// recordedRows records, then runs a one-statement write, in one tx. 0 rows
// rolls the record back and answers like no rows (404 via writeRows).
// Recording first keeps a deleted task's key in the record.
func (s *Server) recordedRows(r *http.Request, pid, tid pgtype.UUID, action string, detail any, write func(q *store.Queries) (int64, error)) (int64, error) {
	var n int64
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		if err = record(r, q, pid, tid, action, detail); err != nil {
			return err
		}
		if n, err = write(q); err == nil && n == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

// ---- GET /projects/{id}/activity (audit.md step 4)

const activityPage = 100

// getActivity: the project's audit trail, newest first, for members.
// ?after=N → only rows newer than N (the live feed's catch-up); ?before=N →
// the page older than N (scrolling back); both unset → the newest page.
// has_more: older rows remain (before-paging), or — with after — more than a
// page arrived, so the client should drop its list and start from the top.
// order=asc lists oldest first from `after` (page forward with the last id;
// has_more = more rows after the page) and refuses `before`.
// ?limit=N (1..100, default 100) sizes the page.
// Filters: task (uuid), actor (user|agent|github|triage|system), user
// (uuid: that person and their agents), area (task, agent, pr, …).
func (s *Server) getActivity(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
		return
	}
	q := r.URL.Query()
	lim := activityPage
	p := store.ListActivityParams{ProjectID: pid}
	bad := ""
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > activityPage {
			bad = "limit must be 1 to 100"
		} else {
			lim = n
		}
	}
	p.Lim = int32(lim + 1)
	if v := q.Get("after"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err != nil || n < 0 {
			bad = "after must be an event id"
		} else {
			p.After = n
		}
	}
	if v := q.Get("before"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			bad = "before must be an event id"
		} else {
			p.Before = pgtype.Int8{Int64: n, Valid: true}
		}
	}
	if v := q.Get("task"); v != "" && p.TaskID.Scan(v) != nil {
		bad = "task must be a task id"
	}
	if v := q.Get("user"); v != "" && p.ActorUser.Scan(v) != nil {
		bad = "user must be a user id"
	}
	if v := store.AuditActor(q.Get("actor")); v != "" {
		if !v.Valid() {
			bad = "actor must be user, agent, github, triage or system"
		}
		p.ActorKind = store.NullAuditActor{AuditActor: v, Valid: true}
	}
	if v := q.Get("area"); v != "" {
		if !areaRe.MatchString(v) {
			bad = "area must be a word such as task, agent or pr"
		}
		p.Area = pgtype.Text{String: v, Valid: true}
	}
	asc := false
	switch q.Get("order") {
	case "", "desc":
	case "asc":
		asc = true
		if q.Get("before") != "" {
			bad = "before can't be combined with order=asc"
		}
	default:
		bad = "order must be asc or desc"
	}
	if badRequest(w, bad) {
		return
	}
	var rows []store.ListActivityRow
	var err error
	if asc {
		var a []store.ListActivityAscRow
		a, err = s.Q.ListActivityAsc(ctx, store.ListActivityAscParams(p))
		for _, e := range a {
			rows = append(rows, store.ListActivityRow(e))
		}
	} else {
		rows, err = s.Q.ListActivity(ctx, p)
	}
	if s.boardErr(w, r, err, "") {
		return
	}
	more := len(rows) > lim
	writeJSON(w, http.StatusOK, map[string]any{"events": orEmpty(rows[:min(len(rows), lim)]), "has_more": more})
}

var areaRe = regexp.MustCompile(`^[a-z_]{1,20}$`)

// setFields lists the JSON names of a request body's opt fields that were
// sent: what an update changed, for the record.
func setFields(b any) []string {
	v := reflect.ValueOf(b)
	out := []string{}
	for i := range v.NumField() {
		f := v.Field(i)
		if f.Kind() == reflect.Struct && f.NumField() == 2 && f.Type().Field(0).Name == "set" && f.Field(0).Bool() {
			out = append(out, strings.Split(v.Type().Field(i).Tag.Get("json"), ",")[0])
		}
	}
	return out
}
