package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// GET /projects/stats (OSF-88): one task in each state counts once in its
// field; archived tasks and expired claims don't count.
// DATABASE_URL=... go test ./internal/api -run TestProjectStats
func TestProjectStats(t *testing.T) {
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	h := (&Server{Q: store.New(pool), DB: pool}).Routes()
	do := func(user, method, path, body string, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		if out != nil {
			json.Unmarshal(rec.Body.Bytes(), out)
		}
	}

	var p struct{ ID string }
	do(alice, "POST", "/projects", `{"name":"Stats"}`, &p)
	col := map[string]string{} // category → a column of it
	rows, _ := pool.Query(ctx, "SELECT category::text, id::text FROM board_statuses WHERE project_id = $1 ORDER BY position DESC", p.ID)
	for rows.Next() {
		var c, id string
		rows.Scan(&c, &id)
		col[c] = id
	}
	rows.Close()
	task := func(title, category string) string {
		var x struct{ ID string }
		do(alice, "POST", "/projects/"+p.ID+"/tasks", `{"title":"`+title+`","status_id":"`+col[category]+`"}`, &x)
		return x.ID
	}
	blocker := task("blocker", "todo")
	blocked := task("blocked", "todo")
	stuck := task("stuck", "todo")
	risky := task("risky", "todo")
	late := task("late", "todo")
	working := task("working", "active")
	idle := task("idle", "active") // claimed, lease ran out
	task("done", "done")
	archived := task("archived", "todo")
	do(alice, "PUT", "/projects/"+p.ID+"/tasks/"+blocked+"/blockers/"+blocker, "", nil)
	exec("UPDATE tasks SET actionable = false WHERE id = $1", stuck)
	exec("UPDATE tasks SET approval_required = true WHERE id = $1", risky)
	exec("UPDATE tasks SET due_at = current_date - 1 WHERE id = $1", late)
	exec("UPDATE tasks SET archived_at = now(), actionable = false, due_at = current_date - 1 WHERE id = $1", archived)
	var tok string
	if err := pool.QueryRow(ctx, "INSERT INTO agent_tokens (project_id, user_id, name, hash) VALUES ($1, $2, 'a', $3) RETURNING id::text",
		p.ID, alice, "h"+p.ID).Scan(&tok); err != nil {
		t.Fatal(err)
	}
	for id, lease := range map[string]string{working: "now() + interval '5 minutes'", idle: "now() - interval '1 minute'"} {
		exec(`INSERT INTO task_claims (task_id, project_id, token_id, status_id, from_status, lease_until)
			SELECT id, project_id, $2, status_id, status_id, `+lease+` FROM tasks WHERE id = $1`, id, tok)
	}
	// a project with no audit events: last activity falls back to updated_at
	var quiet string
	if err := pool.QueryRow(ctx, "INSERT INTO projects (owner_id, name, key) VALUES ($1, 'Quiet', 'QUI') RETURNING id::text", alice).Scan(&quiet); err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO project_members (project_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING", quiet, alice)

	type stats struct {
		ID               string
		OpenTasks        int       `json:"open_tasks"`
		ActiveTasks      int       `json:"active_tasks"`
		TodoTasks        int       `json:"todo_tasks"`
		DoneTasks        int       `json:"done_tasks"`
		BlockedTasks     int       `json:"blocked_tasks"`
		NotActionable    int       `json:"not_actionable"`
		AwaitingApproval int       `json:"awaiting_approval"`
		OverdueTasks     int       `json:"overdue_tasks"`
		AgentsWorking    int       `json:"agents_working"`
		UpdatedAt        time.Time `json:"updated_at"`
		LastActivityAt   time.Time `json:"last_activity_at"`
	}
	get := func(user string) map[string]stats {
		var ps []stats
		do(user, "GET", "/projects/stats", "", &ps)
		m := map[string]stats{}
		for _, s := range ps {
			m[s.ID] = s
		}
		return m
	}
	s := get(alice)[p.ID]
	want := stats{ID: p.ID, OpenTasks: 7, ActiveTasks: 2, TodoTasks: 5, DoneTasks: 1, BlockedTasks: 1,
		NotActionable: 1, AwaitingApproval: 1, OverdueTasks: 1, AgentsWorking: 1}
	got := s
	got.UpdatedAt, got.LastActivityAt = time.Time{}, time.Time{}
	if got != want {
		t.Fatalf("stats:\n got  %+v\n want %+v", got, want)
	}
	var newest time.Time
	pool.QueryRow(ctx, "SELECT created_at FROM audit_events WHERE project_id = $1 ORDER BY id DESC LIMIT 1", p.ID).Scan(&newest)
	if !s.LastActivityAt.Equal(newest) {
		t.Fatalf("last activity %v, newest audit event %v", s.LastActivityAt, newest)
	}
	if q := get(alice)[quiet]; q.LastActivityAt.IsZero() || !q.LastActivityAt.Equal(q.UpdatedAt) {
		t.Fatalf("no events: last activity %v, updated %v", q.LastActivityAt, q.UpdatedAt)
	}

	// blocker done → nothing blocked
	do(alice, "POST", "/projects/"+p.ID+"/tasks/"+blocker+"/move", `{"status_id":"`+col["done"]+`"}`, nil)
	if s := get(alice)[p.ID]; s.BlockedTasks != 0 || s.DoneTasks != 2 {
		t.Fatalf("after blocker done: %+v", s)
	}
	if _, ok := get(bob)[p.ID]; ok {
		t.Fatal("a non-member sees the project")
	}
}
