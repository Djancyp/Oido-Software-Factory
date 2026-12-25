package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/board"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestCursorRoundTrip(t *testing.T) {
	var sid pgtype.UUID
	if err := sid.Scan("6f1c1d2e-0000-4000-8000-000000000001"); err != nil {
		t.Fatal(err)
	}
	for _, archived := range []bool{false, true} {
		c, err := decodeCursor(encodeCursor(sid, archived, "a0000000007V"))
		if err != nil || c.Status != sid || c.Archived != archived || c.After != "a0000000007V" {
			t.Fatalf("round trip: %+v, %v", c, err)
		}
	}
}

func TestCursorMalformed(t *testing.T) {
	b64 := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	sid := `"6f1c1d2e-0000-4000-8000-000000000001"`
	for what, c := range map[string]string{
		"not base64":       "!!!",
		"padded base64":    base64.URLEncoding.EncodeToString([]byte(`{"v":1}`)),
		"not json":         b64("hello"),
		"wrong version":    b64(`{"v":2,"s":` + sid + `,"a":false,"p":"a1"}`),
		"no version":       b64(`{"s":` + sid + `,"a":false,"p":"a1"}`),
		"no status":        b64(`{"v":1,"a":false,"p":"a1"}`),
		"bad status":       b64(`{"v":1,"s":"nope","a":false,"p":"a1"}`),
		"empty position":   b64(`{"v":1,"s":` + sid + `,"a":false,"p":""}`),
		"invalid position": b64(`{"v":1,"s":` + sid + `,"a":false,"p":"a0"}`),
		"offset":           b64(`{"v":1,"s":` + sid + `,"a":false,"p":"a1","offset":25}`),
		"trailing data":    b64(`{"v":1,"s":` + sid + `,"a":false,"p":"a1"}{}`),
		"too long":         strings.Repeat("A", 600),
	} {
		if _, err := decodeCursor(c); err == nil {
			t.Errorf("%s: cursor %q accepted", what, c)
		}
	}
}

// The move-rebalance check in TestBoardPages relies on 300 drops after the
// same card growing an unbalanced key past board.RebalanceLen.
func TestRepeatedMoveGrowsKey(t *testing.T) {
	anchor, next := "a0000000001V", "a0000000002V"
	for range 300 {
		pos, err := board.KeyBetween(anchor, next)
		if err != nil {
			t.Fatal(err)
		}
		next = pos
	}
	if len(next) <= board.RebalanceLen {
		t.Fatalf("300 moves only grew the key to %d chars", len(next))
	}
}

func TestPageLimit(t *testing.T) {
	for q, want := range map[string]int{"": DefaultTaskPage, "limit=1": 1, "limit=50": 50, "limit=0": 0, "limit=51": 0, "limit=-1": 0, "limit=x": 0, "limit=2.5": 0} {
		n, msg := pageLimit(httptest.NewRequest("GET", "/x?"+q, nil))
		if n != want || (want == 0) != (msg != "") {
			t.Errorf("pageLimit(%q) = %d, %q; want %d", q, n, msg, want)
		}
	}
}

