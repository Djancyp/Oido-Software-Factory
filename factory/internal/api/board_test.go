package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Board endpoints against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestBoard
func TestBoardFlow(t *testing.T) {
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
	type status struct{ ID, Name, Category, Position string }
	type task struct {
		ID, Position, Title, Priority string
		Number                        int
		StatusID                      string   `json:"status_id"`
		CompletedAt                   *string  `json:"completed_at"`
		ArchivedAt                    *string  `json:"archived_at"`
		DueAt                         *string  `json:"due_at"`
		EstimateMin                   *int     `json:"estimate_min"`
		TagIDs                        []string `json:"tag_ids"`
	}
	type boardResp struct {
		Project  struct{ Key string }
		Statuses []status
		Tasks    []task
		Tags     []struct{ ID, Name string }
	}

	var proj, bobProj struct{ ID string }
	must(do(alice, "POST", "/projects", `{"name":"Oido Software Factory"}`), 201, "create project", &proj)
	must(do(bob, "POST", "/projects", `{"name":"Bob"}`), 201, "bob project", &bobProj)
	P, BP := "/projects/"+proj.ID, "/projects/"+bobProj.ID

	var b boardResp
	must(do(alice, "GET", P+"/board", ""), 200, "board", &b)
	if b.Project.Key != "OSF" || len(b.Statuses) != 9 || len(b.Tasks) != 0 {
		t.Fatalf("seeded board: %+v", b)
	}
	todo, doing, done := b.Statuses[0], b.Statuses[3], b.Statuses[8] // 8: Released
	var bb boardResp
	must(do(bob, "GET", BP+"/board", ""), 200, "bob board", &bb)
	bobStatus := bb.Statuses[0].ID

	// --- authz: other user's project, or ids from another project → 404/400
	must(do(bob, "GET", P+"/board", ""), 404, "read foreign board")
	must(do(bob, "POST", P+"/tasks", `{"title":"x","status_id":"`+todo.ID+`"}`), 404, "create in foreign project")
	must(do(alice, "POST", P+"/tasks", `{"title":"x","status_id":"`+bobStatus+`"}`), 400, "create with foreign status")
	must(do(alice, "POST", P+"/tasks", `{"title":"x"}`), 400, "missing status")
	must(do(alice, "POST", P+"/tasks", `{"title":" ","status_id":"`+todo.ID+`"}`), 400, "blank title")
	must(do(alice, "POST", P+"/tasks", `{"title":"x","status_id":"`+todo.ID+`","bogus":1}`), 400, "unknown field")
	must(do(alice, "POST", P+"/tasks", `{"title":"x","status_id":"`+todo.ID+`","priority":"meh"}`), 400, "bad priority")
	must(do(alice, "POST", P+"/tasks", `{"title":"x","status_id":"`+todo.ID+`","start_at":"2027-01-05","due_at":"2027-01-01"}`), 400, "due before start")

	// --- create: numbers 1..3, each new task on top of its column
	var t1, t2, t3 task
	must(do(alice, "POST", P+"/tasks", `{"title":"one","status_id":"`+todo.ID+`","priority":"high","due_at":"2027-01-10"}`), 201, "t1", &t1)
	must(do(alice, "POST", P+"/tasks", `{"title":"two","status_id":"`+todo.ID+`"}`), 201, "t2", &t2)
	must(do(alice, "POST", P+"/tasks", `{"title":"three","status_id":"`+done.ID+`"}`), 201, "t3", &t3)
	if t1.Number != 1 || t2.Number != 2 || t3.Number != 3 || t2.Position >= t1.Position || t2.Priority != "none" {
		t.Fatalf("create: %+v %+v %+v", t1, t2, t3)
	}
	if t1.CompletedAt != nil || t3.CompletedAt == nil {
		t.Fatalf("completed_at on create: t1 %v t3 %v", t1.CompletedAt, t3.CompletedAt)
	}

	// --- get by number / key
	var got task
	must(do(alice, "GET", P+"/tasks/OSF-1", ""), 200, "get by key", &got)
	if got.ID != t1.ID {
		t.Fatalf("get by key: %+v", got)
	}
	must(do(alice, "GET", P+"/tasks/2", ""), 200, "get by number")
	must(do(alice, "GET", P+"/tasks/OSF-99", ""), 404, "missing number")
	must(do(bob, "GET", P+"/tasks/1", ""), 404, "foreign task")

	// --- patch: absent kept, null clears
	must(do(alice, "PATCH", P+"/tasks/"+t1.ID, `{"title":"uno","estimate_min":30}`), 200, "patch", &got)
	if got.Title != "uno" || got.Priority != "high" || got.DueAt == nil || *got.EstimateMin != 30 {
		t.Fatalf("patch keep: %+v", got)
	}
	must(do(alice, "PATCH", P+"/tasks/"+t1.ID, `{"due_at":null,"priority":null}`), 200, "patch clear", &got)
	if got.DueAt != nil || got.Priority != "none" || got.Title != "uno" {
		t.Fatalf("patch clear: %+v", got)
	}
	must(do(alice, "PATCH", P+"/tasks/"+t1.ID, `{"status_id":"`+doing.ID+`"}`), 400, "status via patch")
	must(do(bob, "PATCH", P+"/tasks/"+t1.ID, `{"title":"hax"}`), 404, "patch foreign")

	// --- move: to top, across columns, completed_at follows category
	must(do(alice, "POST", P+"/tasks/"+t2.ID+"/move", `{"status_id":"`+todo.ID+`","after_id":null}`), 200, "move to top", &got)
	if got.Position >= t1.Position {
		t.Fatalf("move to top: %s !< %s", got.Position, t1.Position)
	}
	must(do(alice, "POST", P+"/tasks/"+t1.ID+"/move", `{"status_id":"`+done.ID+`","after_id":"`+t3.ID+`"}`), 200, "move to done", &got)
	if got.StatusID != done.ID || got.CompletedAt == nil || got.Position <= t3.Position {
		t.Fatalf("move to done: %+v", got)
	}
	must(do(alice, "POST", P+"/tasks/"+t1.ID+"/move", `{"status_id":"`+doing.ID+`"}`), 200, "move out of done", &got)
	if got.CompletedAt != nil {
		t.Fatalf("completed_at kept after leaving done")
	}
	must(do(alice, "POST", P+"/tasks/"+t1.ID+"/move", `{"status_id":"`+bobStatus+`"}`), 400, "move to foreign status")
	must(do(alice, "POST", P+"/tasks/"+t1.ID+"/move", `{"status_id":"`+todo.ID+`","after_id":"`+t3.ID+`"}`), 400, "after_id in other status")
	must(do(alice, "POST", P+"/tasks/"+t1.ID+"/move", `{"status_id":"`+doing.ID+`","after_id":"`+t1.ID+`"}`), 400, "after self")
	must(do(bob, "POST", P+"/tasks/"+t1.ID+"/move", `{"status_id":"`+todo.ID+`"}`), 404, "move foreign")

	// --- concurrency: 20 parallel inserts after the same card, then 20
	// parallel moves; positions stay unique and every request succeeds.
	var anchor task
	must(do(alice, "POST", P+"/tasks", `{"title":"anchor","status_id":"`+doing.ID+`"}`), 201, "anchor", &anchor)
	ids := make([]string, 20)
	for i := range ids {
		var x task
		must(do(alice, "POST", P+"/tasks", fmt.Sprintf(`{"title":"c%d","status_id":"%s"}`, i, todo.ID)), 201, "bulk", &x)
		ids[i] = x.ID
	}
	var wg sync.WaitGroup
	codes := make([]int, len(ids))
	for i, id := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = do(alice, "POST", P+"/tasks/"+id+"/move", `{"status_id":"`+doing.ID+`","after_id":"`+anchor.ID+`"}`).Code
		}()
	}
	wg.Wait()
	for i, c := range codes {
		if c != 200 {
			t.Fatalf("concurrent move %d: %d", i, c)
		}
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board after moves", &b)
	seen := map[string]bool{}
	inDoing := 0
	prev := map[string]string{}
	for _, x := range b.Tasks {
		k := x.StatusID + "/" + x.Position
		if seen[k] {
			t.Fatalf("duplicate position %s", k)
		}
		seen[k] = true
		if x.Position <= prev[x.StatusID] {
			t.Fatalf("board not ordered in %s", x.StatusID)
		}
		prev[x.StatusID] = x.Position
		if x.StatusID == doing.ID {
			inDoing++
		}
	}
	if inDoing != 22 { // t1 + anchor + 20
		t.Fatalf("doing has %d tasks, want 22", inDoing)
	}

	// --- statuses
	var blocked status
	must(do(alice, "POST", P+"/statuses", `{"name":"Blocked","color":"#FF0000"}`), 201, "create status", &blocked)
	if blocked.Category != "active" || blocked.Position <= done.Position {
		t.Fatalf("new status: %+v", blocked)
	}
	must(do(alice, "POST", P+"/statuses", `{"name":"Blocked"}`), 409, "duplicate status")
	must(do(alice, "POST", P+"/statuses", `{"name":"x","color":"red"}`), 400, "bad color")
	must(do(alice, "POST", P+"/statuses", `{"name":"x","category":"nope"}`), 400, "bad category")
	must(do(alice, "POST", P+"/statuses", `{"name":"x","wip_limit":0}`), 400, "bad wip")
	must(do(bob, "POST", P+"/statuses", `{"name":"x"}`), 404, "status in foreign project")
	must(do(alice, "POST", P+"/statuses/"+blocked.ID+"/move", `{"after_id":"`+todo.ID+`"}`), 200, "move status", &blocked)
	if !(blocked.Position > todo.Position && blocked.Position < doing.Position) {
		t.Fatalf("status move: %s not between %s and %s", blocked.Position, todo.Position, doing.Position)
	}
	must(do(alice, "POST", P+"/statuses/"+blocked.ID+"/move", `{"after_id":"`+bobStatus+`"}`), 400, "move after foreign status")
	must(do(alice, "PATCH", P+"/statuses/"+blocked.ID, `{"wip_limit":3}`), 200, "patch wip")
	must(do(alice, "PATCH", P+"/statuses/"+blocked.ID, `{"name":"In progress"}`), 409, "rename to existing")
	// recategorise doing → done: its tasks get completed_at
	must(do(alice, "PATCH", P+"/statuses/"+doing.ID, `{"category":"done"}`), 200, "recategorise")
	must(do(alice, "GET", P+"/tasks/OSF-1", ""), 200, "t1 after recategorise", &got)
	if got.CompletedAt == nil {
		t.Fatal("completed_at not synced on category change")
	}
	must(do(alice, "DELETE", P+"/statuses/"+doing.ID, ""), 409, "delete non-empty status")
	must(do(alice, "PATCH", P+"/tasks/"+anchor.ID, `{"archived":true}`), 200, "archive", &got)
	if got.ArchivedAt == nil {
		t.Fatal("archive not set")
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board", &b)
	for _, x := range b.Tasks {
		if x.ID == anchor.ID {
			t.Fatal("archived task on board")
		}
	}
	must(do(alice, "GET", P+"/board?archived=1", ""), 200, "board archived", &b)
	if len(b.Tasks) != 24 {
		t.Fatalf("board with archived: %d tasks, want 24", len(b.Tasks))
	}
	must(do(alice, "DELETE", P+"/statuses/"+blocked.ID, ""), 204, "delete empty status")
	must(do(bob, "DELETE", P+"/statuses/"+todo.ID, ""), 404, "delete foreign status")
	for _, s := range bb.Statuses[1:] {
		must(do(bob, "DELETE", BP+"/statuses/"+s.ID, ""), 204, "bob deletes status")
	}
	must(do(bob, "DELETE", BP+"/statuses/"+bobStatus, ""), 409, "delete last status")

	// --- tags
	var tag, bobTag struct{ ID, Name, Color string }
	must(do(alice, "POST", P+"/tags", `{"name":"bug","color":"#EF4444"}`), 201, "tag", &tag)
	must(do(bob, "POST", BP+"/tags", `{"name":"bug"}`), 201, "bob tag", &bobTag)
	must(do(alice, "POST", P+"/tags", `{"name":"bug"}`), 409, "dup tag")
	must(do(alice, "POST", P+"/tags", `{}`), 400, "tag without name")
	must(do(bob, "POST", P+"/tags", `{"name":"x"}`), 404, "tag in foreign project")
	must(do(alice, "PUT", P+"/tasks/"+t1.ID+"/tags/"+tag.ID, ""), 204, "attach")
	must(do(alice, "PUT", P+"/tasks/"+t1.ID+"/tags/"+tag.ID, ""), 204, "attach again")
	must(do(alice, "PUT", P+"/tasks/"+t1.ID+"/tags/"+bobTag.ID, ""), 404, "attach foreign tag")
	must(do(bob, "PUT", BP+"/tasks/"+t1.ID+"/tags/"+bobTag.ID, ""), 404, "attach to foreign task")
	must(do(alice, "GET", P+"/tasks/1", ""), 200, "task tags", &got)
	if len(got.TagIDs) != 1 || got.TagIDs[0] != tag.ID {
		t.Fatalf("tag_ids: %v", got.TagIDs)
	}
	must(do(alice, "PATCH", P+"/tags/"+tag.ID, `{"color":"#00ff00"}`), 200, "patch tag", &tag)
	if tag.Name != "bug" || tag.Color != "#00ff00" {
		t.Fatalf("patch tag: %+v", tag)
	}
	must(do(bob, "PATCH", P+"/tags/"+tag.ID, `{"name":"x"}`), 404, "patch foreign tag")
	must(do(alice, "DELETE", P+"/tasks/"+t1.ID+"/tags/"+tag.ID, ""), 204, "detach")
	must(do(alice, "DELETE", P+"/tasks/"+t1.ID+"/tags/"+tag.ID, ""), 404, "detach again")
	must(do(alice, "DELETE", P+"/tags/"+tag.ID, ""), 204, "delete tag")

	// --- dependencies: t1 blocked by t2, t2 by t3; cycles and foreign ids refused
	D := func(a, b task) string { return P + "/tasks/" + a.ID + "/blockers/" + b.ID }
	must(do(alice, "PUT", D(t1, t2), ""), 204, "add blocker")
	must(do(alice, "PUT", D(t1, t2), ""), 204, "add blocker again")
	must(do(alice, "PUT", D(t2, t3), ""), 204, "chain blocker")
	must(do(alice, "PUT", D(t3, t1), ""), 409, "transitive cycle")
	must(do(alice, "PUT", D(t2, t1), ""), 409, "direct cycle")
	must(do(alice, "PUT", D(t1, t1), ""), 400, "self block")
	must(do(bob, "PUT", D(t1, t3), ""), 404, "blocker in foreign project")
	var bobTask task
	must(do(bob, "POST", BP+"/tasks", `{"title":"b","status_id":"`+bobStatus+`"}`), 201, "bob task", &bobTask)
	must(do(alice, "PUT", D(t1, bobTask), ""), 404, "foreign blocker task")
	type dep struct {
		TaskID          string `json:"task_id"`
		BlockerID       string `json:"blocker_id"`
		BlockerDone     bool   `json:"blocker_done"`
		BlockerArchived bool   `json:"blocker_archived"`
		BlockerNumber   int    `json:"blocker_number"`
		BlockerTitle    string `json:"blocker_title"`
		TaskNumber      int    `json:"task_number"`
		TaskTitle       string `json:"task_title"`
	}
	var deps struct{ Deps []dep }
	edge := func() dep { // t1 ← t2, as the board sends it
		t.Helper()
		must(do(alice, "GET", P+"/board", ""), 200, "board deps", &deps)
		for _, d := range deps.Deps {
			if d.TaskID == t1.ID && d.BlockerID == t2.ID {
				return d
			}
		}
		t.Fatalf("board deps: no t1 ← t2 in %+v", deps.Deps)
		return dep{}
	}
	// labels and done state come with the edge: the board's columns are paged,
	// so the blocker may not be loaded (OSF-91)
	var t1Title, t2Title string
	pool.QueryRow(ctx, "SELECT (SELECT title FROM tasks WHERE id = $1), (SELECT title FROM tasks WHERE id = $2)", t1.ID, t2.ID).Scan(&t1Title, &t2Title)
	if d := edge(); len(deps.Deps) != 2 || d.BlockerDone || d.BlockerArchived || d.BlockerNumber != t2.Number ||
		d.BlockerTitle != t2Title || d.TaskNumber != t1.Number || d.TaskTitle != t1Title {
		t.Fatalf("board deps: %+v", deps.Deps)
	}
	var doneCol, t2Col string
	pool.QueryRow(ctx, "SELECT id::text FROM board_statuses WHERE project_id = $1 AND category = 'done' LIMIT 1", proj.ID).Scan(&doneCol)
	pool.QueryRow(ctx, "SELECT status_id::text FROM tasks WHERE id = $1", t2.ID).Scan(&t2Col)
	must(do(alice, "POST", P+"/tasks/"+t2.ID+"/move", `{"status_id":"`+doneCol+`"}`), 200, "blocker done")
	pool.Exec(ctx, "UPDATE tasks SET archived_at = now() WHERE id = $1", t2.ID)
	if d := edge(); !d.BlockerDone || !d.BlockerArchived {
		t.Fatalf("done + archived blocker: %+v", d)
	}
	pool.Exec(ctx, "UPDATE tasks SET archived_at = NULL WHERE id = $1", t2.ID)
	must(do(alice, "POST", P+"/tasks/"+t2.ID+"/move", `{"status_id":"`+t2Col+`"}`), 200, "blocker back")
	var gotDeps struct {
		BlockerIDs []string `json:"blocker_ids"`
	}
	must(do(alice, "GET", P+"/tasks/1", ""), 200, "task blockers", &gotDeps)
	if len(gotDeps.BlockerIDs) != 1 || gotDeps.BlockerIDs[0] != t2.ID {
		t.Fatalf("blocker_ids: %v", gotDeps.BlockerIDs)
	}
	must(do(bob, "DELETE", D(t1, t2), ""), 404, "remove foreign blocker")
	must(do(alice, "DELETE", D(t1, t2), ""), 204, "remove blocker")
	must(do(alice, "DELETE", D(t1, t2), ""), 404, "remove blocker again")

	// --- ready gate: agent_role only on todo columns; ranks + reasons
	must(do(alice, "PATCH", P+"/statuses/"+todo.ID, `{"agent_role":"review"}`), 400, "bad agent_role")
	must(do(alice, "PATCH", P+"/statuses/"+done.ID, `{"agent_role":"code"}`), 400, "agent_role on done column")
	must(do(alice, "POST", P+"/statuses", `{"name":"R","agent_role":"code"}`), 400, "agent_role on create")
	var ready status
	must(do(alice, "POST", P+"/statuses", `{"name":"Ready","category":"todo"}`), 201, "ready column", &ready)
	must(do(alice, "PATCH", P+"/statuses/"+ready.ID, `{"agent_role":"code"}`), 200, "flag ready")
	var ra, rb task
	must(do(alice, "POST", P+"/tasks", `{"title":"ra","status_id":"`+ready.ID+`","priority":"normal"}`), 201, "ra", &ra)
	must(do(alice, "POST", P+"/tasks", `{"title":"rb","status_id":"`+ready.ID+`","priority":"urgent"}`), 201, "rb", &rb)
	must(do(alice, "POST", P+"/tasks", `{"title":"x","status_id":"`+todo.ID+`","actionable":true}`), 400, "actionable on create")
	must(do(alice, "PATCH", P+"/tasks/"+ra.ID, `{"actionable":true}`), 200, "judge ra")
	must(do(alice, "PATCH", P+"/tasks/"+rb.ID, `{"actionable":true}`), 200, "judge rb")
	must(do(alice, "PUT", P+"/tasks/"+rb.ID+"/blockers/"+t2.ID, ""), 204, "block rb")
	type rq struct {
		Tasks []struct {
			ID      string
			Rank    int
			Reasons []string
		}
	}
	var q rq
	must(do(bob, "GET", P+"/ready", ""), 404, "foreign ready")
	must(do(alice, "GET", P+"/ready", ""), 200, "ready", &q)
	if len(q.Tasks) != 2 || q.Tasks[0].ID != ra.ID || q.Tasks[0].Rank != 1 || q.Tasks[1].Rank != 0 || q.Tasks[1].Reasons[0] != "blocked" {
		t.Fatalf("ready while rb blocked: %+v", q.Tasks)
	}
	must(do(alice, "DELETE", P+"/tasks/"+rb.ID+"/blockers/"+t2.ID, ""), 204, "unblock rb")
	must(do(alice, "GET", P+"/ready", ""), 200, "ready", &q)
	if q.Tasks[0].ID != rb.ID || q.Tasks[0].Rank != 1 || q.Tasks[1].Rank != 2 {
		t.Fatalf("urgent first: %+v", q.Tasks)
	}
	must(do(alice, "PATCH", P+"/tasks/"+rb.ID, `{"actionable":null}`), 200, "unjudge rb")
	must(do(alice, "PATCH", P+"/statuses/"+ready.ID, `{"category":"active"}`), 200, "ready → active clears flag", &ready)
	must(do(alice, "GET", P+"/ready", ""), 200, "ready", &q)
	if len(q.Tasks) != 0 {
		t.Fatalf("flag not cleared with category: %+v", q.Tasks)
	}
	for _, x := range []task{ra, rb} {
		must(do(alice, "DELETE", P+"/tasks/"+x.ID, ""), 204, "cleanup ready task")
	}
	must(do(alice, "DELETE", P+"/statuses/"+ready.ID, ""), 204, "cleanup ready column")

	// --- checklist
	type item struct {
		ID, Text, Position string
		Done               bool
	}
	CL := P + "/tasks/" + t1.ID + "/checklist"
	list := func() []item {
		t.Helper()
		var d struct{ Checklist []item }
		must(do(alice, "GET", P+"/tasks/1", ""), 200, "task checklist", &d)
		if d.Checklist == nil {
			t.Fatal("checklist missing from task detail")
		}
		return d.Checklist
	}
	order := func(want string) {
		t.Helper()
		got := ""
		for _, x := range list() {
			got += x.Text
		}
		if got != want {
			t.Fatalf("checklist order %q, want %q", got, want)
		}
	}
	order("")
	var ia, ib, ic, id2 item
	must(do(alice, "POST", CL, `{"text":" a "}`), 201, "add a", &ia)
	must(do(alice, "POST", CL, `{"text":"b"}`), 201, "add b", &ib)
	must(do(alice, "POST", CL, `{"text":"c","after_id":"`+ia.ID+`"}`), 201, "add c after a", &ic)
	must(do(alice, "POST", CL, `{"text":"d","after_id":"`+ib.ID+`"}`), 201, "add d after last", &id2)
	order("acbd")
	for body, what := range map[string]string{
		`{}`: "no text", `{"text":"  "}`: "blank", `{"text":"x","bogus":1}`: "unknown field",
		`{"text":"` + strings.Repeat("é", 501) + `"}`:  "too long",
		`{"text":"x","after_id":"` + bobTask.ID + `"}`: "after_id not an item",
	} {
		must(do(alice, "POST", CL, body), 400, "add: "+what)
	}
	must(do(alice, "PATCH", CL+"/"+ia.ID, `{"done":true}`), 200, "check off", &ia)
	if !ia.Done || ia.Text != "a" {
		t.Fatalf("check off: %+v", ia)
	}
	must(do(alice, "PATCH", CL+"/"+ia.ID, `{"text":"A"}`), 200, "rename", &ia)
	if !ia.Done || ia.Text != "A" {
		t.Fatalf("rename: %+v", ia)
	}
	for _, body := range []string{`{}`, `{"text":null}`, `{"done":null}`, `{"position":"a"}`} {
		must(do(alice, "PATCH", CL+"/"+ia.ID, body), 400, "patch "+body)
	}
	must(do(alice, "POST", CL+"/"+ib.ID+"/move", `{"after_id":null}`), 200, "move to top")
	order("bAcd")
	must(do(alice, "POST", CL+"/"+ib.ID+"/move", `{"after_id":"`+id2.ID+`"}`), 200, "move to end")
	order("Acdb")
	must(do(alice, "POST", CL+"/"+ib.ID+"/move", `{"after_id":"`+ia.ID+`"}`), 200, "move between")
	order("Abcd")
	must(do(alice, "POST", CL+"/"+ib.ID+"/move", `{"after_id":"`+ib.ID+`"}`), 400, "move after itself")

	var counts struct {
		Checklist map[string]struct{ Done, Total int }
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board counts", &counts)
	if c := counts.Checklist[t1.ID]; len(counts.Checklist) != 1 || c.Done != 1 || c.Total != 4 {
		t.Fatalf("board checklist: %+v", counts.Checklist)
	}

	// another project, or the right item under the wrong task → 404
	must(do(alice, "POST", P+"/tasks/"+bobTask.ID+"/checklist", `{"text":"x"}`), 404, "add to foreign task")
	for _, x := range []struct{ user, base string }{
		{bob, CL}, {bob, BP + "/tasks/" + bobTask.ID + "/checklist"}, {alice, P + "/tasks/" + t2.ID + "/checklist"},
	} {
		must(do(x.user, "PATCH", x.base+"/"+ia.ID, `{"done":false}`), 404, "patch via "+x.base)
		must(do(x.user, "POST", x.base+"/"+ia.ID+"/move", `{}`), 404, "move via "+x.base)
		must(do(x.user, "DELETE", x.base+"/"+ia.ID, ""), 404, "delete via "+x.base)
	}
	must(do(bob, "POST", CL, `{"text":"x"}`), 404, "add in foreign project")

	// every item moved at once, all behind the same one: none lost, none tied
	for range 5 {
		moves := []string{ib.ID, ic.ID, id2.ID}
		mc := make([]int, len(moves))
		for i, mid := range moves {
			wg.Add(1)
			go func() {
				defer wg.Done()
				mc[i] = do(alice, "POST", CL+"/"+mid+"/move", `{"after_id":"`+ia.ID+`"}`).Code
			}()
		}
		wg.Wait()
		for i, c := range mc {
			if c != 200 {
				t.Fatalf("concurrent checklist move %d: %d", i, c)
			}
		}
		items := list()
		if len(items) != 4 || items[0].ID != ia.ID {
			t.Fatalf("after concurrent moves: %+v", items)
		}
		for i := 1; i < len(items); i++ {
			if items[i].Position <= items[i-1].Position {
				t.Fatalf("checklist positions not increasing: %+v", items)
			}
		}
	}
	if _, err := pool.Exec(ctx, "INSERT INTO checklist_items (project_id, task_id, text, position) VALUES ($1, $2, 'dup', $3)", proj.ID, t1.ID, ia.Position); !isPg(err, "23505") {
		t.Fatalf("duplicate position: got %v, want unique violation", err)
	}

	must(do(alice, "DELETE", CL+"/"+ib.ID, ""), 204, "delete item")
	must(do(alice, "DELETE", CL+"/"+ib.ID, ""), 404, "delete item again")
	if n := len(list()); n != 3 {
		t.Fatalf("after delete: %d items, want 3", n)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO checklist_items (project_id, task_id, text, position)
		SELECT $1::uuid, $2::uuid, 'fill', 'zz' || lpad(g::text, 3, '0') || '1' FROM generate_series(1, $3::int) g`, proj.ID, t1.ID, MaxChecklistItems-3); err != nil {
		t.Fatal(err)
	}
	must(do(alice, "POST", CL, `{"text":"one too many"}`), 400, "past the cap")
	var audited int
	if err := pool.QueryRow(ctx, "SELECT count(DISTINCT action) FROM audit_events WHERE project_id = $1 AND action LIKE 'task.checklist%'", proj.ID).Scan(&audited); err != nil || audited != 4 {
		t.Fatalf("checklist audit actions: %d (%v), want 4", audited, err)
	}

	// --- delete task, numbers never reused
	must(do(bob, "DELETE", P+"/tasks/"+t3.ID, ""), 404, "delete foreign task")
	must(do(alice, "DELETE", P+"/tasks/"+t3.ID, ""), 204, "delete task")
	must(do(alice, "POST", P+"/tasks", `{"title":"after","status_id":"`+todo.ID+`"}`), 201, "create after delete", &got)
	if got.Number != 27 { // ra=25, rb=26 (deleted), never reused
		t.Fatalf("number after delete: %d, want 27", got.Number)
	}
	must(do(alice, "DELETE", P, ""), 204, "delete project cascades board")
}

// DATABASE_URL=... go test ./internal/api -run TestBoardBulk
func TestBoardBulk(t *testing.T) {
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

	var alice string
	if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&alice); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)

	h := (&Server{Q: store.New(pool), DB: pool}).Routes()
	must := func(method, path, body string, code int, out ...any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", alice)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("%s %s %.200s: got %d %q, want %d", method, path, body, rec.Code, rec.Body.String(), code)
		}
		if len(out) > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), out[0]); err != nil {
				t.Fatal(err)
			}
		}
	}
	type task struct {
		ID, Position, Priority string
		StatusID               string   `json:"status_id"`
		ArchivedAt             *string  `json:"archived_at"`
		TagIDs                 []string `json:"tag_ids"`
	}
	type boardResp struct {
		Statuses []struct{ ID string }
		Tasks    []task
	}
	var proj, other struct{ ID string }
	must("POST", "/projects", `{"name":"Bulk"}`, 201, &proj)
	must("POST", "/projects", `{"name":"Other"}`, 201, &other)
	P, OP := "/projects/"+proj.ID, "/projects/"+other.ID
	var b, ob boardResp
	must("GET", P+"/board", "", 200, &b)
	must("GET", OP+"/board", "", 200, &ob)
	todo, done := b.Statuses[0].ID, b.Statuses[8].ID

	create := func(base, status string) string {
		t.Helper()
		var x task
		must("POST", base+"/tasks", `{"title":"x","description":"secret words","status_id":"`+status+`"}`, 201, &x)
		return x.ID
	}
	t1, t2, t3 := create(P, todo), create(P, todo), create(P, done)
	foreign := create(OP, ob.Statuses[0].ID)
	var tag, foreignTag struct{ ID string }
	must("POST", P+"/tags", `{"name":"bug"}`, 201, &tag)
	must("POST", OP+"/tags", `{"name":"bug"}`, 201, &foreignTag)

	bulk := func(code int, action, extra string, ids ...string) {
		t.Helper()
		list, _ := json.Marshal(append([]string{}, ids...))
		must("POST", P+"/tasks/bulk", `{"action":"`+action+`","task_ids":`+string(list)+extra+`}`, code)
	}
	state := func() map[string]task {
		t.Helper()
		var b boardResp
		must("GET", P+"/board?archived=1", "", 200, &b)
		out := map[string]task{}
		for _, x := range b.Tasks {
			out[x.ID] = x
		}
		return out
	}
	events := func() (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE project_id = $1 AND action LIKE 'task.bulk%'", proj.ID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// all-or-nothing: the good ids come first, so their writes must roll back
	before := state()
	unknown := "00000000-0000-0000-0000-000000000000"
	for _, bad := range []string{foreign, unknown} {
		bulk(404, "move", `,"status_id":"`+done+`"`, t1, t2, bad)
		bulk(404, "priority", `,"priority":"urgent"`, t1, t2, bad)
		bulk(404, "tag", `,"tag_id":"`+tag.ID+`"`, t1, t2, bad)
		bulk(404, "archive", "", t1, t2, bad)
	}
	bulk(404, "tag", `,"tag_id":"`+foreignTag.ID+`"`, t1)
	bulk(400, "move", `,"status_id":"`+ob.Statuses[0].ID+`"`, t1)
	bulk(400, "move", "", t1)
	bulk(400, "priority", `,"priority":"meh"`, t1)
	bulk(400, "tag", "", t1)
	bulk(400, "delete", "", t1) // not archived
	bulk(400, "archive", "")
	over := make([]string, maxBulkTasks+1)
	for i := range over {
		over[i] = t1
	}
	bulk(400, "archive", "", over...)
	if after := state(); fmt.Sprint(after) != fmt.Sprint(before) || events() != 0 {
		t.Fatalf("failed requests wrote: %d events, %+v", events(), after)
	}

	// move: top of the column (newest first, OSF-101), in selection order
	bulk(204, "move", `,"status_id":"`+done+`"`, t2, t1)
	s := state()
	if s[t1].StatusID != done || s[t2].StatusID != done || !(s[t2].Position < s[t1].Position && s[t1].Position < s[t3].Position) {
		t.Fatalf("move: %+v", s)
	}
	bulk(204, "priority", `,"priority":"high"`, t1, t2)
	bulk(204, "tag", `,"tag_id":"`+tag.ID+`"`, t1)
	bulk(204, "tag", `,"tag_id":"`+tag.ID+`"`, t1, t2) // t1 has it already
	bulk(204, "archive", "", t1, t2)
	s = state()
	for _, id := range []string{t1, t2} {
		if s[id].Priority != "high" || s[id].ArchivedAt == nil || len(s[id].TagIDs) != 1 {
			t.Fatalf("after bulk: %+v", s[id])
		}
	}
	if s[t3].Priority != "none" || s[t3].ArchivedAt != nil {
		t.Fatalf("unselected task changed: %+v", s[t3])
	}

	// one event per request, keys and no descriptions
	if n := events(); n != 5 {
		t.Fatalf("audit events: %d, want 5", n)
	}
	var detail string
	if err := pool.QueryRow(ctx, "SELECT detail::text FROM audit_events WHERE project_id = $1 AND action = 'task.bulk_move'", proj.ID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, `"count": 2`) || !strings.Contains(detail, `-2", "`) || strings.Contains(detail, "secret") {
		t.Fatalf("detail: %s", detail)
	}

	// delete: archived only (t1, t2 are; t3 isn't), all or nothing; linked tasks leave a tombstone
	inst := time.Now().UnixNano()
	repo := inst + 1
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(sql, err)
		}
	}
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/bulk', false)", inst, repo)
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", proj.ID, inst, repo)
	exec(`INSERT INTO task_github (task_id, project_id, github_repo_id, issue_number, issue_node_id, snapshot, remote_updated_at)
		VALUES ($1, $2, $3, 7, 'N7', '{"title":"x","body":"","closed":false,"labels":[]}', now())`, t2, proj.ID, repo)
	tombstones := func() (n int) {
		pool.QueryRow(ctx, "SELECT count(*) FROM github_ignored_issues WHERE github_repo_id = $1", repo).Scan(&n)
		return
	}
	before = state()
	bulk(400, "delete", "", t1, t2, t3) // t3 not archived
	bulk(404, "delete", "", t1, t2, foreign)
	bulk(404, "delete", "", t1, t2, unknown)
	asJSON := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	if after := state(); asJSON(after) != asJSON(before) || tombstones() != 0 || events() != 5 {
		t.Fatalf("failed deletes wrote: %d events, %d tombstones, %+v", events(), tombstones(), after)
	}
	bulk(204, "delete", "", t1, t2)
	s = state()
	if _, ok := s[t1]; ok || len(s) != 1 || tombstones() != 1 {
		t.Fatalf("after delete: %d tombstones, %+v", tombstones(), s)
	}
	if err := pool.QueryRow(ctx, "SELECT detail::text FROM audit_events WHERE project_id = $1 AND action = 'task.bulk_delete'", proj.ID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, `"count": 2`) {
		t.Fatalf("delete detail: %s", detail)
	}
	must("DELETE", P, "", 204)
	must("DELETE", OP, "", 204)
}

// Subtasks, one level deep: API checks, DB trigger, board totals, delete
// promotion. Runs against the real dev Postgres like TestBoardFlow.
func TestBoardSubtasks(t *testing.T) {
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
	type status struct{ ID, Name, Category, Position string }
	type subtask struct {
		ID          string
		Number      int
		Title       string
		StatusID    string  `json:"status_id"`
		CompletedAt *string `json:"completed_at"`
	}
	type task struct {
		ID       string
		Number   int
		Title    string
		StatusID string    `json:"status_id"`
		ParentID *string   `json:"parent_id"`
		Subtasks []subtask `json:"subtasks"`
		Parent   *struct {
			Number int
			Title  string
		} `json:"parent"`
	}
	type boardResp struct {
		Project  struct{ Key string }
		Statuses []status
		Tasks    []struct {
			ID           string
			Number       int
			StatusID     string  `json:"status_id"`
			ParentID     *string `json:"parent_id"`
			SubtaskTotal int     `json:"subtask_total"`
			SubtaskDone  int     `json:"subtask_done"`
		}
	}

	var proj, bobProj struct{ ID string }
	must(do(alice, "POST", "/projects", `{"name":"Subtasks"}`), 201, "create project", &proj)
	must(do(bob, "POST", "/projects", `{"name":"Bob"}`), 201, "bob project", &bobProj)
	P, BP := "/projects/"+proj.ID, "/projects/"+bobProj.ID
	var b boardResp
	must(do(alice, "GET", P+"/board", ""), 200, "board", &b)
	todo, done := b.Statuses[0], b.Statuses[8]
	var bb boardResp
	must(do(bob, "GET", BP+"/board", ""), 200, "bob board", &bb)
	bobStatus := bb.Statuses[0].ID
	var bobTask task
	must(do(bob, "POST", BP+"/tasks", `{"title":"bob","status_id":"`+bobStatus+`"}`), 201, "bob task", &bobTask)

	var parent, other, child task
	must(do(alice, "POST", P+"/tasks", `{"title":"Parent","status_id":"`+todo.ID+`"}`), 201, "parent", &parent)
	must(do(alice, "POST", P+"/tasks", `{"title":"Other","status_id":"`+todo.ID+`"}`), 201, "other", &other)
	must(do(alice, "POST", P+"/tasks", `{"title":"Child","status_id":"`+todo.ID+`","parent_id":"`+parent.ID+`"}`), 201, "child", &child)
	if child.ParentID == nil || *child.ParentID != parent.ID {
		t.Fatalf("create child parent_id: %+v", child)
	}

	// GET task: parent lists subtasks; subtask links back to parent.
	var got task
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(parent.Number), ""), 200, "get parent", &got)
	if len(got.Subtasks) != 1 || got.Subtasks[0].ID != child.ID || got.Subtasks[0].Number != child.Number ||
		got.Subtasks[0].Title != "Child" || got.Subtasks[0].StatusID != todo.ID || got.Subtasks[0].CompletedAt != nil {
		t.Fatalf("parent subtasks: %+v", got.Subtasks)
	}
	if got.Parent != nil {
		t.Fatalf("parent has parent: %+v", got.Parent)
	}
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(child.Number), ""), 200, "get child", &got)
	if got.Parent == nil || got.Parent.Number != parent.Number || got.Parent.Title != "Parent" {
		t.Fatalf("child parent ref: %+v", got.Parent)
	}
	if len(got.Subtasks) != 0 {
		t.Fatalf("child subtasks/totals: %+v", got)
	}

	// GET board: subtasks stay ordinary cards; aggregates flow through.
	boardTask := func(id string) (id2 string, parentID *string, total, done int, ok bool) {
		for _, x := range b.Tasks {
			if x.ID == id {
				return x.ID, x.ParentID, x.SubtaskTotal, x.SubtaskDone, true
			}
		}
		return "", nil, 0, 0, false
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board", &b)
	if _, pid, total, done, ok := boardTask(parent.ID); !ok || pid != nil || total != 1 || done != 0 {
		t.Fatalf("board parent: ok=%v parent=%v total=%d done=%d", ok, pid, total, done)
	}
	if _, pid, total, done, ok := boardTask(child.ID); !ok || pid == nil || *pid != parent.ID || total != 0 || done != 0 {
		t.Fatalf("board child: ok=%v parent=%v total=%d done=%d", ok, pid, total, done)
	}

	// Completing a subtask updates parent totals; archiving excludes it.
	must(do(alice, "POST", P+"/tasks/"+child.ID+"/move", `{"status_id":"`+done.ID+`"}`), 200, "complete child", &got)
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(parent.Number), ""), 200, "get parent after done", &got)
	if len(got.Subtasks) != 1 || got.Subtasks[0].CompletedAt == nil {
		t.Fatalf("done totals: %+v", got)
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board after done", &b)
	if _, _, total, done, ok := boardTask(parent.ID); !ok || total != 1 || done != 1 {
		t.Fatalf("board done parent: ok=%v total=%d done=%d", ok, total, done)
	}
	must(do(alice, "PATCH", P+"/tasks/"+child.ID, `{"archived":true}`), 200, "archive child", &got)
	if got.ParentID == nil || *got.ParentID != parent.ID {
		t.Fatalf("archive cleared parent_id: %+v", got.ParentID)
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board archived child", &b)
	if _, _, total, done, ok := boardTask(parent.ID); !ok || total != 0 || done != 0 {
		t.Fatalf("archived child counted: ok=%v total=%d done=%d", ok, total, done)
	}
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(parent.Number), ""), 200, "get parent archived child", &got)
	if len(got.Subtasks) != 0 {
		t.Fatalf("archived child in task: %+v", got)
	}
	must(do(alice, "PATCH", P+"/tasks/"+child.ID, `{"archived":false}`), 200, "unarchive child", &got)
	if got.ParentID == nil || *got.ParentID != parent.ID {
		t.Fatalf("unarchive lost parent_id: %+v", got.ParentID)
	}

	// DB trigger backs the one-level rule even if the API check is bypassed.
	triggerErr := func(sql, what string, args ...any) {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		if !isPg(err, "23514") {
			t.Fatalf("trigger %s: got %v, want check_violation", what, err)
		}
	}
	triggerErr(`UPDATE tasks SET parent_id = id WHERE id = $1`, "self-parent", child.ID)
	triggerErr(`UPDATE tasks SET parent_id = $1 WHERE id = $2`, "parent is a subtask", child.ID, parent.ID)
	triggerErr(`UPDATE tasks SET parent_id = $1 WHERE id = $2`, "parent with children becomes subtask", other.ID, parent.ID)

	// API rejects self-parent, grandchild, task-with-children, foreign parent.
	must(do(alice, "PATCH", P+"/tasks/"+child.ID, `{"parent_id":"`+child.ID+`"}`), 400, "self parent")
	must(do(alice, "POST", P+"/tasks", `{"title":"Grandchild","status_id":"`+todo.ID+`","parent_id":"`+child.ID+`"}`), 400, "grandchild")
	must(do(alice, "PATCH", P+"/tasks/"+parent.ID, `{"parent_id":"`+other.ID+`"}`), 400, "parent with children")
	must(do(alice, "POST", P+"/tasks", `{"title":"Foreign parent","status_id":"`+todo.ID+`","parent_id":"`+bobTask.ID+`"}`), 400, "foreign parent on create")
	must(do(alice, "PATCH", P+"/tasks/"+child.ID, `{"parent_id":"`+bobTask.ID+`"}`), 400, "foreign parent on patch")
	must(do(alice, "PATCH", P+"/tasks/"+child.ID, `{"parent_id":"00000000-0000-0000-0000-000000000000"}`), 400, "missing parent")

	// Unrelated PATCH preserves parent_id; parent_id can be reparented/cleared.
	must(do(alice, "PATCH", P+"/tasks/"+child.ID, `{"title":"Child renamed"}`), 200, "unrelated patch", &got)
	if got.ParentID == nil || *got.ParentID != parent.ID {
		t.Fatalf("unrelated patch lost parent_id: %+v", got.ParentID)
	}
	must(do(alice, "PATCH", P+"/tasks/"+child.ID, `{"parent_id":"`+other.ID+`"}`), 200, "reparent", &got)
	if got.ParentID == nil || *got.ParentID != other.ID {
		t.Fatalf("reparent: %+v", got.ParentID)
	}
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(other.Number), ""), 200, "get new parent", &got)
	if len(got.Subtasks) != 1 || got.Subtasks[0].ID != child.ID {
		t.Fatalf("new parent subtasks: %+v", got.Subtasks)
	}
	must(do(alice, "PATCH", P+"/tasks/"+child.ID, `{"parent_id":null}`), 200, "clear parent", &got)
	if got.ParentID != nil {
		t.Fatalf("clear parent: %+v", got.ParentID)
	}
	got = task{}
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(child.Number), ""), 200, "get cleared child", &got)
	if got.Parent != nil {
		t.Fatalf("cleared child still has parent: %+v", got.Parent)
	}

	// Deleting a parent promotes its subtasks instead of deleting them.
	var p2, c2 task
	must(do(alice, "POST", P+"/tasks", `{"title":"Parent 2","status_id":"`+todo.ID+`"}`), 201, "parent 2", &p2)
	must(do(alice, "POST", P+"/tasks", `{"title":"Child 2","status_id":"`+todo.ID+`","parent_id":"`+p2.ID+`"}`), 201, "child 2", &c2)
	must(do(alice, "DELETE", P+"/tasks/"+p2.ID, ""), 204, "delete parent")
	got = task{}
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(c2.Number), ""), 200, "child survives parent delete", &got)
	if got.ParentID != nil || got.Parent != nil {
		t.Fatalf("promoted child still parented: %+v", got)
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board after parent delete", &b)
	if _, _, _, _, ok := boardTask(c2.ID); !ok {
		t.Fatal("promoted child missing from board")
	}

	must(do(alice, "DELETE", P, ""), 204, "delete project")
}
