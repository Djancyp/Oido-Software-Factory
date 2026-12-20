package syncer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Issue-body dependencies and PR links (agent-queue.md step 5), against
// the dev Postgres: DATABASE_URL=... go test ./internal/syncer -run TestRefs
func TestRefs(t *testing.T) {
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
	one := func(dst any, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(dst); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	n := time.Now().UnixNano()
	inst, repoID := n, n+1
	var user string
	one(&user, "INSERT INTO users (name) VALUES ('t') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", user)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	pool.Exec(ctx, "INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	pool.Exec(ctx, "INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repoID)
	p, err := store.New(pool).CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "Refs", Key: "REF"})
	if err != nil {
		t.Fatal(err)
	}
	pool.Exec(ctx, "INSERT INTO project_repos (project_id, installation_id, github_repo_id, issues_sync) VALUES ($1, $2, $3, true)", p.ID, inst, repoID)
	gh := &fakeGitHub{repoID: repoID, issues: map[int]*github.Issue{}, labels: map[string]string{}, clock: time.Now().Add(-time.Hour)}
	srv := httptest.NewServer(http.HandlerFunc(gh.handler))
	defer srv.Close()
	s := New(pool, &github.Client{API: srv.URL, HTTP: srv.Client(), Tokens: &github.Tokens{GatewayURL: srv.URL, Secret: "x", HTTP: srv.Client()}})
	ev := func(key string, payload map[string]any) {
		t.Helper()
		payload["repository"] = map[string]any{"id": repoID}
		if err := s.HandleEvent(ctx, key, mustJSON(payload)); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	taskOf := func(issue int) (id string) {
		one(&id, "SELECT task_id::text FROM task_github WHERE github_repo_id = $1 AND issue_number = $2", repoID, issue)
		return
	}
	deps := func(issue int) (src string) {
		one(&src, `SELECT COALESCE(string_agg(l.issue_number || ':' || d.source, ',' ORDER BY l.issue_number), '')
			FROM task_dependencies d JOIN task_github l ON l.task_id = d.blocker_id WHERE d.task_id = $1`, taskOf(issue))
		return
	}
	body := func(s string) *string { return &s }

	// --- blocked by: added, kept in step with the body, person's edges untouched
	ev("issues.opened", map[string]any{"issue": gh.set(1, func(is *github.Issue) { is.Title = "Export API" })})
	ev("issues.opened", map[string]any{"issue": gh.set(2, func(is *github.Issue) { is.Title = "Auth" })})
	ev("issues.opened", map[string]any{"issue": gh.set(3, func(is *github.Issue) {
		is.Title = "CSV export"
		is.Body = body("Blocked by #1, #99 and other/repo#2")
	})})
	if got := deps(3); got != "1:github" {
		t.Fatalf("deps after open: %q", got)
	}
	pool.Exec(ctx, "INSERT INTO task_dependencies (project_id, task_id, blocker_id, source) VALUES ($1, $2, $3, 'user')", p.ID, taskOf(3), taskOf(2))
	ev("issues.edited", map[string]any{"issue": gh.set(3, func(is *github.Issue) { is.Body = body("No longer blocked.") })})
	if got := deps(3); got != "2:user" {
		t.Fatalf("deps after edit: %q", got)
	}
	ev("issues.edited", map[string]any{"issue": gh.set(1, func(is *github.Issue) { is.Body = body("depends on #3") })})
	ev("issues.edited", map[string]any{"issue": gh.set(3, func(is *github.Issue) { is.Body = body("blocked by #1") })})
	if got := deps(3); got != "2:user" { // #1 already waits on #3: cycle skipped
		t.Fatalf("cycle not skipped: %q", got)
	}

	// --- PRs: REF-n in title or branch links the task; merged → done, issue closed
	var num int32
	one(&num, "SELECT number FROM tasks WHERE id = $1", taskOf(2))
	pr := func(state string, merged bool, at time.Time) map[string]any {
		return map[string]any{"pull_request": map[string]any{
			"number": 10, "title": "Fix login", "html_url": "https://github.com/acme/app/pull/10",
			"state": state, "merged": merged, "updated_at": at, "head": map[string]any{"ref": "ref-" + itoa(int(num)) + "-login"},
		}}
	}
	t0 := time.Now()
	ev("pull_request.opened", pr("open", false, t0))
	var state, status string
	one(&state, "SELECT state FROM task_pull_requests WHERE task_id = $1", taskOf(2))
	if state != "open" {
		t.Fatalf("pr state %q", state)
	}
	ev("pull_request.closed", pr("closed", true, t0.Add(time.Minute)))
	ev("pull_request.edited", pr("open", false, t0)) // late, older event: ignored
	one(&state, "SELECT state FROM task_pull_requests WHERE task_id = $1", taskOf(2))
	one(&status, "SELECT s.category::text FROM tasks t JOIN board_statuses s ON s.id = t.status_id WHERE t.id = $1", taskOf(2))
	var queued bool
	one(&queued, "SELECT EXISTS (SELECT 1 FROM github_outbox WHERE task_id = $1)", taskOf(2))
	if state != "merged" || status != "done" || !queued {
		t.Fatalf("after merge: state %q status %q push queued %v", state, status, queued)
	}
	var prEvents string // linked once, then each state change; the late edit adds nothing
	one(&prEvents, "SELECT string_agg(action, ',' ORDER BY id) FROM audit_events WHERE task_id = $1 AND actor_kind = 'github' AND action LIKE 'pr.%'", taskOf(2))
	if prEvents != "pr.linked,pr.merged" {
		t.Fatalf("pr audit: %q", prEvents)
	}
	ev("pull_request.opened", map[string]any{"pull_request": map[string]any{"number": 11, "title": "REF-9999 and UTF-8", "state": "open", "updated_at": t0, "head": map[string]any{"ref": "x"}}})
	var prs int
	one(&prs, "SELECT count(*) FROM task_pull_requests WHERE project_id = $1", p.ID)
	if prs != 1 {
		t.Fatalf("stray refs linked: %d PR rows", prs)
	}
}

func itoa(n int) string { return string(mustJSON(n)) }
