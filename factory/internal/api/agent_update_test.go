package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// PATCH /agent/tasks/{key} (OSF-114): only tokens minted with tasks_write,
// never over another token's live claim, the board PATCH's validation, and
// recorded as the agent.
// DATABASE_URL=... go test ./internal/api -run TestAgentUpdateTask
func TestAgentUpdateTask(t *testing.T) {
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
	must(do("POST", "/projects", `{"name":"Agent edits"}`), 201, "project", &proj)
	must(do("POST", "/projects", `{"name":"Agent edits elsewhere"}`), 201, "other project", &other)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = ANY($1)", []string{proj.ID, other.ID})
	P := "/projects/" + proj.ID
	var key string
	pool.QueryRow(ctx, "SELECT key FROM projects WHERE id = $1", proj.ID).Scan(&key)
	var board struct {
		Statuses []struct{ ID, Name string }
	}
	must(do("GET", P+"/board", ""), 200, "board", &board)
	todo, next := board.Statuses[0].ID, board.Statuses[3].ID

	// --- mint: tasks_write defaults to false, is returned, listed and audited
	type tokResp struct {
		ID, Token  string
		TasksWrite bool `json:"tasks_write"`
	}
	var rw, ro, rw2, foreign tokResp
	must(do("POST", P+"/agent-tokens", `{"name":"rw","tasks_write":true}`), 201, "rw token", &rw)
	must(do("POST", P+"/agent-tokens", `{"name":"ro"}`), 201, "ro token", &ro)
	must(do("POST", P+"/agent-tokens", `{"name":"rw2","tasks_write":true}`), 201, "rw2 token", &rw2)
	must(do("POST", "/projects/"+other.ID+"/agent-tokens", `{"name":"f","tasks_write":true}`), 201, "foreign token", &foreign)
	if !rw.TasksWrite || ro.TasksWrite {
		t.Fatalf("mint: rw %v, ro %v", rw.TasksWrite, ro.TasksWrite)
	}
	var listed []struct {
		ID         string
		TasksWrite bool `json:"tasks_write"`
	}
	must(do("GET", P+"/agent-tokens", ""), 200, "list tokens", &listed)
	for _, l := range listed {
		if want := l.ID != ro.ID; l.TasksWrite != want {
			t.Fatalf("list: %s tasks_write %v, want %v", l.ID, l.TasksWrite, want)
		}
	}
	var audited bool
	pool.QueryRow(ctx, "SELECT (detail->>'tasks_write')::bool FROM audit_events WHERE project_id = $1 AND action = 'token.create' AND detail->>'token_id' = $2", proj.ID, rw.ID).Scan(&audited)
	if !audited {
		t.Fatal("token.create detail has no tasks_write: true")
	}

	var task struct {
		ID     string
		Number int
	}
	must(do("POST", P+"/tasks", `{"title":"edit me","status_id":"`+todo+`"}`), 201, "task", &task)
	K := fmt.Sprintf("/agent/tasks/%s-%d", key, task.Number)

	// --- auth, permission (before the body is read), key
	must(ag("", "PATCH", K, `{"title":"x"}`), 401, "no token")
	must(ag("osf_nope", "PATCH", K, `{"title":"x"}`), 401, "bad token")
	must(ag(ro.Token, "PATCH", K, `not json`), 403, "no tasks_write, body unread")
	must(ag(rw.Token, "PATCH", "/agent/tasks/nope", `{"title":"x"}`), 404, "not a key")
	must(ag(rw.Token, "PATCH", fmt.Sprintf("/agent/tasks/%s-99999", key), `{"title":"x"}`), 404, "no such ticket")
	must(ag(foreign.Token, "PATCH", K, `{"title":"x"}`), 404, "another project's token")

	// --- validation: the same 400s as the board PATCH
	for _, body := range []string{
		`{"title":""}`, `{"due_at":"tomorrow"}`, `{"start_at":"2026-02-01","due_at":"2026-01-01"}`,
		`{"priority":"meh"}`, `{"estimate_min":0}`, `{"parent_id":"` + task.ID + `"}`,
		`{"parent_id":"00000000-0000-0000-0000-000000000001"}`, `{"description":"` + strings.Repeat("x", 100_001) + `"}`,
	} {
		o, a := do("PATCH", P+"/tasks/"+task.ID, body), ag(rw.Token, "PATCH", K, body)
		if o.Code != 400 || a.Code != 400 || o.Body.String() != a.Body.String() {
			t.Fatalf("%.60s: board %d %q, agent %d %q", body, o.Code, o.Body.String(), a.Code, a.Body.String())
		}
	}
	must(ag(rw.Token, "PATCH", K, `{"actionable":true}`), 400, "actionable is triage's")
	must(ag(rw.Token, "PATCH", K, `{"status_id":"00000000-0000-0000-0000-000000000002"}`), 400, "foreign status_id")
	must(ag(rw.Token, "PATCH", K, `{"status_id":null}`), 400, "null status_id")

	// --- an edit, recorded as the agent
	var upd struct {
		Key, Title, Priority string
		StatusID             string `json:"status_id"`
	}
	must(ag(rw.Token, "PATCH", strings.ToLower(K), `{"title":"edited","priority":"high","due_at":"2026-12-31"}`), 200, "update", &upd)
	if upd.Key != fmt.Sprintf("%s-%d", key, task.Number) || upd.Title != "edited" || upd.Priority != "high" || upd.StatusID != todo {
		t.Fatalf("update: %+v", upd)
	}
	actor := func(action string) (kind, id string) {
		t.Helper()
		pool.QueryRow(ctx, "SELECT actor_kind::text, actor_id::text FROM audit_events WHERE task_id = $1 AND action = $2 ORDER BY id DESC LIMIT 1", task.ID, action).Scan(&kind, &id)
		return
	}
	if k, id := actor("task.update"); k != "agent" || id != rw.ID {
		t.Fatalf("task.update actor: %s %s, want agent %s", k, id, rw.ID)
	}

	// --- status_id: the move path, to the top of the column, recorded as task.move
	var top struct{ ID string }
	must(do("POST", P+"/tasks", `{"title":"already there","status_id":"`+next+`"}`), 201, "neighbour", &top)
	must(ag(rw.Token, "PATCH", K, `{"status_id":"`+next+`"}`), 200, "move", &upd)
	if upd.StatusID != next {
		t.Fatalf("move: %+v", upd)
	}
	var first string
	pool.QueryRow(ctx, "SELECT id::text FROM tasks WHERE status_id = $1 ORDER BY position LIMIT 1", next).Scan(&first)
	if first != task.ID {
		t.Fatalf("moved task is not on top of its column (top: %s)", first)
	}
	if k, id := actor("task.move"); k != "agent" || id != rw.ID {
		t.Fatalf("task.move actor: %s %s, want agent %s", k, id, rw.ID)
	}

	// --- claims: another token's live claim blocks, the caller's own and expired ones don't
	claim := func(tok, lease string) {
		t.Helper()
		pool.Exec(ctx, "DELETE FROM task_claims WHERE task_id = $1", task.ID)
		if _, err := pool.Exec(ctx, `INSERT INTO task_claims (task_id, project_id, token_id, status_id, from_status, role, lease_until)
			VALUES ($1, $2, $3, $4, $4, 'code', now() + $5::interval)`, task.ID, proj.ID, tok, next, lease); err != nil {
			t.Fatal(err)
		}
	}
	claim(rw2.ID, "10 minutes")
	must(ag(rw.Token, "PATCH", K, `{"title":"blocked"}`), 409, "another token's live claim")
	must(ag(rw2.Token, "PATCH", K, `{"title":"mine"}`), 200, "own claim")
	claim(rw2.ID, "-1 minute")
	must(ag(rw.Token, "PATCH", K, `{"title":"after expiry"}`), 200, "expired claim")
	pool.Exec(ctx, "DELETE FROM task_claims WHERE task_id = $1", task.ID)

	// --- browser login: the approval's tasks_write reaches the minted token
	var st struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
	}
	must(ag("", "POST", "/agent/login", ""), 201, "start login", &st)
	must(do("POST", "/agent-logins/"+st.UserCode+"/approve", `{"project_id":"`+proj.ID+`","name":"box","tasks_write":true}`), 204, "approve")
	var got struct{ Token string }
	must(ag("", "POST", "/agent/login/poll", `{"device_code":"`+st.DeviceCode+`"}`), 200, "poll", &got)
	must(ag(got.Token, "PATCH", K, `{"title":"from the browser token"}`), 200, "approved tasks_write token")
	must(ag("", "POST", "/agent/login", ""), 201, "start login 2", &st)
	must(do("POST", "/agent-logins/"+st.UserCode+"/approve", `{"project_id":"`+proj.ID+`","name":"box2"}`), 204, "approve without")
	must(ag("", "POST", "/agent/login/poll", `{"device_code":"`+st.DeviceCode+`"}`), 200, "poll 2", &got)
	must(ag(got.Token, "PATCH", K, `{"title":"x"}`), 403, "approved without tasks_write")
}
