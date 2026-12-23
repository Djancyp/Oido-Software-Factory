package syncer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Each auto-merge criterion (OSF-30), passing and failing. No DB.
func TestBlocker(t *testing.T) {
	ok := "success"
	bad := "failure"
	good := func() mergeCase {
		c := mergeCase{
			project: store.AutoMergeProjectsRow{AutoMergeMaxBlast: store.BlastRadiusLow, AutoMergeRequireApproval: true, ProtectedPaths: []string{"db/"}},
			tasks:   []store.AutoMergeTasksRow{{BlastRadius: store.NullBlastRadius{BlastRadius: store.BlastRadiusLow, Valid: true}, Touches: []string{"web/"}}},
			files:   []string{"web/a.ts", "web/b/c.ts"},
			runs:    []github.CheckRun{{Name: "lint", HeadSHA: "abc", Status: "completed", Conclusion: &ok}},
			reviews: []github.PullReview{{State: "APPROVED"}},
		}
		c.pull.State, c.pull.Head.SHA, c.pull.Base.Ref, c.pull.Base.Repo.DefaultBranch = "open", "abc", "main", "main"
		c.pull.User.Login = "osf-bot[bot]"
		c.reviews[0].User.Login = "alice"
		return c
	}
	review := func(who, state string) github.PullReview {
		r := github.PullReview{State: state}
		r.User.Login = who
		return r
	}
	cases := []struct {
		name, want string
		edit       func(c *mergeCase)
	}{
		{"all criteria hold", "", func(c *mergeCase) {}},
		{"no approval needed", "", func(c *mergeCase) { c.project.AutoMergeRequireApproval, c.reviews = false, nil }},
		{"medium allowed", "", func(c *mergeCase) {
			c.project.AutoMergeMaxBlast = store.BlastRadiusMedium
			c.tasks[0].BlastRadius.BlastRadius = store.BlastRadiusMedium
		}},
		{"neutral and skipped runs pass", "", func(c *mergeCase) {
			n, s := "neutral", "skipped"
			c.runs = append(c.runs, github.CheckRun{HeadSHA: "abc", Status: "completed", Conclusion: &n}, github.CheckRun{HeadSHA: "abc", Status: "completed", Conclusion: &s})
		}},
		{"changes requested then approved by the same reviewer", "", func(c *mergeCase) {
			c.reviews = []github.PullReview{review("bob", "CHANGES_REQUESTED"), review("bob", "COMMENTED"), review("bob", "APPROVED")}
		}},
		{"no linked task", "no linked task", func(c *mergeCase) { c.tasks = nil }},
		{"blast above max", "blast radius above the maximum", func(c *mergeCase) { c.tasks[0].BlastRadius.BlastRadius = store.BlastRadiusMedium }},
		{"not refined", "a task isn't refined (no blast radius)", func(c *mergeCase) { c.tasks[0].BlastRadius.Valid = false }},
		{"empty touches", "a task has no predicted touches", func(c *mergeCase) { c.tasks[0].Touches = nil }},
		{"closed", "not open", func(c *mergeCase) { c.pull.State = "closed" }},
		{"draft", "draft", func(c *mergeCase) { c.pull.Draft = true }},
		{"base not default (no configured base)", "base isn't the configured base branch", func(c *mergeCase) { c.pull.Base.Ref = "release" }},
		{"empty base ref", "base isn't the configured base branch", func(c *mergeCase) { c.pull.Base.Ref, c.pull.Base.Repo.DefaultBranch = "", "" }},
		{"configured base matches", "", func(c *mergeCase) {
			c.project.BaseBranch = pgtype.Text{String: "release/1.2", Valid: true}
			c.pull.Base.Ref = "release/1.2"
		}},
		{"default branch while another base is configured", "base isn't the configured base branch", func(c *mergeCase) {
			c.project.BaseBranch = pgtype.Text{String: "release/1.2", Valid: true}
		}},
		{"file outside touches", "changes files outside the predicted touches", func(c *mergeCase) { c.files = append(c.files, "webhooks/x.go") }},
		{"protected path", "changes a protected path", func(c *mergeCase) {
			c.tasks[0].Touches = []string{"web/", "db/"}
			c.files = append(c.files, "db/migrations/1.sql")
		}},
		{"no check runs", "no check runs", func(c *mergeCase) { c.runs = nil }},
		{"failed check", "check tests isn't green", func(c *mergeCase) {
			c.runs = append(c.runs, github.CheckRun{Name: "tests", HeadSHA: "abc", Status: "completed", Conclusion: &bad})
		}},
		{"pending check", "check tests isn't green", func(c *mergeCase) {
			c.runs = append(c.runs, github.CheckRun{Name: "tests", HeadSHA: "abc", Status: "in_progress"})
		}},
		{"check on another commit", "check lint isn't green", func(c *mergeCase) { c.runs[0].HeadSHA = "old" }},
		{"changes requested outstanding", "changes requested", func(c *mergeCase) {
			c.reviews = append(c.reviews, review("bob", "APPROVED"), review("bob", "COMMENTED"), review("carol", "CHANGES_REQUESTED"))
		}},
		{"approval required, none", "no approval", func(c *mergeCase) { c.reviews = []github.PullReview{review("bob", "COMMENTED")} }},
		{"approval dismissed", "no approval", func(c *mergeCase) {
			c.reviews = []github.PullReview{review("bob", "APPROVED"), review("bob", "DISMISSED")}
		}},
		{"author's own approval", "no approval", func(c *mergeCase) { c.reviews = []github.PullReview{review("OSF-bot[bot]", "APPROVED")} }},
	}
	for _, tc := range cases {
		c := good()
		tc.edit(&c)
		if got := blocker(c); got != tc.want {
			t.Errorf("%s: blocker = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// fakeMergeGH: the GitHub reads auto-merge makes, and the merge.
type fakeMergeGH struct {
	mu        sync.Mutex
	conclude  string
	mergeCode int
	merges    []map[string]string
	perms     []map[string]string
}

func (f *fakeMergeGH) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/token"):
		var b struct {
			Permissions map[string]string `json:"permissions"`
		}
		json.NewDecoder(r.Body).Decode(&b)
		f.perms = append(f.perms, b.Permissions)
		json.NewEncoder(w).Encode(map[string]any{"token": "t", "expires_at": time.Now().Add(time.Hour)})
	case strings.HasSuffix(p, "/files"):
		json.NewEncoder(w).Encode([]map[string]any{{"filename": "web/login.ts"}})
	case strings.HasSuffix(p, "/check-runs"):
		json.NewEncoder(w).Encode(map[string]any{"check_runs": []map[string]any{
			{"name": "tests", "head_sha": "sha1", "status": "completed", "conclusion": f.conclude}}})
	case strings.HasSuffix(p, "/reviews"):
		json.NewEncoder(w).Encode([]map[string]any{{"state": "APPROVED", "user": map[string]any{"login": "alice"}}})
	case strings.HasSuffix(p, "/merge") && r.Method == http.MethodPut:
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		f.merges = append(f.merges, b)
		w.WriteHeader(f.mergeCode)
		w.Write([]byte(`{"message":"m"}`))
	case strings.Contains(p, "/pulls/"):
		json.NewEncoder(w).Encode(map[string]any{"state": "open", "user": map[string]any{"login": "bot"},
			"head": map[string]any{"sha": "sha1"}, "base": map[string]any{"ref": "main", "repo": map[string]any{"default_branch": "main"}}})
	default:
		http.NotFound(w, r)
	}
}

// Off by default; on → merges with the head SHA and audits; a refused merge
// doesn't fail the webhook. DATABASE_URL=... go test ./internal/syncer -run TestAutoMerge
func TestAutoMerge(t *testing.T) {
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
	p, err := store.New(pool).CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "AM", Key: "AM"})
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", p.ID, inst, repoID)
	var task string
	one(&task, `INSERT INTO tasks (project_id, number, status_id, position, title, priority, actionable, blast_radius, touches)
		SELECT $1, 1, id, 'a1', 'Fix login', 'high', true, 'low', '{web/}' FROM board_statuses WHERE project_id = $1 AND name = 'Review' RETURNING id::text`, p.ID)
	exec("UPDATE projects SET next_task_number = 2 WHERE id = $1", p.ID)

	gh := &fakeMergeGH{conclude: "success", mergeCode: 200}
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
	run := func() {
		ev("check_run.completed", map[string]any{"check_run": map[string]any{"name": "tests", "head_sha": "sha1", "status": "completed",
			"conclusion": "success", "started_at": time.Now(), "app": map[string]any{"slug": "github-actions"}, "pull_requests": []map[string]any{{"number": 7}}}})
	}
	merges := func() int { gh.mu.Lock(); defer gh.mu.Unlock(); return len(gh.merges) }
	ev("pull_request.opened", map[string]any{"pull_request": map[string]any{"number": 7, "title": "AM-1 fix login", "html_url": "https://github.com/acme/app/pull/7",
		"state": "open", "updated_at": time.Now(), "head": map[string]any{"ref": "am-1-fix-login"}}})
	run()
	if merges() != 0 {
		t.Fatal("merged with auto-merge off")
	}
	exec(`UPDATE projects SET
		auto_merge_enabled = true,
		auto_merge_max_blast = 'medium',
		auto_merge_require_approval = false,
		auto_merge_method = 'rebase'
		WHERE id = $1`, p.ID)
	gh.conclude = "failure"
	run()
	if merges() != 0 {
		t.Fatal("merged with a failed check")
	}
	gh.conclude = "success"
	run()
	if merges() != 1 || gh.merges[0]["sha"] != "sha1" || gh.merges[0]["merge_method"] != "rebase" {
		t.Fatalf("merge calls: %+v", gh.merges)
	}
	if last := gh.perms[len(gh.perms)-1]; last["contents"] != "write" || last["pull_requests"] != "write" || last["issues"] != "" {
		t.Fatalf("merge token permissions: %v", last)
	}
	var audits int
	one(&audits, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'pr.auto_merge' AND detail->>'sha' = 'sha1'", task)
	if audits != 1 {
		t.Fatalf("pr.auto_merge audit events: %d", audits)
	}
	gh.mergeCode = http.StatusConflict // head moved: logged, the webhook still succeeds
	run()
	one(&audits, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'pr.auto_merge'", task)
	if merges() != 2 || audits != 1 {
		t.Fatalf("after 409: merges %d, audits %d", merges(), audits)
	}
	// the refusal is reported with GitHub's status and message, not as a merge
	rs := s.EvaluateMerge(ctx, repoID, 7)
	if len(rs) != 1 || rs[0].Merged || rs[0].Blocker != "" || github.Status(rs[0].Err) != http.StatusConflict || !strings.Contains(rs[0].Err.Error(), "409 m") {
		t.Fatalf("409 result: %+v", rs)
	}
	gh.mergeCode, gh.conclude = 200, "failure"
	if rs := s.EvaluateMerge(ctx, repoID, 7); len(rs) != 1 || rs[0].Merged || rs[0].Err != nil || rs[0].Blocker != "check tests isn't green" {
		t.Fatalf("blocked result: %+v", rs)
	}
	if rs := s.EvaluateMerge(ctx, repoID, 8); len(rs) != 0 { // a PR linked to no task: no decision
		t.Fatalf("unlinked PR: %+v", rs)
	}

	// OSF-95: the latest verdict is stored on the link, and the board shows it while the PR is open
	shown := func() string {
		t.Helper()
		prs, err := store.New(pool).ListProjectPRs(ctx, p.ID)
		if err != nil || len(prs) != 1 {
			t.Fatalf("board PRs: %+v %v", prs, err)
		}
		return prs[0].AutoMergeBlocker
	}
	if got := shown(); got != "check tests isn't green" {
		t.Fatalf("stored blocker %q", got)
	}
	gh.mergeCode, gh.conclude = http.StatusConflict, "success"
	s.EvaluateMerge(ctx, repoID, 7)
	if got := shown(); got != "GitHub answered 409 (retried on the next event)" {
		t.Fatalf("stored refusal %q", got)
	}
	gh.mergeCode = 200
	if rs := s.EvaluateMerge(ctx, repoID, 7); len(rs) != 1 || !rs[0].Merged {
		t.Fatalf("merge again: %+v", rs)
	}
	var stored *string
	one(&stored, "SELECT auto_merge_blocker FROM task_pull_requests WHERE task_id = $1", task)
	if stored != nil || shown() != "" {
		t.Fatalf("merged PR keeps blocker %v", *stored)
	}
	gh.conclude = "failure"
	s.EvaluateMerge(ctx, repoID, 7)
	exec("UPDATE task_pull_requests SET state = 'closed' WHERE task_id = $1", task)
	if got := shown(); got != "" {
		t.Fatalf("closed PR shows blocker %q", got)
	}
}
