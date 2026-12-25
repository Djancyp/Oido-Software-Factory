package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Grouping, staleness, checks, orphans and overlaps, without a database.
func TestWorkBuild(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	id := func(n byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{15: n}, Valid: true} }
	at := func(d time.Duration) pgtype.Timestamptz { return pgtype.Timestamptz{Time: now.Add(d), Valid: true} }
	task := func(n byte, user, repo string, touches ...string) store.ListWorkRow {
		return store.ListWorkRow{ID: id(n), Number: int32(n), Title: "Fix it", UserID: user, UserName: strings.ToUpper(user), Repo: repo, Touches: touches}
	}
	claim := func(n byte, role store.AgentRole, lease time.Duration, wt string) store.ListClaimsRow {
		c := store.ListClaimsRow{TaskID: id(n), Role: role, ClaimedAt: at(-time.Hour), LeaseUntil: at(lease)}
		if wt != "" { // SQL NULL scans to nil
			c.Worktree = json.RawMessage(wt)
		}
		return c
	}
	out := workFacts{
		key: "OSF",
		tasks: []store.ListWorkRow{
			task(1, "bob", "a/x", "src/api/"), task(2, "alice", "a/x", "src/api/work.go", "docs"),
			task(3, "alice", "a/x", "srcs"), task(4, "", ""), task(5, "bob", "b/y", "docs/board.md"),
		},
		claims: []store.ListClaimsRow{
			claim(1, "code", -time.Minute, ""), claim(2, "code", 20*time.Minute, goodWT), claim(5, "refine", 20*time.Minute, ""),
		},
		prs: []store.ListProjectPRsRow{
			{TaskID: id(3), Number: 1, State: "open", StaticChecks: "success", DynamicChecks: "pending"},
			{TaskID: id(3), Number: 2, State: "open", StaticChecks: "failure"},
			{TaskID: id(3), Number: 3, State: "closed", DynamicChecks: "failure"},
		},
		worktrees: []store.ListProjectWorktreesRow{{TaskID: id(1), Key: "OSF-1", Branch: "osf-1-x"}, {TaskID: id(2), Key: "OSF-2", Branch: "osf-2-x"}},
		branches:  []store.ListOrphanBranchesRow{{TaskID: id(1), Key: "OSF-1", Branch: "osf-1-x"}, {TaskID: id(9), Key: "OSF-9", Branch: "osf-9-x"}, {TaskID: id(2), Key: "OSF-2"}},
		repos:     []string{"a/x", "b/y"},
	}.build(now)

	shape := []string{}
	for _, r := range out.Repos {
		for _, d := range r.Developers {
			repo, user := "-", "-"
			if r.Repo != nil {
				repo = *r.Repo
			}
			if d.User != nil {
				user = d.User.Name
			}
			for _, it := range d.Items {
				shape = append(shape, repo+" "+user+" "+it.Key)
			}
		}
	}
	if want := []string{"a/x ALICE OSF-2", "a/x ALICE OSF-3", "a/x BOB OSF-1", "b/y BOB OSF-5", "- - OSF-4"}; !reflect.DeepEqual(shape, want) || len(out.Repos) != 3 {
		t.Fatalf("groups: %v", shape)
	}
	two, three := out.Repos[0].Developers[0].Items[0], out.Repos[0].Developers[0].Items[1]
	one := out.Repos[0].Developers[1].Items[0]
	if !one.Claim.Stale || !one.Claim.LastHeartbeat.Equal(now.Add(-31*time.Minute)) || *one.Branch != "osf-1-fix-it" || one.Worktree != nil {
		t.Errorf("stale item: %+v %+v", one, one.Claim)
	}
	if two.Claim.Stale || *two.Branch != "osf-1-x" || len(two.Worktree) == 0 { // goodWT's branch
		t.Errorf("reported item: %+v", two)
	}
	if three.Claim != nil || three.Branch != nil || three.Checks != (workChecks{"failure", "pending"}) || len(three.PRs) != 3 {
		t.Errorf("review item: %+v", three)
	}
	// "srcs" is not in "src/"; OSF-5 is only being refined
	if want := []workOverlap{{[2]string{"OSF-1", "OSF-2"}, []string{"src/api/", "src/api/work.go"}}}; !reflect.DeepEqual(out.Overlaps, want) {
		t.Errorf("overlaps: %+v", out.Overlaps)
	}
	if len(out.Orphans) != 2 || out.Orphans[0].Kind != "worktree" || out.Orphans[0].Key != "OSF-1" || out.Orphans[1].Kind != "branch" || out.Orphans[1].Key != "OSF-9" {
		t.Errorf("orphans: %+v", out.Orphans)
	}

	raw, _ := json.Marshal(workFacts{}.build(now))
	if string(raw) != `{"repos":[],"orphans":[],"overlaps":[]}` {
		t.Errorf("empty: %s", raw)
	}
}

// countQueries counts the statements a pool sends.
type countQueries struct{ n int }

