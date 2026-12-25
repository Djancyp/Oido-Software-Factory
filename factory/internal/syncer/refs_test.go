package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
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
	pool.Exec(ctx, "UPDATE projects SET close_on = 'merge' WHERE id = $1", p.ID) // merge → done (TestReleaseLifecycle covers deploy)
	gh := &fakeGitHub{repoID: repoID, issues: map[int]*github.Issue{}, labels: map[string]string{}, clock: time.Now().Add(-time.Hour)}
	srv := httptest.NewServer(http.HandlerFunc(gh.handler))
	defer srv.Close()
	s := New(pool, &github.Client{API: srv.URL, HTTP: srv.Client(), Tokens: &github.Tokens{GatewayURL: srv.URL, Secret: "x", HTTP: srv.Client()}})
	ev := func(key string, payload map[string]any) {
		t.Helper()
		payload["repository"] = map[string]any{"id": repoID}
		if err := s.HandleEvent(ctx, key, mustJSON(payload), ""); err != nil {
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

// Open PRs are re-read from GitHub when no webhook came (agent-queue.md step 5):
// DATABASE_URL=... go test ./internal/syncer -run TestReconcilePRs
func TestReconcilePRs(t *testing.T) {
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
	p, err := store.New(pool).CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "PRs", Key: "PRR"})
	if err != nil {
		t.Fatal(err)
	}
	pool.Exec(ctx, "INSERT INTO project_repos (project_id, installation_id, github_repo_id, issues_sync) VALUES ($1, $2, $3, true)", p.ID, inst, repoID)
	pool.Exec(ctx, "UPDATE projects SET close_on = 'merge' WHERE id = $1", p.ID) // merge → done

	// the fake serves GET .../pulls/{n} from prs (open, merged, 403 or 404 by n) and counts the reads
	gh := &fakeGitHub{repoID: repoID, issues: map[int]*github.Issue{}, labels: map[string]string{}, clock: time.Now().Add(-time.Hour)}
	var mu sync.Mutex
	reads := map[int]int{}
	titles := map[int]string{}
	merged := map[int]time.Time{} // PRs merged on GitHub, no webhook sent
	forbidden, missing := map[int]bool{}, map[int]bool{}
	opened := time.Now().Add(-time.Hour).UTC()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var num int
		if _, err := fmt.Sscanf(r.URL.Path, fmt.Sprintf("/repositories/%d/pulls/%%d", repoID), &num); err != nil {
			gh.handler(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		reads[num]++
		switch {
		case forbidden[num]:
			w.Header().Set("Retry-After", "120")
			w.WriteHeader(403)
		case missing[num]:
			w.WriteHeader(404)
		default:
			pr := map[string]any{"number": num, "title": titles[num], "html_url": "https://x/pull", "state": "open", "updated_at": opened, "head": map[string]any{"ref": "x"}}
			if at, ok := merged[num]; ok {
				pr["state"], pr["merged"], pr["updated_at"] = "closed", true, at
			}
			json.NewEncoder(w).Encode(pr)
		}
	}))
	defer srv.Close()
	s := New(pool, &github.Client{API: srv.URL, HTTP: srv.Client(), Tokens: &github.Tokens{GatewayURL: srv.URL, Secret: "x", HTTP: srv.Client()}})
	count := func(num int) int { mu.Lock(); defer mu.Unlock(); return reads[num] }

	// tasks 1..4 from issues; the PR number equals the task number so the fake can name it
	taskNum := map[int]int{}
	for i := 1; i <= 4; i++ {
		payload := map[string]any{"issue": gh.set(i, func(is *github.Issue) { is.Title = fmt.Sprintf("T%d", i) }), "repository": map[string]any{"id": repoID}}
		if err := s.HandleEvent(ctx, "issues.opened", mustJSON(payload), ""); err != nil {
			t.Fatal(err)
		}
		var id string
		one(&id, "SELECT task_id::text FROM task_github WHERE github_repo_id = $1 AND issue_number = $2", repoID, i)
		var num int
		one(&num, "SELECT number FROM tasks WHERE id = $1", id)
		taskNum[i] = num
	}
	pr := func(num int, title string) github.PullRequest {
		return github.PullRequest{Number: num, Title: title, HTMLURL: "https://x/pull", State: "open", UpdatedAt: opened}
	}
	// one PR (7) names two tasks
	titles[taskNum[1]] = fmt.Sprintf("PRR-%d and PRR-%d", taskNum[1], taskNum[2])
	if err := s.ApplyPullRequest(ctx, repoID, pr(taskNum[1], titles[taskNum[1]])); err != nil {
		t.Fatal(err)
	}
	num1 := taskNum[1]
	state := func(num int) (out string) {
		one(&out, "SELECT string_agg(tp.state || ':' || s.category::text, ',' ORDER BY tp.task_id) FROM task_pull_requests tp JOIN tasks t ON t.id = tp.task_id JOIN board_statuses s ON s.id = t.status_id WHERE tp.github_repo_id = $1 AND tp.number = $2", repoID, num)
		return
	}
	mergedEvents := func() (c int) {
		one(&c, "SELECT count(*) FROM audit_events WHERE project_id = $1 AND action = 'pr.merged'", p.ID)
		return
	}

	// never checked: one GET for the two linked tasks; then not again within 15 min
	s.ReconcilePRsDue(ctx)
	s.ReconcilePRsDue(ctx)
	if c := count(num1); c != 1 {
		t.Fatalf("GETs after two passes: %d", c)
	}
	// merged on GitHub with no webhook; the check is 20 min old
	merged[num1] = opened.Add(time.Minute)
	pool.Exec(ctx, "UPDATE task_pull_requests SET checked_at = now() - interval '20 minutes' WHERE project_id = $1", p.ID)
	s.ReconcilePRsDue(ctx)
	if got := state(num1); got != "merged:done,merged:done" || mergedEvents() != 2 || count(num1) != 2 {
		t.Fatalf("after reconcile: %q, %d merged events, %d GETs", got, mergedEvents(), count(num1))
	}
	s.ReconcilePRsDue(ctx) // merged rows are not open any more
	if mergedEvents() != 2 || count(num1) != 2 {
		t.Fatalf("second reconcile read or audited again: %d events, %d GETs", mergedEvents(), count(num1))
	}

	// 403 + Retry-After stops the pass and pauses it; 404 is marked and the pass goes on
	num3, num4 := taskNum[3], taskNum[4]
	for _, n := range []int{num3, num4} {
		titles[n] = fmt.Sprintf("PRR-%d", n)
		s.ApplyPullRequest(ctx, repoID, pr(n, titles[n]))
	}
	forbidden[num3] = true
	s.ReconcilePRsDue(ctx)
	reads3 := count(num3)
	s.ReconcilePRsDue(ctx)
	if reads3 != 1 || count(num3) != 1 || count(num4) > 1 {
		t.Fatalf("rate limit: PR %d read %d then %d times", num3, reads3, count(num3))
	}
	s.prPausedUntil = time.Time{}
	forbidden[num3], missing[num3] = false, true
	pool.Exec(ctx, "UPDATE task_pull_requests SET checked_at = NULL WHERE project_id = $1 AND state = 'open'", p.ID)
	s.ReconcilePRsDue(ctx)
	var checked int
	one(&checked, "SELECT count(*) FROM task_pull_requests WHERE project_id = $1 AND checked_at IS NOT NULL AND state = 'open'", p.ID)
	if checked != 2 {
		t.Fatalf("a 404 must be marked checked and the pass go on: %d of 2 open PRs checked", checked)
	}
}
