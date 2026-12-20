package syncer

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// CI and review feedback (pipeline.md step 6), against the dev Postgres:
// DATABASE_URL=... go test ./internal/syncer -run TestQuality
func TestQuality(t *testing.T) {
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	n := time.Now().UnixNano()
	inst, repoID := n, n+1
	var user string
	one(&user, "INSERT INTO users (name) VALUES ('t') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", user)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	defer pool.Exec(ctx, "DELETE FROM pr_checks WHERE github_repo_id = $1", repoID) // keyed by repo id, no FK
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repoID)
	p, err := store.New(pool).CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "Q", Key: "QA"})
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", p.ID, inst, repoID)
	// columns: To do (plain), Ready (code), In progress, Review, Done
	exec("INSERT INTO board_statuses (project_id, name, color, category, position, agent_role) VALUES ($1, 'Ready', '#87909e', 'todo', 'a1V', 'code')", p.ID)
	var task string
	one(&task, `INSERT INTO tasks (project_id, number, status_id, position, title, priority, actionable)
		SELECT $1, 1, id, 'a1', 'Fix login', 'high', true FROM board_statuses WHERE project_id = $1 AND name = 'Review' RETURNING id::text`, p.ID)
	exec("UPDATE projects SET next_task_number = 2 WHERE id = $1", p.ID)
	s := New(pool, nil)
	ev := func(key string, payload map[string]any) {
		t.Helper()
		payload["repository"] = map[string]any{"id": repoID}
		if err := s.HandleEvent(ctx, key, mustJSON(payload)); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	column := func() (name string) {
		one(&name, "SELECT s.name FROM tasks t JOIN board_statuses s ON s.id = t.status_id WHERE t.id = $1", task)
		return
	}
	feedbacks := func() (k int) {
		one(&k, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'pr.feedback'", task)
		return
	}
	t0 := time.Now()
	ev("pull_request.opened", map[string]any{"pull_request": map[string]any{"number": 7, "title": "QA-1 fix login", "html_url": "https://github.com/acme/app/pull/7", "state": "open", "updated_at": t0, "head": map[string]any{"ref": "qa-1-fix-login"}}})
	suite := func(conclusion any, at time.Time) map[string]any {
		status := "completed"
		if conclusion == nil {
			status = "in_progress"
		}
		return map[string]any{"check_suite": map[string]any{"head_sha": "abcdef1234", "status": status, "conclusion": conclusion, "updated_at": at,
			"app": map[string]any{"slug": "github-actions", "name": "GitHub Actions"}, "pull_requests": []any{map[string]any{"number": 7}}}}
	}
	checks := func() (c string) {
		one(&c, "SELECT checks FROM (SELECT COALESCE((SELECT CASE WHEN bool_or(conclusion = 'failure') THEN 'failure' WHEN bool_or(conclusion IS NULL) THEN 'pending' ELSE 'success' END FROM pr_checks WHERE github_repo_id = $1 AND pr_number = 7), '') AS checks) x", repoID)
		return
	}

	ev("check_suite.requested", suite(nil, t0))
	if checks() != "pending" || column() != "Review" {
		t.Fatalf("running CI: checks %q column %q", checks(), column())
	}
	ev("check_suite.completed", suite("success", t0.Add(time.Minute)))
	if checks() != "success" || column() != "Review" || feedbacks() != 0 {
		t.Fatalf("green CI: %q %q %d", checks(), column(), feedbacks())
	}
	ev("check_suite.completed", suite("failure", t0.Add(2*time.Minute)))
	ev("check_suite.completed", suite("success", t0.Add(time.Minute))) // late, older: ignored
	if checks() != "failure" || column() != "Ready" || feedbacks() != 1 {
		t.Fatalf("red CI: %q %q %d", checks(), column(), feedbacks())
	}
	var summary string
	one(&summary, "SELECT detail->>'summary' FROM audit_events WHERE task_id = $1 AND action = 'pr.feedback' ORDER BY id LIMIT 1", task)
	if summary != "GitHub Actions: failure on abcdef1" {
		t.Fatalf("summary %q", summary)
	}

	// claimed: recorded, not moved
	var tok string
	one(&tok, "INSERT INTO agent_tokens (project_id, user_id, name, hash) VALUES ($1, $2, 'a', $3) RETURNING id::text", p.ID, user, []byte(user))
	exec(`INSERT INTO task_claims (task_id, project_id, token_id, status_id, from_status, role, lease_until)
		SELECT t.id, t.project_id, $2, s.id, t.status_id, 'code', now() + interval '1 hour' FROM tasks t, board_statuses s
		WHERE t.id = $1 AND s.project_id = t.project_id AND s.name = 'In progress'`, task, tok)
	exec("UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'In progress') WHERE id = $2", p.ID, task)
	ev("pull_request_review.submitted", map[string]any{"pull_request": map[string]any{"number": 7}, "review": map[string]any{
		"state": "changes_requested", "body": "Add a test", "html_url": "https://github.com/acme/app/pull/7#r1", "user": map[string]any{"login": "ana"}}})
	if column() != "In progress" || feedbacks() != 2 {
		t.Fatalf("review while claimed: %q %d", column(), feedbacks())
	}
	exec("DELETE FROM task_claims WHERE task_id = $1", task)
	exec("UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Review') WHERE id = $2", p.ID, task)

	// approval: recorded, no feedback
	ev("pull_request_review.submitted", map[string]any{"pull_request": map[string]any{"number": 7}, "review": map[string]any{"state": "approved", "user": map[string]any{"login": "ana"}}})
	var review string
	one(&review, "SELECT review_state FROM task_pull_requests WHERE task_id = $1", task)
	if review != "approved" || column() != "Review" || feedbacks() != 2 {
		t.Fatalf("approval: %q %q %d", review, column(), feedbacks())
	}

	// round 3 still goes back; round 4 parks it for a person
	ev("check_suite.completed", suite("failure", t0.Add(3*time.Minute)))
	if column() != "Ready" || feedbacks() != 3 {
		t.Fatalf("round 3: %q %d", column(), feedbacks())
	}
	exec("UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Review') WHERE id = $2", p.ID, task)
	ev("check_suite.completed", suite("timed_out", t0.Add(4*time.Minute)))
	var actionable bool
	one(&actionable, "SELECT actionable FROM tasks WHERE id = $1", task)
	if column() != "To do" || actionable || feedbacks() != 4 {
		t.Fatalf("round 4: %q actionable %v %d", column(), actionable, feedbacks())
	}

	// done tasks are left alone
	exec("UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Done') WHERE id = $2", p.ID, task)
	ev("check_suite.completed", suite("failure", t0.Add(5*time.Minute)))
	if column() != "Done" || feedbacks() != 4 {
		t.Fatalf("done: %q %d", column(), feedbacks())
	}
}