func (c *countQueries) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	c.n++
	return ctx
}
func (c *countQueries) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestWorkView
func TestWorkView(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	logToTest(t)
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	queries := &countQueries{}
	cfg.ConnConfig.Tracer = queries
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	one := func(out any, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	var alice, bob, eve string
	for name, u := range map[string]*string{"alice": &alice, "bob": &bob, "eve": &eve} {
		one(u, "INSERT INTO users (name) VALUES ($1) RETURNING id::text", name)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	h := (&Server{Q: store.New(pool), DB: pool}).Routes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if user != "" {
			req.Header.Set("X-User-Id", user)
		}
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	var proj struct{ ID, Key string }
	if rec := do(alice, "POST", "/projects", `{"name":"Work"}`); rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &proj) != nil {
		t.Fatalf("project: %d %s", rec.Code, rec.Body)
	}
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", proj.ID)
	exec("INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", proj.ID, bob)
	inst := time.Now().UnixNano()
	repo := inst + 1
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	defer pool.Exec(ctx, "DELETE FROM pr_checks WHERE github_repo_id = $1", repo) // no FK
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repo)
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", proj.ID, inst, repo)

	key := func(n int) string { return fmt.Sprintf("%s-%d", proj.Key, n) }
	branch := func(n int) string { return strings.ToLower(key(n)) + "-x" }
	addTask := func(n int, column, touches string) (id string) {
		t.Helper()
		one(&id, `INSERT INTO tasks (project_id, number, status_id, position, title, touches, blast_radius)
			SELECT $1, $2::int, id, 'w' || lpad($2::text, 4, '0') || 'V', 'x', $4::text[], 'low'
			FROM board_statuses WHERE project_id = $1 AND name = $3 RETURNING id::text`, proj.ID, n, column, touches)
		return id
	}
	token := func(user string) (id string) {
		t.Helper()
		one(&id, "INSERT INTO agent_tokens (project_id, user_id, name, hash) VALUES ($1, $2, 'laptop', sha256($3::text::bytea)) RETURNING id::text", proj.ID, user, "work "+user)
		return id
	}
	aliceTok, bobTok := token(alice), token(bob)
	addClaim := func(task, tok, lease string, wt any) {
		t.Helper()
		exec(`INSERT INTO task_claims (task_id, project_id, token_id, status_id, from_status, role, lease_until, claimed_at, worktree)
			SELECT id, project_id, $2::uuid, status_id, status_id, 'code', now() + $3::interval, now() - interval '2 hours', $4::jsonb FROM tasks WHERE id = $1`, task, tok, lease, wt)
	}
	ev := func(task, user, tok, action, detail string) {
		t.Helper()
		exec(`INSERT INTO audit_events (project_id, task_id, actor_kind, actor_id, actor_user, actor_name, action, detail)
			VALUES ($1, $2, 'agent', $3, $4, 'laptop', $5, $6)`, proj.ID, task, tok, user, action, detail)
	}
	pr := func(task string, n int, state string) {
		t.Helper()
		exec(`INSERT INTO task_pull_requests (task_id, project_id, github_repo_id, number, title, url, state, updated_at)
			VALUES ($1, $2, $3, $4, 'pr', 'https://github.com/acme/app/pull/1', $5, now())`, task, proj.ID, repo, n, state)
	}

	t1 := addTask(1, "In progress", "{src/api/}") // alice, live, reported
	addClaim(t1, aliceTok, "20 minutes", goodWT)
	t2 := addTask(2, "In progress", "{src/api/work.go}") // bob, stale; overlaps 1
	addClaim(t2, bobTok, "-1 minute", nil)
	t3 := addTask(3, "Review", "{docs/}") // bob handed back, PR open, a feedback round
	ev(t3, bob, bobTok, "agent.claim", `{"role":"code"}`)
	ev(t3, bob, bobTok, "agent.complete", `{"role":"code","branch":"`+branch(3)+`","pr_url":""}`)
	ev(t3, bob, bobTok, "pr.feedback", `{}`)
	pr(t3, 3, "open")
	exec(`INSERT INTO pr_checks (github_repo_id, pr_number, app, name, category, url, head_sha, conclusion, updated_at) VALUES
		($1, 3, 'ci', 'lint', 'static', '', 'new', 'success', now()),
		($1, 3, 'ci', 'test', 'dynamic', '', 'new', NULL, now()),
		($1, 3, 'ci', 'old', 'static', '', 'old', 'failure', now() - interval '1 hour')`, repo)
	t4 := addTask(4, "Review", "{}") // merged: not in flight, not an orphan
	ev(t4, bob, bobTok, "agent.complete", `{"role":"code","branch":"`+branch(4)+`","pr_url":""}`)
	pr(t4, 4, "merged")
	t5 := addTask(5, "To do", "{}") // PR closed unmerged: orphan branch
	ev(t5, alice, aliceTok, "agent.complete", `{"role":"code","branch":"`+branch(5)+`","pr_url":"https://github.com/acme/app/pull/5"}`)
	pr(t5, 5, "closed")
	t6 := addTask(6, "To do", "{}")       // kept worktree, nobody on it
	for _, id := range []string{t1, t6} { // t1's is of another run; it is claimed, so not listed
		exec(`INSERT INTO agent_worktrees (token_id, task_id, project_id, path, branch, ahead, dirty, reason)
			VALUES ($1, $2, $3, '/r/.osf/wt/x', 'b', 2, true, 'unpushed work, kept')`, bobTok, id, proj.ID)
	}
	t7 := addTask(7, "To do", "{}") // branch that isn't the ticket's
	ev(t7, alice, aliceTok, "agent.complete", `{"role":"code","branch":"main","pr_url":""}`)

	path := "/projects/" + proj.ID + "/work"
	if rec := do(eve, "GET", path, ""); rec.Code != 404 {
		t.Fatalf("non-member: %d", rec.Code)
	}
	if rec := do("", "GET", path, ""); rec.Code != 401 {
		t.Fatalf("signed out: %d", rec.Code)
	}
	if rec := do(alice, "GET", "/projects/"+t1+"/work", ""); rec.Code != 404 {
		t.Fatalf("unknown project: %d", rec.Code)
	}

	type item struct {
		Key, Status, Branch string
		Claim               *struct {
			User  string
			Stale bool
		}
		Prs            []struct{ State, Url string }
		Checks         struct{ Static, Dynamic string }
		FeedbackRounds int `json:"feedback_rounds"`
		Touches        []string
		BlastRadius    string `json:"blast_radius"`
		Worktree       *struct {
			Path  string
			Ahead int
			Dirty bool
		}
	}
	type work struct {
		Repos []struct {
			Repo       string
			Developers []struct {
				User  struct{ ID, Name string }
				Items []item
			}
		}
		Orphans []struct {
			Kind, Key, Branch, User string
			Path                    *string
		}
		Overlaps []struct{ Tasks, Paths []string }
	}
	get := func(user string) (out work) {
		t.Helper()
		rec := do(user, "GET", path, "")
		if rec.Code != 200 {
			t.Fatalf("work: %d %s", rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	queries.n = 0
	got := get(bob) // any member, not only the owner
	small := queries.n

	if len(got.Repos) != 1 || got.Repos[0].Repo != "acme/app" || len(got.Repos[0].Developers) != 2 {
		t.Fatalf("groups: %+v", got.Repos)
	}
	a, b := got.Repos[0].Developers[0], got.Repos[0].Developers[1]
	if a.User.ID != alice || len(a.Items) != 1 || a.Items[0].Key != key(1) || b.User.ID != bob || len(b.Items) != 2 || b.Items[0].Key != key(2) || b.Items[1].Key != key(3) {
		t.Fatalf("developers: %+v / %+v", a, b)
	}
	if it := a.Items[0]; it.Claim == nil || it.Claim.Stale || it.Claim.User != "alice" || it.Worktree == nil || it.Worktree.Ahead != 2 || !it.Worktree.Dirty ||
		it.Branch != "osf-1-x" || it.Status != "In progress" || it.BlastRadius != "low" || len(it.Touches) != 1 {
		t.Errorf("live item: %+v", it)
	}
	if it := b.Items[0]; it.Claim == nil || !it.Claim.Stale || it.Worktree != nil {
		t.Errorf("stale item: %+v", it)
	}
	if it := b.Items[1]; it.Claim != nil || it.Branch != branch(3) || len(it.Prs) != 1 || it.Prs[0].State != "open" || it.Prs[0].Url == "" ||
		it.Checks.Static != "success" || it.Checks.Dynamic != "pending" || it.FeedbackRounds != 1 {
		t.Errorf("review item: %+v", it)
	}
	if len(got.Overlaps) != 1 || !reflect.DeepEqual(got.Overlaps[0].Tasks, []string{key(1), key(2)}) {
		t.Errorf("overlaps: %+v", got.Overlaps)
	}
	if len(got.Orphans) != 2 || got.Orphans[0].Kind != "worktree" || got.Orphans[0].Key != key(6) || got.Orphans[0].Path == nil || got.Orphans[0].User != "bob" ||
		got.Orphans[1].Kind != "branch" || got.Orphans[1].Key != key(5) || got.Orphans[1].Branch != branch(5) || got.Orphans[1].Path != nil || got.Orphans[1].User != "alice" {
		t.Errorf("orphans: %+v", got.Orphans)
	}

	// --- 100 more in flight: same number of queries, still fast
	for n := 100; n < 200; n++ {
		id := addTask(n, "Review", fmt.Sprintf("{pkg/%d/}", n))
		ev(id, bob, bobTok, "agent.claim", `{"role":"code"}`)
		pr(id, n, "open")
	}
	queries.n = 0
	start := time.Now()
	got = get(alice)
	took := time.Since(start)
	if len(got.Repos) != 1 || len(got.Repos[0].Developers) != 2 || len(got.Repos[0].Developers[1].Items) != 102 {
		t.Fatalf("100 more: %+v", got.Repos)
	}
	if queries.n != small {
		t.Errorf("queries grew with the board: %d, then %d", small, queries.n)
	}
	t.Logf("103 in flight: %s, %d queries", took, queries.n)
	if took > time.Second { // the target is 200 ms; slack for a loaded CI runner
		t.Errorf("103 in-flight tickets took %s", took)
	}
}
