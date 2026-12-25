package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/triage"
)

// Triage end to end against the dev Postgres and a fake TypeSafe:
// key handling, auto-queue on create, worker apply, accept / dismiss / undo.
func TestTriageFlow(t *testing.T) {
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

	// Fake TypeSafe: only "good-key" works; answers every question it gets.
	var lastReq triage.Request
	dupP := 0.9 // answer to dup_* questions
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good-key" {
			http.Error(w, `{"detail":"bad key"}`, 401)
			return
		}
		if r.URL.Path == "/v1/models" {
			w.Write([]byte(`{"data":[]}`))
			return
		}
		lastReq = triage.Request{}
		json.NewDecoder(r.Body).Decode(&lastReq)
		ans := map[string]any{}
		for id := range lastReq.Questions {
			switch {
			case id == "status":
				ans[id] = map[string]any{"type": "choice", "choice": "Needs info", "probabilities": map[string]float64{"Needs info": 0.9, "To do": 0.1}}
			case id == "priority":
				ans[id] = map[string]any{"type": "score", "probabilities": map[string]float64{"0": 0.05, "1": 0.1, "2": 0.8, "3": 0.05}}
			case strings.HasPrefix(id, "dup_"):
				ans[id] = map[string]any{"type": "noul", "noul": dupP}
			case strings.HasPrefix(id, "tag_"):
				ans[id] = map[string]any{"type": "noul", "noul": 0.6} // unsure → suggestion
			default:
				ans[id] = map[string]any{"type": "noul", "noul": 0.9}
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"model": triage.Model, "answers": ans})
	}))
	defer ts.Close()
	keys, _ := triage.NewSealer(bytes.Repeat([]byte{1}, 32))
	svc := &triage.Service{DB: pool, Q: store.New(pool), Keys: keys, TS: &triage.Client{BaseURL: ts.URL, HTTP: ts.Client()}}

	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	h := (&Server{Q: store.New(pool), DB: pool, Triage: svc}).Routes()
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
	runAll := func() {
		t.Helper()
		for {
			ok, err := svc.RunOne(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !ok {
				return
			}
		}
	}

	var p struct{ ID string }
	must(do(alice, "POST", "/projects", `{"name":"triage"}`), 201, "create project", &p)
	base := "/projects/" + p.ID
	var b struct {
		Statuses []struct{ ID, Name string }
		Tags     []struct{ ID string }
	}
	must(do(alice, "GET", base+"/board", ""), 200, "board", &b)
	todo := b.Statuses[0].ID
	var info, bug struct{ ID string }
	must(do(alice, "POST", base+"/statuses", `{"name":"Needs info","category":"todo"}`), 201, "status", &info)
	must(do(alice, "PATCH", base+"/statuses/"+info.ID, `{"triage_hint":"The report lacks steps to reproduce"}`), 200, "status hint")
	must(do(alice, "PATCH", base+"/statuses/"+todo, `{"triage_hint":"Clear, ready to start"}`), 200, "todo hint")
	must(do(alice, "POST", base+"/tags", `{"name":"bug"}`), 201, "tag", &bug)
	must(do(alice, "PATCH", base+"/tags/"+bug.ID, `{"triage_hint":"Something that used to work is broken"}`), 200, "tag hint")

	// Key: no key → 409; bad key → 400; bob → 404; good key stored sealed.
	must(do(alice, "POST", base+"/triage", ""), 409, "triage without key")
	must(do(alice, "PUT", base+"/triage-key", `{"key":"bad-key"}`), 400, "bad key")
	must(do(bob, "PUT", base+"/triage-key", `{"key":"good-key"}`), 404, "bob sets key")
	must(do(alice, "PUT", base+"/triage-key", `{"key":"good-key"}`), 204, "set key")
	var sealed []byte
	pool.QueryRow(ctx, "SELECT key_enc FROM project_triage WHERE project_id = $1", p.ID).Scan(&sealed)
	if len(sealed) == 0 || bytes.Contains(sealed, []byte("good-key")) {
		t.Fatal("key not stored sealed")
	}
	for _, path := range []string{base, base + "/board", base + "/triage", "/projects"} {
		if rec := do(alice, "GET", path, ""); strings.Contains(rec.Body.String(), "good-key") || strings.Contains(rec.Body.String(), "key_enc") {
			t.Fatalf("%s leaks the key", path)
		}
	}
	must(do(bob, "GET", base+"/triage", ""), 404, "bob reads triage")

	// New task is queued by the trigger, triaged by the worker.
	var task struct {
		ID       string
		Priority string
	}
	must(do(alice, "POST", base+"/tasks", `{"title":"App crashes on login","status_id":"`+todo+`"}`), 201, "task", &task)
	runAll()
	if lastReq.Model != triage.Model || lastReq.Questions["status"].Type != "choice" {
		t.Fatalf("request: %+v", lastReq)
	}
	type action struct{ Kind, Value, State string }
	var tr struct {
		Run struct {
			ID                 string
			Applied, Suggested []action
		}
	}
	must(do(alice, "GET", base+"/tasks/"+task.ID+"/triage", ""), 200, "task triage", &tr)
	if len(tr.Run.Applied) != 3 || len(tr.Run.Suggested) != 1 || tr.Run.Suggested[0].Kind != "tag" { // status, actionable, priority
		t.Fatalf("run: %+v", tr.Run)
	}
	var cur struct {
		StatusID   string `json:"status_id"`
		Priority   string
		Actionable *bool
		TagIDs     []string `json:"tag_ids"`
		BlockerIDs []string `json:"blocker_ids"`
	}
	must(do(alice, "GET", base+"/tasks/1", ""), 200, "task", &cur)
	if cur.StatusID != info.ID || cur.Priority != "high" || len(cur.TagIDs) != 0 || cur.Actionable == nil || !*cur.Actionable {
		t.Fatalf("applied: %+v", cur)
	}
	var board struct {
		Triage struct {
			Enabled bool
			Tasks   map[string]int
		}
	}
	must(do(alice, "GET", base+"/board", ""), 200, "board badges", &board)
	if !board.Triage.Enabled || board.Triage.Tasks[task.ID] != 1 {
		t.Fatalf("badges: %+v", board.Triage)
	}

	// Accept the tag, then undo the automatic changes.
	run := base + "/triage-runs/" + tr.Run.ID
	must(do(bob, "POST", run+"/suggestions/0/accept", ""), 404, "bob accepts")
	must(do(alice, "POST", run+"/suggestions/0/accept", ""), 204, "accept")
	must(do(alice, "POST", run+"/suggestions/0/dismiss", ""), 409, "dismiss accepted")
	must(do(alice, "POST", run+"/undo", ""), 204, "undo")
	must(do(alice, "POST", run+"/undo", ""), 409, "undo twice")
	var trail string
	pool.QueryRow(ctx, `SELECT string_agg(actor_kind || ':' || action, ',' ORDER BY id) FROM audit_events
		WHERE task_id = $1 AND action LIKE 'triage.%'`, task.ID).Scan(&trail)
	if !strings.HasPrefix(trail, "triage:triage.run,") || !strings.HasSuffix(trail, "user:triage.accept,user:triage.undo") {
		t.Fatalf("triage audit: %q", trail)
	}
	must(do(alice, "GET", base+"/tasks/1", ""), 200, "task after undo", &cur)
	if cur.StatusID != todo || cur.Priority != "none" || len(cur.TagIDs) != 1 || cur.Actionable != nil {
		t.Fatalf("after undo: %+v", cur)
	}

	// Re-run: dismissed suggestions stay dismissed; a person's priority stays.
	must(do(alice, "PATCH", base+"/tasks/"+task.ID, `{"priority":"low"}`), 200, "manual priority")
	must(do(alice, "POST", base+"/tasks/"+task.ID+"/triage", ""), 202, "re-triage")
	runAll()
	must(do(alice, "GET", base+"/tasks/1", ""), 200, "task after rerun", &cur)
	if cur.Priority != "low" {
		t.Fatalf("triage overrode a manual priority: %+v", cur)
	}

	// A second, similar task: the first is a duplicate candidate; fake says
	// 0.9 → archived as duplicate.
	var dup struct{ ID string }
	must(do(alice, "POST", base+"/tasks", `{"title":"Crashes when I login","status_id":"`+todo+`"}`), 201, "dup task", &dup)
	runAll()
	if _, ok := lastReq.Questions["dup_"+task.ID]; !ok {
		t.Fatalf("no duplicate question for the first task: %v", lastReq.Questions)
	}
	var archived bool
	pool.QueryRow(ctx, "SELECT archived_at IS NOT NULL FROM tasks WHERE id = $1", dup.ID).Scan(&archived)
	if !archived {
		t.Fatal("sure duplicate not archived")
	}

	// Bulk: nothing left untriaged; key removal turns it off.
	var q struct{ Queued int }
	must(do(alice, "POST", base+"/triage", ""), 202, "bulk", &q)
	if q.Queued != 0 {
		t.Fatalf("bulk queued %d", q.Queued)
	}
	// Column triage re-queues triaged tasks too; the archived duplicate is skipped.
	must(do(alice, "POST", base+"/statuses/"+cur.StatusID+"/triage", ""), 202, "column triage", &q)
	if q.Queued != 1 {
		t.Fatalf("column queued %d", q.Queued)
	}
	// Auto-apply off: a sure duplicate is only suggested.
	must(do(alice, "PATCH", base+"/triage", `{}`), 400, "patch without auto_apply")
	must(do(alice, "PATCH", base+"/triage", `{"auto_apply":false}`), 204, "auto-apply off")
	var cfg struct {
		AutoApply bool `json:"auto_apply"`
	}
	must(do(alice, "GET", base+"/triage", ""), 200, "triage cfg", &cfg)
	if cfg.AutoApply {
		t.Fatal("auto_apply still on")
	}
	var dup2 struct{ ID string }
	must(do(alice, "POST", base+"/tasks", `{"title":"Login crash again","status_id":"`+todo+`"}`), 201, "dup2", &dup2)
	runAll()
	var dupArchived bool
	var nApplied, nSuggested int
	pool.QueryRow(ctx, `SELECT t.archived_at IS NOT NULL, jsonb_array_length(r.applied), jsonb_array_length(r.suggested)
		FROM tasks t JOIN triage_runs r ON r.task_id = t.id WHERE t.id = $1`, dup2.ID).Scan(&dupArchived, &nApplied, &nSuggested)
	if dupArchived || nApplied != 0 || nSuggested == 0 {
		t.Fatalf("auto-apply off: archived=%v applied=%d suggested=%d", dupArchived, nApplied, nSuggested)
	}

	// Dependency: not a duplicate but needs the first task. Jev is sure (0.9),
	// so triage adds the edge (source triage); Undo removes it again.
	must(do(alice, "PATCH", base+"/triage", `{"auto_apply":true}`), 204, "auto-apply on")
	dupP = 0.1
	var dep struct {
		ID     string
		Number int
	}
	must(do(alice, "POST", base+"/tasks", `{"title":"Remember me on login","status_id":"`+todo+`"}`), 201, "dep task", &dep)
	runAll()
	must(do(alice, "GET", base+"/tasks/"+dep.ID+"/triage", ""), 200, "dep triage", &tr)
	depSource := func() (src string) {
		pool.QueryRow(ctx, "SELECT COALESCE(max(source), '') FROM task_dependencies WHERE task_id = $1", dep.ID).Scan(&src)
		return
	}
	applied := false
	for _, a := range tr.Run.Applied {
		applied = applied || a.Kind == "dependency"
	}
	if !applied || depSource() != "triage" {
		t.Fatalf("sure dependency not applied: edge %q, run %+v", depSource(), tr.Run)
	}
	must(do(alice, "POST", fmt.Sprintf("%s/triage-runs/%s/undo", base, tr.Run.ID), ""), 204, "undo dependency")
	if depSource() != "" {
		t.Fatalf("undo left the edge: %q", depSource())
	}

	// A sure dependency that would close a cycle is not applied: it becomes a
	// suggestion and the job still finishes.
	var loop struct {
		ID string
	}
	must(do(alice, "POST", base+"/tasks", `{"title":"Remember me on login again","status_id":"`+todo+`","description":"loop"}`), 201, "loop task", &loop)
	// Every other task waits on mid, and mid waits on loop: any candidate
	// for loop's dependency is already (indirectly) downstream of it.
	var mid struct{ ID string }
	must(do(alice, "POST", base+"/tasks", `{"title":"zzz unrelated","status_id":"`+todo+`"}`), 201, "mid task", &mid)
	if _, err := pool.Exec(ctx, `INSERT INTO task_dependencies (project_id, task_id, blocker_id, source)
		SELECT project_id, id, $2, 'user' FROM tasks WHERE project_id = $1 AND id NOT IN ($2, $3)`, p.ID, mid.ID, loop.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO task_dependencies (project_id, task_id, blocker_id, source) VALUES ($1, $2, $3, 'user')`, p.ID, mid.ID, loop.ID); err != nil {
		t.Fatal(err)
	}
	runAll()
	must(do(alice, "GET", base+"/tasks/"+loop.ID+"/triage", ""), 200, "loop triage", &tr)
	var loopEdges int
	pool.QueryRow(ctx, "SELECT count(*) FROM task_dependencies WHERE task_id = $1", loop.ID).Scan(&loopEdges)
	suggested := false
	for _, a := range tr.Run.Suggested {
		suggested = suggested || a.Kind == "dependency"
	}
	var stuck int
	pool.QueryRow(ctx, "SELECT count(*) FROM triage_jobs WHERE task_id = $1", loop.ID).Scan(&stuck)
	if loopEdges != 0 || !suggested || stuck != 0 {
		t.Fatalf("cycle: edges %d, suggested %v, pending jobs %d, run %+v", loopEdges, suggested, stuck, tr.Run)
	}

	// Not actionable + a person adds detail → cleared and queued again.
	must(do(alice, "PATCH", base+"/tasks/"+dep.ID, `{"actionable":false}`), 200, "mark not actionable")
	must(do(alice, "PATCH", base+"/tasks/"+dep.ID, `{"description":"Keep the session for 30 days when the box is ticked."}`), 200, "add detail", &cur)
	var queued bool
	pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM triage_jobs WHERE task_id = $1)", dep.ID).Scan(&queued)
	if cur.Actionable != nil || !queued {
		t.Fatalf("re-judge after edit: actionable=%v queued=%v", cur.Actionable, queued)
	}
	runAll()
	must(do(alice, "GET", fmt.Sprintf("%s/tasks/%d", base, dep.Number), ""), 200, "re-judged", &cur)
	if cur.Actionable == nil || !*cur.Actionable {
		t.Fatalf("not re-judged: %v", cur.Actionable)
	}

	must(do(alice, "DELETE", base+"/triage-key", ""), 204, "delete key")
	must(do(alice, "POST", base+"/tasks/"+task.ID+"/triage", ""), 409, "triage after key removed")
}
