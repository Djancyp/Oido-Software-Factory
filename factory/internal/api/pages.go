package api

// Paginated board columns (docs/architecture/board.md, ADR-B08). GET /board
// boots the board with the first page of every status; GET /projects/{id}/tasks
// pages one status further. Pages are keyset reads: status_id + position >
// cursor (+ archive predicate), ascending position, limit+1 rows fetched to
// tell has_more. Columns read newest first because new tasks are prepended.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/board"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Page sizes for one status, on /board (initial page) and /tasks.
const (
	DefaultTaskPage = 25
	MaxTaskPage     = 50
)

// pageLimit reads ?limit: absent = DefaultTaskPage, else 1..MaxTaskPage.
func pageLimit(r *http.Request) (int, string) {
	v := r.URL.Query().Get("limit")
	if v == "" {
		return DefaultTaskPage, ""
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > MaxTaskPage {
		return 0, "limit must be an integer from 1 to " + strconv.Itoa(MaxTaskPage)
	}
	return n, ""
}

// archivedMode reads ?archived: "1" includes archived tasks; "" or "0" doesn't.
func archivedMode(r *http.Request) (bool, string) {
	switch r.URL.Query().Get("archived") {
	case "", "0":
		return false, ""
	case "1":
		return true, ""
	}
	return false, "archived must be 0 or 1"
}

// pageCursor is opaque to clients: base64url JSON bound to one status and
// archive mode, carrying the last returned position. Not an offset.
type pageCursor struct {
	V        int         `json:"v"`
	Status   pgtype.UUID `json:"s"`
	Archived bool        `json:"a"`
	After    string      `json:"p"`
}

const cursorVersion = 1

func encodeCursor(status pgtype.UUID, archived bool, after string) string {
	b, _ := json.Marshal(pageCursor{V: cursorVersion, Status: status, Archived: archived, After: after})
	return base64.RawURLEncoding.EncodeToString(b)
}

var errBadCursor = errors.New("cursor is malformed")

// decodeCursor checks the shape only; the caller checks it matches the request.
func decodeCursor(s string) (pageCursor, error) {
	var c pageCursor
	if len(s) > 512 {
		return c, errBadCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return c, errBadCursor
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&c) != nil || dec.More() || c.V != cursorVersion || !c.Status.Valid || !board.ValidKey(c.After) {
		return pageCursor{}, errBadCursor
	}
	return c, nil
}

// pageState is one status' entry in /board's task_pages, and the tail of a
// /tasks page.
type pageState struct {
	NextCursor *string `json:"next_cursor"` // null when exhausted
	HasMore    bool    `json:"has_more"`
}

func nextPage(status pgtype.UUID, archived, hasMore bool, last string) pageState {
	if !hasMore {
		return pageState{}
	}
	c := encodeCursor(status, archived, last)
	return pageState{NextCursor: &c, HasMore: true}
}

// boardTasks is /board's bootstrap: the first limit tasks of every status,
// plus task_counts and task_pages for every status (empty ones included).
func (s *Server) boardTasks(ctx context.Context, pid, uid pgtype.UUID, statuses []store.BoardStatus, archived bool, limit int) (
	tasks []store.ListBoardTasksRow, counts map[string]map[string]int32, pages map[string]pageState, err error,
) {
	rows, err := s.Q.ListBoardTasks(ctx, store.ListBoardTasksParams{
		ProjectID: pid, UserID: uid, IncludeArchived: archived, PerStatus: int32(limit + 1),
	})
	if err != nil {
		return nil, nil, nil, err
	}
	countRows, err := s.Q.CountBoardTasks(ctx, store.CountBoardTasksParams{ProjectID: pid, IncludeArchived: archived})
	if err != nil {
		return nil, nil, nil, err
	}
	counts, pages = map[string]map[string]int32{}, map[string]pageState{}
	for _, st := range statuses {
		counts[st.ID.String()] = map[string]int32{"total": 0}
		pages[st.ID.String()] = pageState{}
	}
	for _, c := range countRows {
		counts[c.StatusID.String()] = map[string]int32{"total": c.Total}
	}
	tasks = make([]store.ListBoardTasksRow, 0, len(rows))
	seen := map[pgtype.UUID]int{} // rows per status so far; rows come grouped by status
	for _, t := range rows {
		seen[t.StatusID]++
		if seen[t.StatusID] > limit { // the probe row: there is another page
			pages[t.StatusID.String()] = nextPage(t.StatusID, archived, true, tasks[len(tasks)-1].Position)
			continue
		}
		tasks = append(tasks, t)
	}
	return tasks, counts, pages, nil
}

// listTasks: GET /projects/{id}/tasks?status_id=&cursor=&limit=&archived=
// → {tasks, next_cursor, has_more}. Members only; a status of another
// project → 404; a bad status_id, limit or cursor, or a cursor minted for
// another status or archive mode → 400.
func (s *Server) listTasks(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	var sid pgtype.UUID
	if q.Get("status_id") == "" || sid.Scan(q.Get("status_id")) != nil {
		http.Error(w, "status_id required (a status uuid)", http.StatusBadRequest)
		return
	}
	limit, msg := pageLimit(r)
	if badRequest(w, msg) {
		return
	}
	archived, msg := archivedMode(r)
	if badRequest(w, msg) {
		return
	}
	var cur pageCursor
	if v := q.Get("cursor"); v != "" {
		var err error
		if cur, err = decodeCursor(v); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	ctx, uid := r.Context(), userID(r.Context())
	if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: uid}); s.boardErr(w, r, err, "") {
		return
	}
	if _, err := s.Q.GetStatus(ctx, store.GetStatusParams{ID: sid, ProjectID: pid}); s.boardErr(w, r, err, "") {
		return
	}
	if cur.V != 0 && (cur.Status != sid || cur.Archived != archived) {
		http.Error(w, "cursor belongs to another status_id or archived mode", http.StatusBadRequest)
		return
	}
	rows, err := s.Q.ListStatusTaskPage(ctx, store.ListStatusTaskPageParams{
		ProjectID: pid, StatusID: sid, After: cur.After, IncludeArchived: archived, UserID: uid, MaxTasks: int32(limit + 1),
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	last := ""
	if len(rows) > 0 {
		last = rows[len(rows)-1].Position
	}
	page := nextPage(sid, archived, more, last)
	writeJSON(w, http.StatusOK, map[string]any{"tasks": orEmpty(rows), "next_cursor": page.NextCursor, "has_more": page.HasMore})
}

// topPosition is a key before every task of sid, archived included: new
// tasks go on top. A key past board.RebalanceLen (or a column holding an
// invalid key) gets the column rewritten first, keeping its order. The caller
// holds the project lock, which serialises this with other creates and moves.
func topPosition(ctx context.Context, q *store.Queries, sid pgtype.UUID) (string, error) {
	return keyBetweenOrRebalance(ctx, q, sid, func() (string, string, error) {
		first, err := q.FirstTaskPosition(ctx, sid)
		return "", first, err
	})
}

// keyBetweenOrRebalance is board.KeyBetween over the neighbours bounds reads
// from column sid. If the key would pass board.RebalanceLen (or the column
// holds an invalid key), the column is rewritten first, keeping its order,
// and bounds is read again: page cursors embed positions and must stay short.
// The caller holds the project lock, which serialises this with other
// creates and moves.
func keyBetweenOrRebalance(ctx context.Context, q *store.Queries, sid pgtype.UUID, bounds func() (string, string, error)) (string, error) {
	for rewritten := false; ; rewritten = true {
		a, b, err := bounds()
		if err != nil {
			return "", err
		}
		pos, err := board.KeyBetween(a, b)
		if rewritten || (err == nil && len(pos) <= board.RebalanceLen) {
			return pos, err
		}
		if !errors.Is(err, board.ErrBadKeys) && err != nil {
			return "", err
		}
		if err = q.RewriteTaskPositions(ctx, store.RewriteTaskPositionsParams{StatusID: sid}); err != nil {
			return "", err
		}
	}
}
