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
		if err := s.HandleEvent(ctx, key, mustJSON(payload), ""); err != nil {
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
	exec("UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Released') WHERE id = $2", p.ID, task)
	ev("check_suite.completed", suite("failure", t0.Add(5*time.Minute)))
	if column() != "Released" || feedbacks() != 4 {
		t.Fatalf("done: %q %d", column(), feedbacks())
	}

	// --- check runs (pipeline.md section 5): static / dynamic / other
	var task2 string
	one(&task2, `INSERT INTO tasks (project_id, number, status_id, position, title, priority, actionable)
		SELECT $1, 2, id, 'a2', 'Add search', 'high', true FROM board_statuses WHERE project_id = $1 AND name = 'Review' RETURNING id::text`, p.ID)
	exec("UPDATE projects SET next_task_number = 3 WHERE id = $1", p.ID)
	ev("pull_request.opened", map[string]any{"pull_request": map[string]any{"number": 8, "title": "QA-2 search", "html_url": "https://github.com/acme/app/pull/8", "state": "open", "updated_at": t0, "head": map[string]any{"ref": "qa-2-search"}}})
	run := func(name, sha string, conclusion any, at time.Time) map[string]any {
		status, done := "completed", any(at)
		if conclusion == nil {
			status, done = "in_progress", nil
		}
		return map[string]any{"check_run": map[string]any{"name": name, "head_sha": sha, "status": status, "conclusion": conclusion,
			"html_url": "https://github.com/acme/app/runs/" + name, "started_at": at, "completed_at": done,
			"app": map[string]any{"slug": "github-actions", "name": "GitHub Actions"}, "pull_requests": []any{map[string]any{"number": 8}}}}
	}
	pr8 := func() store.ListProjectPRsRow {
		t.Helper()
		rows, err := store.New(pool).ListProjectPRs(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.Number == 8 {
				return r
			}
		}
		t.Fatal("PR 8 not listed")
		return store.ListProjectPRsRow{}
	}
	column2 := func() (name string) {
		one(&name, "SELECT s.name FROM tasks t JOIN board_statuses s ON s.id = t.status_id WHERE t.id = $1", task2)
		return
	}
	feedback2 := func() (k int, cat, summary string) {
		one(&k, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'pr.feedback'", task2)
		if k > 0 {
			if err := pool.QueryRow(ctx, "SELECT detail->>'category', detail->>'summary' FROM audit_events WHERE task_id = $1 AND action = 'pr.feedback' ORDER BY id DESC LIMIT 1", task2).Scan(&cat, &summary); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	review2 := func() {
		exec("UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Review') WHERE id = $2", p.ID, task2)
	}

	ev("check_run.created", run("lint", "1234567aaa", nil, t0))
	if r := pr8(); r.StaticChecks != "pending" || r.DynamicChecks != "" || r.Checks != "pending" {
		t.Fatalf("lint running: %+v", r)
	}
	ev("check_run.completed", run("unit tests", "1234567aaa", "success", t0.Add(time.Minute)))
	ev("check_run.completed", run("lint", "1234567aaa", "failure", t0.Add(2*time.Minute)))
	ev("check_run.completed", run("lint", "1234567aaa", "success", t0.Add(time.Minute))) // late, older: ignored
	r := pr8()
	if r.StaticChecks != "failure" || r.StaticUrl != "https://github.com/acme/app/runs/lint" || r.DynamicChecks != "success" || r.Checks != "failure" {
		t.Fatalf("lint failed: %+v", r)
	}
	if k, cat, sum := feedback2(); k != 1 || cat != "static" || sum != "static check failed: lint (GitHub Actions): failure on 1234567" || column2() != "Ready" {
		t.Fatalf("lint feedback: %d %q %q %q", k, cat, sum, column2())
	}
	review2()
	ev("check_run.completed", run("typecheck", "1234567aaa", "failure", t0.Add(3*time.Minute))) // same push, same category: no second round
	ev("check_suite.completed", map[string]any{"check_suite": map[string]any{"head_sha": "1234567aaa", "status": "completed", "conclusion": "failure", "updated_at": t0.Add(4 * time.Minute),
		"app": map[string]any{"slug": "github-actions", "name": "GitHub Actions"}, "pull_requests": []any{map[string]any{"number": 8}}}}) // its runs were fed back
	if k, _, _ := feedback2(); k != 1 || column2() != "Review" {
		t.Fatalf("dedup: %d %q", k, column2())
	}
	ev("check_run.completed", run("build", "1234567aaa", "failure", t0.Add(5*time.Minute))) // other: fed back, no static/dynamic effect
	if k, cat, sum := feedback2(); k != 2 || cat != "other" || sum != "build (GitHub Actions): failure on 1234567" {
		t.Fatalf("other feedback: %d %q %q", k, cat, sum)
	}
	if r := pr8(); r.StaticChecks != "failure" || r.DynamicChecks != "success" {
		t.Fatalf("other run changed categories: %+v", r)
	}

	// project override: "build" counts as dynamic, in the summary and the feedback
	exec(`UPDATE projects SET check_categories = '{"build": "dynamic"}' WHERE id = $1`, p.ID)
	if r := pr8(); r.DynamicChecks != "failure" || r.DynamicUrl != "https://github.com/acme/app/runs/build" {
		t.Fatalf("override: %+v", r)
	}
	review2()
	ev("check_run.completed", run("build", "89abcdefff", "failure", t0.Add(6*time.Minute))) // new push
	if k, cat, _ := feedback2(); k != 3 || cat != "dynamic" || column2() != "Ready" {
		t.Fatalf("override feedback: %d %q %q", k, cat, column2())
	}
	if r := pr8(); r.StaticChecks != "" || r.DynamicChecks != "failure" { // only the newest push counts; no lint run there yet
		t.Fatalf("newest push: %+v", r)
	}
	review2()
	ev("check_run.completed", run("lint", "fedcba9999", "failure", t0.Add(7*time.Minute))) // round 4: parked
	one(&actionable, "SELECT actionable FROM tasks WHERE id = $2 AND project_id = $1", p.ID, task2)
	if k, cat, _ := feedback2(); k != 4 || cat != "static" || column2() != "To do" || actionable {
		t.Fatalf("run round cap: %d %q %q %v", k, cat, column2(), actionable)
	}
}

func TestClassify(t *testing.T) {
	for _, c := range []struct{ name, app, want string }{
		{"lint", "github-actions", "static"},
		{"golangci-lint", "github-actions", "static"},
		{"Typecheck (web)", "github-actions", "static"},
		{"CodeQL", "github-advanced-security", "static"},
		{"Go vet and tests", "github-actions", "static"}, // first word that matches
		{"static / gitleaks", "github-actions", "static"}, // reusable workflow: "<caller job> / <job>"
		{"SonarCloud Code Analysis", "github-actions", "static"},
		{"unit tests", "github-actions", "dynamic"},
		{"e2e / playwright", "github-actions", "dynamic"},
		{"codecov/patch", "codecov", "dynamic"},
		{"ZAP baseline", "github-actions", "dynamic"},
		{"build", "github-actions", "other"},
		{"latest", "github-actions", "other"}, // whole words only
		{"", "circleci", "other"},
	} {
		if got := classify(c.name, c.app); got != c.want {
			t.Errorf("classify(%q, %q) = %q, want %q", c.name, c.app, got, c.want)
		}
	}
}

// A replayed delivery (GitHub redelivery, the retry queue) must not feed a
// task twice: DATABASE_URL=... go test ./internal/syncer -run TestFeedbackDedup
func TestFeedbackDedup(t *testing.T) {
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
	defer pool.Exec(ctx, "DELETE FROM pr_checks WHERE github_repo_id = $1", repoID)
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repoID)
	p, err := store.New(pool).CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "D", Key: "DD"})
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", p.ID, inst, repoID)
	exec("INSERT INTO board_statuses (project_id, name, color, category, position, agent_role) VALUES ($1, 'Ready', '#87909e', 'todo', 'a1V', 'code')", p.ID)
	var task string
	one(&task, `INSERT INTO tasks (project_id, number, status_id, position, title, priority, actionable)
		SELECT $1, 1, id, 'a1', 'Fix login', 'high', true FROM board_statuses WHERE project_id = $1 AND name = 'Review' RETURNING id::text`, p.ID)
	exec("UPDATE projects SET next_task_number = 2 WHERE id = $1", p.ID)
	defer pool.Exec(ctx, "DELETE FROM processed_deliveries WHERE task_id = $1", task)
	s := New(pool, nil)
	ev := func(key, delivery string, payload map[string]any) error {
		payload["repository"] = map[string]any{"id": repoID}
		return s.HandleEvent(ctx, key, mustJSON(payload), delivery)
	}
	count := func(sql string) (k int) {
		t.Helper()
		one(&k, sql, task)
		return
	}
	feedbacks := func() int {
		return count("SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'pr.feedback'")
	}
	notes := func() int {
		return count("SELECT count(*) FROM notifications WHERE task_id = $1 AND kind = 'pr.feedback'")
	}
	marks := func() int { return count("SELECT count(*) FROM processed_deliveries WHERE task_id = $1") }
	column := func() (c string) {
		one(&c, "SELECT s.name FROM tasks t JOIN board_statuses s ON s.id = t.status_id WHERE t.id = $1", task)
		return
	}
	toReview := func() {
		exec("UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Review') WHERE id = $2", p.ID, task)
	}
	t0 := time.Now()
	if err := ev("pull_request.opened", "", map[string]any{"pull_request": map[string]any{"number": 7, "title": "DD-1 fix login", "html_url": "https://github.com/acme/app/pull/7", "state": "open", "updated_at": t0, "head": map[string]any{"ref": "dd-1-fix"}}}); err != nil {
		t.Fatal(err)
	}
	run := map[string]any{"check_run": map[string]any{"name": "build", "head_sha": "abcdef1234", "status": "completed", "conclusion": "failure",
		"completed_at": t0.Add(time.Minute), "app": map[string]any{"slug": "github-actions", "name": "GitHub Actions"}, "pull_requests": []any{map[string]any{"number": 7}}}}

	// the same check failure delivered twice: one feedback, one notification fan-out, one move
	for range 2 {
		if err := ev("check_run.completed", "d1", run); err != nil {
			t.Fatal(err)
		}
	}
	first := notes()
	if feedbacks() != 1 || column() != "Ready" || marks() != 1 {
		t.Fatalf("replayed check_run: %d feedbacks, column %q, %d marks", feedbacks(), column(), marks())
	}
	// a different delivery id is a different event: today's rules decide (the id is the key, not the payload)
	toReview()
	if err := ev("check_run.completed", "d2", run); err != nil {
		t.Fatal(err)
	}
	if feedbacks() != 2 || notes() < first || marks() != 2 {
		t.Fatalf("second delivery id: %d feedbacks, %d marks", feedbacks(), marks())
	}

	// a change request delivered twice
	toReview()
	review := map[string]any{"pull_request": map[string]any{"number": 7}, "review": map[string]any{
		"state": "changes_requested", "body": "Add a test", "html_url": "https://github.com/acme/app/pull/7#r1", "user": map[string]any{"login": "ana"}}}
	for range 2 {
		if err := ev("pull_request_review.submitted", "d3", review); err != nil {
			t.Fatal(err)
		}
	}
	if feedbacks() != 3 || column() != "Ready" {
		t.Fatalf("replayed review: %d feedbacks, column %q", feedbacks(), column())
	}

	// a failing transaction leaves no mark, and the retry applies the feedback
	toReview()
	exec(`CREATE OR REPLACE FUNCTION osf79_fail() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced'; END $$`)
	// Trigger DDL on partitioned audit_events runs while other packages' tests read it
	// (go test ./... shares the DB): lock the parent first, the order readers take, or
	// DROP TRIGGER deadlocks with them (OSF-100). The trigger fires for this task only.
	exec("BEGIN; LOCK TABLE audit_events IN ACCESS EXCLUSIVE MODE; CREATE TRIGGER osf79_fail BEFORE INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = 'pr.feedback' AND NEW.task_id = '" + task + "') EXECUTE FUNCTION osf79_fail(); COMMIT")
	failed := ev("pull_request_review.submitted", "d4", review)
	exec("BEGIN; LOCK TABLE audit_events IN ACCESS EXCLUSIVE MODE; DROP TRIGGER osf79_fail ON audit_events; COMMIT")
	exec("DROP FUNCTION osf79_fail()")
	if failed == nil || marks() != 3 || feedbacks() != 3 {
		t.Fatalf("forced failure: err %v, %d marks, %d feedbacks", failed, marks(), feedbacks())
	}
	if err := ev("pull_request_review.submitted", "d4", review); err != nil || feedbacks() != 4 || marks() != 4 {
		t.Fatalf("retry: err %v, %d feedbacks, %d marks", err, feedbacks(), marks())
	}

	// no delivery id (tests, an old gateway): works as before, writes no mark
	toReview()
	if err := ev("pull_request_review.submitted", "", review); err != nil || feedbacks() != 5 || marks() != 4 {
		t.Fatalf("empty id: err %v, %d feedbacks, %d marks", err, feedbacks(), marks())
	}

	// pruning: older than 7 days goes, newer stays
	exec("UPDATE processed_deliveries SET processed_at = now() - interval '8 days' WHERE task_id = $1 AND delivery_id IN ('d1', 'd2')", task)
	exec("UPDATE processed_deliveries SET processed_at = now() - interval '6 days' WHERE task_id = $1 AND delivery_id = 'd3'", task)
	if _, err := s.Q.PruneDeliveries(ctx); err != nil {
		t.Fatal(err)
	}
	if marks() != 2 {
		t.Fatalf("after prune: %d marks, want d3 and d4", marks())
	}
}