// Paginated board against the real dev Postgres (migrations applied):
// DATABASE_URL=... go test ./internal/api -run TestBoardPages
func TestBoardPages(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	h := (&Server{Q: store.New(pool), DB: pool}).Routes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	must := func(rec *httptest.ResponseRecorder, code int, what string, out ...any) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %q, want %d", what, rec.Code, rec.Body.String(), code)
		}
		if len(out) > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), out[0]); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	type task struct {
		ID       string
		Position string
		StatusID string `json:"status_id"`
	}
	type pageResp struct {
		Tasks      []task
		NextCursor *string `json:"next_cursor"`
		HasMore    bool    `json:"has_more"`
	}
	type boardResp struct {
		Statuses   []struct{ ID string }
		Tasks      []task
		TaskCounts map[string]struct{ Total int } `json:"task_counts"`
		TaskPages  map[string]pageResp            `json:"task_pages"`
	}

	var proj, bobProj struct{ ID string }
	must(do(alice, "POST", "/projects", `{"name":"Pages"}`), 201, "project", &proj)
	must(do(bob, "POST", "/projects", `{"name":"Bob pages"}`), 201, "bob project", &bobProj)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = ANY($1::uuid[])", []string{proj.ID, bobProj.ID})
	P := "/projects/" + proj.ID
	var b, bb boardResp
	must(do(alice, "GET", P+"/board", ""), 200, "board", &b)
	must(do(bob, "GET", "/projects/"+bobProj.ID+"/board", ""), 200, "bob board", &bb)
	todo, doing, review, done := b.Statuses[0].ID, b.Statuses[3].ID, b.Statuses[4].ID, b.Statuses[8].ID
	bobStatus := bb.Statuses[0].ID
	if len(b.TaskCounts) != 9 || len(b.TaskPages) != 9 || b.TaskPages[todo].HasMore || b.TaskPages[todo].NextCursor != nil {
		t.Fatalf("empty board page state: %+v %+v", b.TaskCounts, b.TaskPages)
	}

	// pages walks a status with GET /tasks; every page is checked for order.
	tasksURL := func(status, cursor string, limit int, archived bool) string {
		v := url.Values{"status_id": {status}}
		if cursor != "" {
			v.Set("cursor", cursor)
		}
		if limit > 0 {
			v.Set("limit", fmt.Sprint(limit))
		}
		if archived {
			v.Set("archived", "1")
		}
		return P + "/tasks?" + v.Encode()
	}
	pages := func(status string, limit int, archived bool) (ids []string, n int) {
		t.Helper()
		cursor, prev := "", ""
		for {
			var p pageResp
			must(do(alice, "GET", tasksURL(status, cursor, limit, archived), ""), 200, "page", &p)
			n++
			if len(p.Tasks) > limit || (p.HasMore && len(p.Tasks) != limit) || p.HasMore != (p.NextCursor != nil) {
				t.Fatalf("page %d: %d tasks, has_more %v, cursor %v", n, len(p.Tasks), p.HasMore, p.NextCursor)
			}
			for _, x := range p.Tasks {
				if x.StatusID != status || x.Position <= prev {
					t.Fatalf("page %d out of order or wrong status: %+v after %q", n, x, prev)
				}
				prev = x.Position
				ids = append(ids, x.ID)
			}
			if !p.HasMore {
				return ids, n
			}
			cursor = *p.NextCursor
		}
	}

	// --- newest first: each create lands on top, and stays there on reload
	var t1, t2, t3 task
	must(do(alice, "POST", P+"/tasks", `{"title":"one","status_id":"`+todo+`"}`), 201, "t1", &t1)
	must(do(alice, "POST", P+"/tasks", `{"title":"two","status_id":"`+todo+`"}`), 201, "t2", &t2)
	must(do(alice, "POST", P+"/tasks", `{"title":"three","status_id":"`+todo+`"}`), 201, "t3", &t3)
	if ids, _ := pages(todo, 25, false); !slices.Equal(ids, []string{t3.ID, t2.ID, t1.ID}) {
		t.Fatalf("newest first: %v, want t3 t2 t1", ids)
	}

	// --- backfill (rewrite_task_positions, migration 000033): created_at DESC,
	// then id DESC; ties included, deterministic, valid short keys.
	exec(`INSERT INTO tasks (project_id, number, status_id, position, title, created_at)
		SELECT $1, 1000 + g, $2, 'b' || lpad(g::text, 4, '0') || '1', 'tie ' || g,
		       '2026-01-01T00:00:00Z'::timestamptz + (g / 10) * interval '1 minute'
		FROM generate_series(1, 57) g`, proj.ID, todo)
	order := func(by string) []string {
		t.Helper()
		rows, err := pool.Query(ctx, "SELECT id::text FROM tasks WHERE status_id = $1 ORDER BY "+by, todo)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []string
		for rows.Next() {
			var id string
			rows.Scan(&id)
			ids = append(ids, id)
		}
		return ids
	}
	keys := func(status string) map[string]string {
		t.Helper()
		rows, err := pool.Query(ctx, "SELECT id::text, position FROM tasks WHERE status_id = $1", status)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out, seen := map[string]string{}, map[string]bool{}
		for rows.Next() {
			var id, pos string
			rows.Scan(&id, &pos)
			if !board.ValidKey(pos) || seen[pos] {
				t.Fatalf("invalid or duplicate position %q", pos)
			}
			seen[pos], out[id] = true, pos
		}
		return out
	}
	exec("SELECT rewrite_task_positions($1, true)", todo)
	want := order("created_at DESC, id DESC")
	if got := order("position"); !slices.Equal(got, want) || len(got) != 60 {
		t.Fatalf("backfill order: %d tasks, matches created_at DESC, id DESC: %v", len(got), slices.Equal(got, want))
	}
	first := keys(todo)
	backfilled := regexp.MustCompile(`^a[0-9]{10}V$`)
	for _, pos := range first {
		if !backfilled.MatchString(pos) {
			t.Fatalf("backfilled key %q", pos)
		}
	}
	exec("SELECT rewrite_task_positions($1, true)", todo)
	if again := keys(todo); !reflect.DeepEqual(again, first) {
		t.Fatal("backfill not deterministic")
	}
	var parked int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM tasks WHERE position LIKE '~%'").Scan(&parked); err != nil || parked != 0 {
		t.Fatalf("%d tasks left with a parked '~' key (%v)", parked, err)
	}
	// a fresh create still goes on top of a backfilled column
	var t4 task
	must(do(alice, "POST", P+"/tasks", `{"title":"four","status_id":"`+todo+`"}`), 201, "t4", &t4)
	if got := order("position"); got[0] != t4.ID || len(t4.Position) > 2 {
		t.Fatalf("create after backfill: top %s, key %q", got[0], t4.Position)
	}

	// --- paging: 61 tasks in todo, pages of 25 → 25, 25, 11; no repeats
	ids, n := pages(todo, 25, false)
	if n != 3 || len(ids) != 61 || !slices.Equal(ids, order("position")) {
		t.Fatalf("paged %d tasks in %d pages", len(ids), n)
	}
	if all, _ := pages(todo, 50, false); !slices.Equal(all, ids) {
		t.Fatal("limit 50 pages differ")
	}
	if all, _ := pages(todo, 1, false); !slices.Equal(all, ids) {
		t.Fatal("limit 1 pages differ")
	}
	var def pageResp
	must(do(alice, "GET", tasksURL(todo, "", 0, false), ""), 200, "default limit", &def)
	if len(def.Tasks) != DefaultTaskPage || !def.HasMore {
		t.Fatalf("default page: %d tasks", len(def.Tasks))
	}
	// replay: the same cursor gives the same page, never the previous one
	var p1, p2a, p2b pageResp
	must(do(alice, "GET", tasksURL(todo, *def.NextCursor, 0, false), ""), 200, "page 2", &p2a)
	must(do(alice, "GET", tasksURL(todo, *def.NextCursor, 0, false), ""), 200, "page 2 replay", &p2b)
	if !reflect.DeepEqual(p2a, p2b) || p2a.Tasks[0].ID == def.Tasks[len(def.Tasks)-1].ID {
		t.Fatal("cursor replay differs or overlaps")
	}
	// exhausted: has_more false and next_cursor null
	last := do(alice, "GET", tasksURL(todo, *p2a.NextCursor, 50, false), "")
	must(last, 200, "last page", &p1)
	if p1.HasMore || p1.NextCursor != nil || !strings.Contains(last.Body.String(), `"next_cursor":null`) || len(p1.Tasks) != 11 {
		t.Fatalf("last page: %d tasks, has_more %v, body %.80s", len(p1.Tasks), p1.HasMore, last.Body.String())
	}
	var empty pageResp
	must(do(alice, "GET", tasksURL(review, "", 0, false), ""), 200, "empty status", &empty)
	if empty.Tasks == nil || len(empty.Tasks) != 0 || empty.HasMore {
		t.Fatalf("empty status page: %+v", empty)
	}

	// --- validation and authorization
	cur := url.QueryEscape(*def.NextCursor)
	for what, c := range map[string]struct {
		user, path string
		code       int
	}{
		"missing status_id":    {alice, P + "/tasks", 400},
		"bad status_id":        {alice, P + "/tasks?status_id=nope", 400},
		"foreign status_id":    {alice, P + "/tasks?status_id=" + bobStatus, 404},
		"unknown status_id":    {alice, P + "/tasks?status_id=00000000-0000-0000-0000-000000000000", 404},
		"non-member":           {bob, tasksURL(todo, "", 0, false), 404},
		"limit 0":              {alice, tasksURL(todo, "", 0, false) + "&limit=0", 400},
		"limit 51":             {alice, tasksURL(todo, "", 51, false), 400},
		"limit text":           {alice, tasksURL(todo, "", 0, false) + "&limit=ten", 400},
		"bad archived":         {alice, tasksURL(todo, "", 0, false) + "&archived=yes", 400},
		"malformed cursor":     {alice, tasksURL(todo, "", 0, false) + "&cursor=%21%21", 400},
		"cursor, other status": {alice, tasksURL(doing, "", 0, false) + "&cursor=" + cur, 400},
		"cursor, archived":     {alice, tasksURL(todo, "", 0, true) + "&cursor=" + cur, 400},
		"foreign cursor":       {alice, tasksURL(todo, encodeCursor(mustUUID(t, bobStatus), false, "a1"), 0, false), 400},
		"board limit 51":       {alice, P + "/board?limit=51", 400},
		"board limit 0":        {alice, P + "/board?limit=0", 400},
	} {
		must(do(c.user, "GET", c.path, ""), c.code, what)
	}

	// --- archive filtering: archived tasks are skipped unless archived=1,
	// and a cursor keeps its mode
	exec(`UPDATE tasks SET archived_at = now() WHERE id IN (SELECT id FROM tasks WHERE status_id = $1 ORDER BY position DESC LIMIT 10)`, todo)
	live, _ := pages(todo, 25, false)
	withArchived, _ := pages(todo, 25, true)
	if len(live) != 51 || !slices.Equal(withArchived, ids) {
		t.Fatalf("archive filter: %d live, %d with archived", len(live), len(withArchived))
	}
	var ab boardResp
	must(do(alice, "GET", P+"/board", ""), 200, "board live", &b)
	must(do(alice, "GET", P+"/board?archived=1", ""), 200, "board archived", &ab)
	if b.TaskCounts[todo].Total != 51 || ab.TaskCounts[todo].Total != 61 {
		t.Fatalf("task_counts: live %d, archived %d", b.TaskCounts[todo].Total, ab.TaskCounts[todo].Total)
	}
	var live2 pageResp
	must(do(alice, "GET", tasksURL(todo, *ab.TaskPages[todo].NextCursor, 0, true), ""), 200, "archived board cursor")
	must(do(alice, "GET", tasksURL(todo, *ab.TaskPages[todo].NextCursor, 0, false), ""), 400, "archived cursor in live mode")
	must(do(alice, "GET", tasksURL(todo, *b.TaskPages[todo].NextCursor, 0, false), ""), 200, "live board cursor", &live2)
	if live2.Tasks[0].ID != live[DefaultTaskPage] {
		t.Fatalf("board cursor continues at %s, want %s", live2.Tasks[0].ID, live[DefaultTaskPage])
	}

	// --- projection: a page row is the same object as on /board
	var tag struct{ ID string }
	must(do(alice, "POST", P+"/tags", `{"name":"p"}`), 201, "tag", &tag)
	must(do(alice, "PUT", P+"/tasks/"+t4.ID+"/tags/"+tag.ID, ""), 204, "tag t4")
	must(do(alice, "PUT", P+"/tasks/"+t4.ID+"/assignees/"+alice, ""), 204, "assign t4")
	must(do(alice, "POST", P+"/tasks", `{"title":"child","status_id":"`+done+`","parent_id":"`+t4.ID+`"}`), 201, "child of t4")
	find := func(raw []byte, id string) map[string]any {
		t.Helper()
		var v struct{ Tasks []map[string]any }
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatal(err)
		}
		for _, x := range v.Tasks {
			if x["id"] == id {
				return x
			}
		}
		t.Fatalf("task %s not in response", id)
		return nil
	}
	fromBoard := find(do(alice, "GET", P+"/board", "").Body.Bytes(), t4.ID)
	fromPage := find(do(alice, "GET", tasksURL(todo, "", 0, false), "").Body.Bytes(), t4.ID)
	if !reflect.DeepEqual(fromBoard, fromPage) {
		t.Fatalf("projection differs:\nboard %v\npage  %v", fromBoard, fromPage)
	}
	for _, k := range []string{"id", "number", "status_id", "position", "title", "priority", "actionable", "awaiting_approval",
		"created_at", "updated_at", "archived_at", "completed_at", "parent_id", "subtask_total", "subtask_done", "tag_ids", "assignee_ids"} {
		if _, ok := fromPage[k]; !ok {
			t.Fatalf("page row lacks %q: %v", k, fromPage)
		}
	}
	if fromPage["subtask_total"] != 1.0 || len(fromPage["tag_ids"].([]any)) != 1 || fromPage["assignee_ids"].([]any)[0] != alice {
		t.Fatalf("page row aggregates: %v", fromPage)
	}

	// --- rebalance: a top key near board.RebalanceLen gets the column
	// rewritten (order kept) before the new task goes on top
	exec(`UPDATE tasks SET position = repeat('0', $2) || '1' WHERE id = (SELECT id FROM tasks WHERE status_id = $1 ORDER BY position LIMIT 1)`, todo, board.RebalanceLen)
	before := order("position")
	var t5 task
	must(do(alice, "POST", P+"/tasks", `{"title":"five","status_id":"`+todo+`"}`), 201, "t5 after long key", &t5)
	if after := order("position"); after[0] != t5.ID || !slices.Equal(after[1:], before) {
		t.Fatal("rebalance lost the column order")
	}
	for _, pos := range keys(todo) {
		if len(pos) > 12 {
			t.Fatalf("key %q after rebalance", pos)
		}
	}

	// --- concurrent creates: serialised by the project lock, all on top, unique
	var wg sync.WaitGroup
	codes := make([]int, 12)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = do(alice, "POST", P+"/tasks", fmt.Sprintf(`{"title":"c%d","status_id":"%s"}`, i, review)).Code
		}()
	}
	wg.Wait()
	for i, c := range codes {
		if c != 201 {
			t.Fatalf("concurrent create %d: %d", i, c)
		}
	}
	if got := order("position"); got[0] != t5.ID {
		t.Fatal("concurrent creates touched another column")
	}
	if len(keys(review)) != 12 {
		t.Fatal("concurrent creates lost a task")
	}
	reviewIDs, _ := pages(review, 5, false)
	if len(reviewIDs) != 12 {
		t.Fatalf("review pages: %d", len(reviewIDs))
	}

	// --- move rebalance: dropping cards between the same two neighbours
	// again and again would grow the key past the cursor cap; the column is
	// rewritten instead, so keys stay ≤ board.RebalanceLen and it still pages.
	anchor, mover := reviewIDs[0], [2]string{reviewIDs[2], reviewIDs[3]}
	for i := range 300 {
		var m task
		must(do(alice, "POST", P+"/tasks/"+mover[i%2]+"/move", `{"status_id":"`+review+`","after_id":"`+anchor+`"}`), 200, fmt.Sprint("move ", i), &m)
		if len(m.Position) > board.RebalanceLen {
			t.Fatalf("move %d: key of %d chars", i, len(m.Position))
		}
	}
	stored := keys(review)
	for id, pos := range stored {
		if len(pos) > board.RebalanceLen {
			t.Fatalf("stored key %q (%d chars) for %s", pos, len(pos), id)
		}
	}
	if !backfilled.MatchString(stored[reviewIDs[4]]) {
		t.Fatalf("no rebalance ran: untouched key %q", stored[reviewIDs[4]])
	}
	wantReview := append([]string{anchor, mover[1], mover[0], reviewIDs[1]}, reviewIDs[4:]...)
	for _, limit := range []int{1, 5} {
		if got, _ := pages(review, limit, false); !slices.Equal(got, wantReview) {
			t.Fatalf("review after moves, limit %d: %v, want %v", limit, got, wantReview)
		}
	}

	// --- past the old 5 000-task cap: /board boots with one page per status
	exec(`INSERT INTO tasks (project_id, number, status_id, position, title)
		SELECT $1, 100000 + g, $2, 'a' || lpad(g::text, 5, '0') || '1', 'bulk ' || g
		FROM generate_series(1, 5100) g`, proj.ID, doing)
	must(do(alice, "GET", P+"/board", ""), 200, "big board", &b)
	perStatus := map[string]int{}
	for _, x := range b.Tasks {
		perStatus[x.StatusID]++
	}
	for _, s := range b.Statuses {
		if perStatus[s.ID] > DefaultTaskPage {
			t.Fatalf("status %s: %d tasks in the initial page", s.ID, perStatus[s.ID])
		}
		if more := b.TaskCounts[s.ID].Total > perStatus[s.ID]; more != b.TaskPages[s.ID].HasMore || more != (b.TaskPages[s.ID].NextCursor != nil) {
			t.Fatalf("status %s: %d of %d loaded, page state %+v", s.ID, perStatus[s.ID], b.TaskCounts[s.ID].Total, b.TaskPages[s.ID])
		}
	}
	if b.TaskCounts[doing].Total != 5100 || perStatus[doing] != DefaultTaskPage {
		t.Fatalf("big column: %d of %d", perStatus[doing], b.TaskCounts[doing].Total)
	}
	must(do(alice, "GET", P+"/board?limit=50", ""), 200, "big board, limit 50", &b)
	if b.TaskPages[doing].NextCursor == nil {
		t.Fatal("big board: no cursor")
	}
	lastDoing := ""
	for _, x := range b.Tasks {
		if x.StatusID == doing {
			lastDoing = x.Position
		}
	}
	var deep pageResp
	must(do(alice, "GET", tasksURL(doing, *b.TaskPages[doing].NextCursor, 50, false), ""), 200, "big column page 2", &deep)
	if len(deep.Tasks) != 50 || !deep.HasMore || deep.Tasks[0].Position <= lastDoing {
		t.Fatalf("big column page 2: %d tasks, first %q after %q", len(deep.Tasks), deep.Tasks[0].Position, lastDoing)
	}
}

func mustUUID(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	var u pgtype.UUID
	if err := u.Scan(s); err != nil {
		t.Fatal(err)
	}
	return u
}
