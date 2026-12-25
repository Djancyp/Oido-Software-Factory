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

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Enforced WIP limits (OSF-137) against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestWipLimit
func TestWipLimit(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	logToTest(t)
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

	srv := &Server{Q: store.New(pool), DB: pool}
	owner, agentAPI := srv.Routes(), srv.AgentRoutes()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", alice)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		owner.ServeHTTP(rec, req)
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
	full := func(rec *httptest.ResponseRecorder, what string) {
		t.Helper()
		must(rec, 409, what)
		if !strings.HasPrefix(rec.Body.String(), "wip_limit: ") {
			t.Fatalf("%s: body %q, want wip_limit", what, rec.Body.String())
		}
	}

	var proj struct{ ID string }
	must(do("POST", "/projects", `{"name":"Wip"}`), 201, "project", &proj)
	P := "/projects/" + proj.ID
	type status struct {
		ID         string
		WipEnforce bool `json:"wip_enforce"`
	}
	var b struct{ Statuses []status }
	must(do("GET", P+"/board", ""), 200, "board", &b)
	todo, refine, ready, doing, review := b.Statuses[0].ID, b.Statuses[1].ID, b.Statuses[2].ID, b.Statuses[3].ID, b.Statuses[4].ID
	for _, s := range b.Statuses {
		if s.WipEnforce {
			t.Fatal("a seeded column enforces a limit")
		}
	}
	create := func(sid string) string {
		t.Helper()
		var x struct{ ID string }
		must(do("POST", P+"/tasks", `{"title":"t","status_id":"`+sid+`","priority":"normal"}`), 201, "create", &x)
		return x.ID
	}
	move := func(id, sid string) *httptest.ResponseRecorder {
		return do("POST", P+"/tasks/"+id+"/move", `{"status_id":"`+sid+`"}`)
	}
	bulk := func(sid string, ids ...string) *httptest.ResponseRecorder {
		return do("POST", P+"/tasks/bulk", fmt.Sprintf(`{"action":"move","status_id":"%s","task_ids":["%s"]}`, sid, strings.Join(ids, `","`)))
	}
	patch := func(sid, body string) *httptest.ResponseRecorder {
		return do("PATCH", P+"/statuses/"+sid, body)
	}
	count := func(sid string) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM tasks WHERE status_id = $1 AND archived_at IS NULL", sid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// --- the setting: needs a limit, goes with it, survives other edits
	var st status
	must(patch(review, `{"wip_enforce":true}`), 400, "enforce without a limit")
	must(patch(review, `{"wip_limit":2,"wip_enforce":true}`), 200, "enforce", &st)
	must(patch(review, `{"color":"#123456"}`), 200, "other edit", &st)
	if !st.WipEnforce {
		t.Fatal("another edit dropped wip_enforce")
	}
	must(patch(review, `{"wip_limit":null}`), 200, "clear the limit", &st)
	if st.WipEnforce {
		t.Fatal("wip_enforce outlived its limit")
	}

	// --- a limit alone stays display-only
	must(patch(review, `{"wip_limit":2}`), 200, "limit only")
	a, c, d := create(todo), create(todo), create(todo)
	must(bulk(review, a, c, d), 204, "over a limit that isn't enforced")
	must(move(d, todo), 200, "back")

	// --- enforced at 2: two fit, the third is refused, everywhere a person adds one
	must(patch(review, `{"wip_enforce":true}`), 200, "enforce")
	full(move(d, review), "third move")
	full(do("POST", P+"/tasks", `{"title":"x","status_id":"`+review+`"}`), "create in a full column")
	must(move(a, review), 200, "reorder inside a full column")
	must(bulk(review, a, c), 204, "bulk reorder inside a full column")

	// --- archived tasks take no slot; restoring one does
	must(do("PATCH", P+"/tasks/"+a, `{"archived":true}`), 200, "archive")
	must(move(d, review), 200, "the freed slot")
	full(do("PATCH", P+"/tasks/"+a, `{"archived":false}`), "restore into a full column")

	// --- bulk is all or nothing
	must(move(d, todo), 200, "one slot free")
	e := create(todo)
	full(bulk(review, d, e), "bulk with one slot for two")
	if n := count(review); n != 1 {
		t.Fatalf("a refused bulk move left %d tasks in review, want 1", n)
	}
	must(bulk(review, c, d), 204, "bulk: one is already there")

	// --- concurrent moves into a limit-1 column: exactly one gets in
	must(patch(doing, `{"wip_limit":1,"wip_enforce":true}`), 200, "limit 1")
	ids := make([]string, 12)
	for i := range ids {
		ids[i] = create(todo)
	}
	codes := make([]int, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Go(func() {
			if i%2 == 0 {
				codes[i] = move(id, doing).Code
			} else {
				codes[i] = bulk(doing, id).Code
			}
		})
	}
	wg.Wait()
	in := 0
	for i, code := range codes {
		if code == 200 || code == 204 {
			in++
		} else if code != 409 {
			t.Fatalf("concurrent move %d: %d", i, code)
		}
	}
	if n := count(doing); in != 1 || n != 1 {
		t.Fatalf("%d moves accepted, %d tasks in a limit-1 column", in, n)
	}
	must(patch(doing, `{"wip_limit":null}`), 200, "lift the limit on doing")

	// --- agents: review is full (c, d), so no new coding work is handed out
	var tok struct{ Token string }
	must(do("POST", P+"/agent-tokens", `{"name":"a"}`), 201, "token", &tok)
	ag := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok.Token)
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
		return rec
	}
	rec := ag("/agent/claim", "")
	must(rec, 204, "empty queue")
	if r := rec.Header().Get("X-Claim-Reason"); r != "" {
		t.Fatalf("an empty queue gave reason %q", r)
	}
	w1, w2 := create(ready), create(ready)
	for _, id := range []string{w1, w2} {
		must(do("PATCH", P+"/tasks/"+id, `{"actionable":true}`), 200, "actionable")
	}
	rec = ag("/agent/claim", "")
	must(rec, 204, "claim while review is full")
	if r := rec.Header().Get("X-Claim-Reason"); r != "wip_full: Review" {
		t.Fatalf("reason %q", r)
	}
	// refining isn't work in progress: role=any still gets it
	spec := create(refine)
	var cl struct {
		Role string
		Task struct{ ID string }
	}
	must(ag("/agent/claim?role=any", ""), 200, "refine while review is full", &cl)
	if cl.Role != "refine" || cl.Task.ID != spec {
		t.Fatalf("claimed %+v, want the refine task", cl)
	}
	// one leaves: work flows again
	must(move(c, todo), 200, "one leaves review")
	must(ag("/agent/claim", ""), 200, "claim with room", &cl)
	// review fills up meanwhile: the hand-back still lands there
	must(move(c, review), 200, "review full again")
	must(ag("/agent/claims/"+cl.Task.ID+"/complete", `{"summary":"done"}`), 204, "complete into a full review")
	if n := count(review); n != 3 {
		t.Fatalf("review holds %d tasks, want 3", n)
	}
	must(ag("/agent/claim", ""), 204, "claim while review is over its limit")
}
