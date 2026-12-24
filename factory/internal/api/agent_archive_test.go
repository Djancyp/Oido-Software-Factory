package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// POST /agent/tasks/{key}/archive (OSF-115): any token of the project, the
// board toggle's path and audit row, a no-op when already archived, never
// over a claim, and at most maxArchivesPerHour per token.
// DATABASE_URL=... go test ./internal/api -run TestAgentArchiveTask
func TestAgentArchiveTask(t *testing.T) {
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
	pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&alice)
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
	ag := func(token, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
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

	var proj, other struct{ ID string }
	must(do("POST", "/projects", `{"name":"Agent archives"}`), 201, "project", &proj)
	must(do("POST", "/projects", `{"name":"Agent archives elsewhere"}`), 201, "other project", &other)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = ANY($1)", []string{proj.ID, other.ID})
	P := "/projects/" + proj.ID
	var key string
	pool.QueryRow(ctx, "SELECT key FROM projects WHERE id = $1", proj.ID).Scan(&key)
	var board struct {
		Statuses []struct{ ID, Name string }
	}
	must(do("GET", P+"/board", ""), 200, "board", &board)
	todo := board.Statuses[0].ID

	type tokResp struct{ ID, Token string }
	var a, b, foreign, revoked tokResp
	must(do("POST", P+"/agent-tokens", `{"name":"a"}`), 201, "token a", &a) // no tasks_write: not needed to archive
	must(do("POST", P+"/agent-tokens", `{"name":"b"}`), 201, "token b", &b)
	must(do("POST", P+"/agent-tokens", `{"name":"gone"}`), 201, "token gone", &revoked)
	must(do("POST", "/projects/"+other.ID+"/agent-tokens", `{"name":"f"}`), 201, "foreign token", &foreign)
	must(do("DELETE", P+"/agent-tokens/"+revoked.ID, ""), 204, "revoke")

	type taskResp struct {
		ID     string
		Number int
	}
	newTask := func(title string) (taskResp, string) {
		t.Helper()
		var task taskResp
		must(do("POST", P+"/tasks", `{"title":"`+title+`","status_id":"`+todo+`"}`), 201, title, &task)
		return task, fmt.Sprintf("/agent/tasks/%s-%d/archive", key, task.Number)
	}
	archivedAt := func(id string) (at *time.Time) {
		t.Helper()
		pool.QueryRow(ctx, "SELECT archived_at FROM tasks WHERE id = $1", id).Scan(&at)
		return
	}
	updates := func(id string) (n int) {
		t.Helper()
		pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'task.update'", id).Scan(&n)
		return
	}
	task, A := newTask("archive me")

	// --- auth and key
	must(ag("", "POST", A, ""), 401, "no token")
	must(ag(revoked.Token, "POST", A, ""), 401, "revoked token")
	must(ag(a.Token, "POST", "/agent/tasks/nope/archive", ""), 404, "not a key")
	must(ag(a.Token, "POST", fmt.Sprintf("/agent/tasks/%s-99999/archive", key), ""), 404, "no such ticket")
	must(ag(foreign.Token, "POST", A, ""), 404, "another project's token")
	if archivedAt(task.ID) != nil {
		t.Fatal("archived by a rejected call")
	}

	// --- claim guard: any claim row, the caller's own or another's, live or not
	claim := func(tok, lease string) {
		t.Helper()
		pool.Exec(ctx, "DELETE FROM task_claims WHERE task_id = $1", task.ID)
		if _, err := pool.Exec(ctx, `INSERT INTO task_claims (task_id, project_id, token_id, status_id, from_status, role, lease_until)
			VALUES ($1, $2, $3, $4, $4, 'code', now() + $5::interval)`, task.ID, proj.ID, tok, todo, lease); err != nil {
			t.Fatal(err)
		}
	}
	claim(a.ID, "10 minutes")
	must(ag(a.Token, "POST", A, ""), 409, "own claim (holder)")
	must(ag(b.Token, "POST", A, ""), 409, "another token's claim (non-holder)")
	claim(b.ID, "-1 minute")
	must(ag(a.Token, "POST", A, ""), 409, "expired claim row")
	if archivedAt(task.ID) != nil || updates(task.ID) != 0 {
		t.Fatal("a claimed task was archived")
	}
	pool.Exec(ctx, "DELETE FROM task_claims WHERE task_id = $1", task.ID)

	// --- archive: the board toggle's path and audit row, as the agent
	var out struct {
		Key        string
		ArchivedAt *time.Time `json:"archived_at"`
	}
	must(ag(a.Token, "POST", strings.ToLower(A), ""), 200, "archive", &out)
	if out.Key != fmt.Sprintf("%s-%d", key, task.Number) || out.ArchivedAt == nil || archivedAt(task.ID) == nil {
		t.Fatalf("archive: %+v", out)
	}
	var kind, actor, detail string
	pool.QueryRow(ctx, "SELECT actor_kind::text, actor_id::text, detail::text FROM audit_events WHERE task_id = $1 AND action = 'task.update'", task.ID).Scan(&kind, &actor, &detail)
	var d struct {
		Archived bool
		Fields   []string
	}
	json.Unmarshal([]byte(detail), &d)
	if kind != "agent" || actor != a.ID || !d.Archived || len(d.Fields) != 1 || d.Fields[0] != "archived" {
		t.Fatalf("audit: %s %s %s", kind, actor, detail)
	}
	at := archivedAt(task.ID)

	// --- already archived: 200, unchanged, nothing recorded
	must(ag(a.Token, "POST", A, ""), 200, "already archived", &out)
	if updates(task.ID) != 1 || !archivedAt(task.ID).Equal(*at) {
		t.Fatal("re-archiving wrote or changed something")
	}

	// --- cap: token a has 1 archive; fill its hour to maxArchivesPerHour-1,
	// then the 60th passes and the 61st is 429. b is unaffected.
	if _, err := pool.Exec(ctx, `INSERT INTO audit_events (project_id, actor_kind, actor_id, actor_name, action, detail, created_at)
		SELECT $1::uuid, 'agent'::audit_actor, $2::uuid, 'a', 'task.update', '{"archived": true, "fields": ["archived"]}'::jsonb, now() - interval '30 minutes'
		FROM generate_series(1, $3::int)`, proj.ID, a.ID, maxArchivesPerHour-2); err != nil {
		t.Fatal(err)
	}
	// an hour-old archive and a non-archive update don't count
	if _, err := pool.Exec(ctx, `INSERT INTO audit_events (project_id, actor_kind, actor_id, actor_name, action, detail, created_at) VALUES
		($1, 'agent', $2, 'a', 'task.update', '{"archived": true}', now() - interval '61 minutes'),
		($1, 'agent', $2, 'a', 'task.update', '{"archived": false}', now())`, proj.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	t60, A60 := newTask("sixtieth")
	must(ag(a.Token, "POST", A60, ""), 200, "60th archive")
	t61, A61 := newTask("sixty-first")
	rec := ag(a.Token, "POST", A61, "")
	must(rec, 429, "61st archive")
	if s, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || s < 1 || s > 3600 {
		t.Fatalf("Retry-After %q", rec.Header().Get("Retry-After"))
	}
	if !strings.Contains(rec.Body.String(), "try again after ") {
		t.Fatalf("429 body: %q", rec.Body.String())
	}
	if archivedAt(t61.ID) != nil {
		t.Fatal("capped archive was written")
	}
	must(ag(a.Token, "POST", A60, ""), 200, "already archived passes the cap")
	// PATCH archived:true draws on the same cap; other edits don't
	var rw tokResp
	must(do("POST", P+"/agent-tokens", `{"name":"rw","tasks_write":true}`), 201, "rw token", &rw)
	if _, err := pool.Exec(ctx, `INSERT INTO audit_events (project_id, actor_kind, actor_id, actor_name, action, detail)
		SELECT $1::uuid, 'agent'::audit_actor, $2::uuid, 'rw', 'task.update', '{"archived": true}'::jsonb FROM generate_series(1, $3::int)`, proj.ID, rw.ID, maxArchivesPerHour); err != nil {
		t.Fatal(err)
	}
	K61 := fmt.Sprintf("/agent/tasks/%s-%d", key, t61.Number)
	must(ag(rw.Token, "PATCH", K61, `{"archived":true}`), 429, "PATCH archived:true counts too")
	must(ag(rw.Token, "PATCH", K61, `{"title":"still editable"}`), 200, "capped token edits")
	must(ag(b.Token, "POST", A61, ""), 200, "another token of the project")
	if archivedAt(t60.ID) == nil || archivedAt(t61.ID) == nil {
		t.Fatal("archives missing")
	}
}
