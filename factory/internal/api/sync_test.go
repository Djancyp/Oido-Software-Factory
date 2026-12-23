package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/syncer"
)

// Sync endpoints' authorization and guards (the sync itself: internal/syncer).
func TestSyncEndpoints(t *testing.T) {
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
	n := time.Now().UnixNano()
	inst, repo := n, n+1
	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'a', 'User')", inst)
	exec("INSERT INTO user_installations (user_id, installation_id) VALUES ($1, $2), ($3, $2)", alice, inst, bob)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'a/r', false)", inst, repo)

	gh := &github.Client{API: "http://127.0.0.1:1", HTTP: nil, Tokens: &github.Tokens{}}
	sync := syncer.New(pool, gh)
	h := (&Server{Q: store.New(pool), DB: pool, Sync: sync}).Routes()
	noSync := (&Server{Q: store.New(pool), DB: pool}).Routes()
	call := func(off bool, user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("X-Login-Age", "0")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		if off {
			noSync.ServeHTTP(rec, req)
		} else {
			h.ServeHTTP(rec, req)
		}
		return rec
	}
	must := func(rec *httptest.ResponseRecorder, code int, what string) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %q, want %d", what, rec.Code, rec.Body.String(), code)
		}
	}
	var pa, pb struct{ ID string }
	json.Unmarshal(call(false, alice, "POST", "/projects", `{"name":"A"}`).Body.Bytes(), &pa)
	json.Unmarshal(call(false, bob, "POST", "/projects", `{"name":"B"}`).Body.Bytes(), &pb)
	A, B := "/projects/"+pa.ID, "/projects/"+pb.ID
	R := fmt.Sprintf("/repos/%d", repo)
	must(call(false, alice, "PUT", A+R, ""), 204, "allocate A")
	must(call(false, bob, "PUT", B+R, ""), 204, "allocate B")

	must(call(true, alice, "PATCH", A+R, `{"issues_sync":true}`), 503, "sync not configured")
	must(call(false, alice, "PATCH", A+R, `{}`), 400, "missing flag")
	must(call(false, bob, "PATCH", A+R, `{"issues_sync":true}`), 404, "other user's project")
	must(call(false, alice, "PATCH", A+"/repos/1", `{"issues_sync":true}`), 404, "repo not in project")
	must(call(false, alice, "PATCH", A+R, `{"issues_sync":true}`), 202, "enable")
	must(call(false, bob, "PATCH", B+R, `{"issues_sync":true}`), 409, "second project for same repo")
	must(call(false, bob, "POST", B+R+"/resync", ""), 404, "resync where sync is off")
	must(call(false, alice, "POST", A+R+"/resync", ""), 202, "resync")

	// a linked task can't be deleted; unlinking (sync off) keeps the task
	var b struct {
		Statuses []struct{ ID string }
	}
	json.Unmarshal(call(false, alice, "GET", A+"/board", "").Body.Bytes(), &b)
	var task struct{ ID string }
	json.Unmarshal(call(false, alice, "POST", A+"/tasks", `{"title":"x","status_id":"`+b.Statuses[0].ID+`"}`).Body.Bytes(), &task)
	exec(`INSERT INTO task_github (task_id, project_id, github_repo_id, issue_number, issue_node_id, snapshot, remote_updated_at)
		VALUES ($1, $2, $3, 5, 'N5', '{"title":"x","body":"","closed":false,"labels":[]}', now())`, task.ID, pa.ID, repo)
	var got struct {
		GitHub *struct{ Repo, URL string } `json:"github"`
	}
	json.Unmarshal(call(false, alice, "GET", A+"/tasks/1", "").Body.Bytes(), &got)
	if got.GitHub == nil || got.GitHub.Repo != "a/r" || got.GitHub.URL != "https://github.com/a/r/issues/5" {
		t.Fatalf("task github link: %+v", got.GitHub)
	}
	tombstones := func() (n int) {
		pool.QueryRow(ctx, "SELECT count(*) FROM github_ignored_issues WHERE github_repo_id = $1 AND issue_number = 5", repo).Scan(&n)
		return
	}
	must(call(false, bob, "DELETE", A+"/tasks/"+task.ID, ""), 404, "delete other user's linked task")
	if tombstones() != 0 {
		t.Fatal("failed delete left a tombstone")
	}
	must(call(false, alice, "PATCH", A+"/tasks/"+task.ID, `{"title":"`+strings.Repeat("x", 257)+`"}`), 400, "linked title over 256")
	must(call(false, alice, "PATCH", A+"/tasks/"+task.ID, `{"title":"ok"}`), 200, "linked title edit")
	var queued int
	pool.QueryRow(ctx, "SELECT count(*) FROM github_outbox WHERE task_id = $1", task.ID).Scan(&queued)
	if queued != 1 {
		t.Fatal("board edit of a linked task wasn't queued for push")
	}
	must(call(false, bob, "POST", A+"/tasks/"+task.ID+"/issue", fmt.Sprintf(`{"repo_id":%d}`, repo)), 404, "create issue in other user's project")
	must(call(false, alice, "POST", A+"/tasks/"+task.ID+"/issue", `{"repo_id":1}`), 409, "create issue in repo without sync")
	// linked delete: local only, tombstone keeps the issue from coming back (ADR-I07)
	must(call(false, alice, "DELETE", A+"/tasks/"+task.ID, ""), 204, "delete linked task")
	var issue int
	pool.QueryRow(ctx, "SELECT (detail->>'issue')::int FROM audit_events WHERE task_id = $1 AND action = 'task.delete'", task.ID).Scan(&issue)
	if tombstones() != 1 || issue != 5 {
		t.Fatalf("linked delete: tombstones=%d audit issue=%d", tombstones(), issue)
	}
	must(call(false, alice, "PATCH", A+R, `{"issues_sync":false}`), 204, "disable")
	must(call(false, bob, "PATCH", B+R, `{"issues_sync":true}`), 202, "repo free for another project")
}
