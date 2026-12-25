package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestRequireUser(t *testing.T) {
	h := (&Server{}).Routes()
	for _, uid := range []string{"", "not-a-uuid"} {
		req := httptest.NewRequest("GET", "/me", nil)
		req.Header.Set("X-User-Id", uid)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("X-User-Id %q: got %d, want 401", uid, rec.Code)
		}
	}
}

// Projects + repo allocation against the real dev Postgres (both services'
// migrations applied): DATABASE_URL=... go test ./internal/api
func TestProjectsFlow(t *testing.T) {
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

	// Seed what the gateway owns: two users, one installation the first can
	// use with one granted repo, plus a repo in an installation they can't use.
	n := time.Now().UnixNano()
	var alice, bob string
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []*string{&alice, &bob} {
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	myInst, otherInst, myRepo, otherRepo := n, n+1, n+2, n+3
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id IN ($1, $2)", myInst, otherInst)
	mustExec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1,'a','User'), ($2,'b','User')", myInst, otherInst)
	mustExec("INSERT INTO user_installations (user_id, installation_id) VALUES ($1, $2)", alice, myInst)
	mustExec(`INSERT INTO installation_repos (installation_id, repo_id, full_name, private, stargazers_count, languages)
		VALUES ($1,$2,'a/mine',true,7,'{"Go":10}'), ($3,$4,'b/theirs',false,0,'{}')`, myInst, myRepo, otherInst, otherRepo)

	h := (&Server{Q: store.New(pool), DB: pool}).Routes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("X-Login-Age", "0")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	expect := func(rec *httptest.ResponseRecorder, code int, what string) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %s, want %d", what, rec.Code, rec.Body, code)
		}
	}

	expect(do(alice, "POST", "/projects", `{"name":"  "}`), 400, "blank name")
	expect(do(alice, "POST", "/projects", `{"name":"x","owner_id":"`+bob+`"}`), 400, "unknown field")
	rec := do(alice, "POST", "/projects", `{"name":"Shop"}`)
	expect(rec, 201, "create")
	var p struct{ ID string }
	json.Unmarshal(rec.Body.Bytes(), &p)
	expect(do(alice, "POST", "/projects", `{"name":"Shop"}`), 409, "duplicate name")

	// Board schema (migration 000002): seeded workflow, key, cross-project FKs.
	// Release lifecycle seed (OSF-127): Merged is the on_merge column, close_on = deploy.
	var key, statuses, closeOn string
	if err := pool.QueryRow(ctx, `SELECT p.key, p.close_on, string_agg(s.name || ':' || s.category || ':' || coalesce(s.agent_role::text, '-')
			|| CASE WHEN s.on_merge THEN ':on_merge' ELSE '' END, ',' ORDER BY s.position)
		FROM projects p JOIN board_statuses s ON s.project_id = p.id WHERE p.id = $1 GROUP BY p.key, p.close_on`, p.ID).Scan(&key, &closeOn, &statuses); err != nil {
		t.Fatal(err)
	}
	if key != "SHO" || closeOn != "deploy" || statuses != "To do:todo:-,Refine:todo:refine,Ready for agents:todo:code,In progress:active:-,Review:active:-,"+
		"Merged:active:-:on_merge,On staging:active:-,QA passed:active:-,Released:done:-" {
		t.Fatalf("board seed: key %q close_on %q statuses %q", key, closeOn, statuses)
	}
	var other string
	if err := pool.QueryRow(ctx, "INSERT INTO projects (owner_id, name, key) VALUES ($1, 'o', 'OO') RETURNING id::text", bob).Scan(&other); err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO tasks (project_id, number, status_id, position, title)
		SELECT $1, 1, id, 'a1', 't' FROM board_statuses WHERE project_id = $2 LIMIT 1`, other, p.ID)
	if err == nil || !strings.Contains(err.Error(), "23503") {
		t.Fatalf("task in another project's status: got %v, want FK violation", err)
	}

	proj := "/projects/" + p.ID

	// Release lifecycle (OSF-127): close_on and on_merge.
	var otherCloseOn string
	pool.QueryRow(ctx, "SELECT close_on FROM projects WHERE id = $1", other).Scan(&otherCloseOn)
	if otherCloseOn != "merge" {
		t.Fatalf("project made outside the seed: close_on %q, want merge (old behaviour)", otherCloseOn)
	}
	sqlState := func(sql string, args ...any) string {
		t.Helper()
		_, err := pool.Exec(ctx, sql, args...)
		var pe *pgconn.PgError
		if errors.As(err, &pe) {
			return pe.Code
		}
		return fmt.Sprint(err)
	}
	if got := sqlState(`INSERT INTO board_statuses (project_id, name, color, category, position, on_merge) VALUES ($1, 'Merged 2', '#000000', 'active', 'b1', true)`, p.ID); got != "23505" {
		t.Fatalf("second on_merge column: %s, want unique violation 23505", got)
	}
	if got := sqlState(`UPDATE board_statuses SET on_merge = true WHERE project_id = $1 AND name = 'Released'`, p.ID); got != "23514" && got != "23505" {
		t.Fatalf("on_merge on a done column: %s, want a constraint violation", got)
	}
	if got := sqlState(`UPDATE projects SET close_on = 'never' WHERE id = $1`, p.ID); got != "23514" {
		t.Fatalf("close_on outside merge|deploy|manual: %s, want check violation 23514", got)
	}
	closeOnOf := func() (c string) {
		pool.QueryRow(ctx, "SELECT close_on FROM projects WHERE id = $1", p.ID).Scan(&c)
		return
	}
	for _, bad := range []string{`{"close_on":"never"}`, `{"close_on":""}`, `{"close_on":1}`, `{}`, `{"close_on":"merge","x":1}`} {
		expect(do(alice, "PATCH", proj, bad), 400, "close_on "+bad)
	}
	expect(do(bob, "PATCH", proj, `{"close_on":"merge"}`), 404, "close_on on someone else's project")
	expect(do(alice, "PATCH", "/projects/"+other, `{"close_on":"merge"}`), 404, "close_on on a foreign project id")
	if closeOnOf() != "deploy" {
		t.Fatalf("rejected PATCHes changed close_on: %q", closeOnOf())
	}
	if rec := do(alice, "PATCH", proj, `{"close_on":"manual"}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"close_on":"manual"`) {
		t.Fatalf("set close_on: %d %s", rec.Code, rec.Body)
	}
	var closeOnAudit string
	pool.QueryRow(ctx, "SELECT detail::text FROM audit_events WHERE project_id = $1 AND action = 'project.close_on'", p.ID).Scan(&closeOnAudit)
	if !strings.Contains(closeOnAudit, `"old": "deploy"`) || !strings.Contains(closeOnAudit, `"new": "manual"`) {
		t.Fatalf("project.close_on audit: %q", closeOnAudit)
	}
	expect(do(alice, "PATCH", proj, `{"name":"Shop","close_on":"deploy"}`), 200, "rename and close_on together")
	if closeOnOf() != "deploy" {
		t.Fatalf("close_on after combined PATCH: %q", closeOnOf())
	}

	// status PATCH on_merge: moves the flag, active columns only
	statusID := func(name string) (id string) {
		pool.QueryRow(ctx, "SELECT id::text FROM board_statuses WHERE project_id = $1 AND name = $2", p.ID, name).Scan(&id)
		return
	}
	onMergeCol := func() (name string) {
		pool.QueryRow(ctx, "SELECT COALESCE(string_agg(name, ','), '') FROM board_statuses WHERE project_id = $1 AND on_merge", p.ID).Scan(&name)
		return
	}
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("Released"), `{"on_merge":true}`), 400, "on_merge on a done column")
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("Review"), `{"on_merge":"yes"}`), 400, "on_merge not a bool")
	expect(do(bob, "PATCH", proj+"/statuses/"+statusID("Review"), `{"on_merge":true}`), 404, "on_merge on someone else's project")
	expect(do(alice, "PATCH", "/projects/"+other+"/statuses/"+statusID("Review"), `{"on_merge":true}`), 404, "on_merge via a foreign project id")
	expect(do(alice, "POST", proj+"/statuses", `{"name":"Shipped","on_merge":true}`), 400, "on_merge on create")
	if rec := do(alice, "PATCH", proj+"/statuses/"+statusID("On staging"), `{"on_merge":true}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"on_merge":true`) {
		t.Fatalf("move on_merge: %d %s", rec.Code, rec.Body)
	}
	if got := onMergeCol(); got != "On staging" {
		t.Fatalf("on_merge after move: %q", got)
	}
	var onMergeAudit int
	pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE project_id = $1 AND action = 'status.update' AND detail->>'on_merge' = 'true'", p.ID).Scan(&onMergeAudit)
	if onMergeAudit != 1 {
		t.Fatalf("on_merge audit events: %d", onMergeAudit)
	}
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("On staging"), `{"category":"done"}`), 200, "on_merge column turned done")
	if got := onMergeCol(); got != "" {
		t.Fatalf("a done column kept on_merge: %q", got)
	}
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("On staging"), `{"category":"active"}`), 200, "back to active")
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("Merged"), `{"on_merge":true}`), 200, "flag back on Merged")
	if got := onMergeCol(); got != "Merged" {
		t.Fatalf("on_merge restored: %q", got)
	}

	// status PATCH deploy_env (OSF-128): one column per environment, never todo
	envOf := func(env string) (name string) {
		pool.QueryRow(ctx, "SELECT COALESCE(string_agg(name, ','), '') FROM board_statuses WHERE project_id = $1 AND lower(deploy_env) = lower($2)", p.ID, env).Scan(&name)
		return
	}
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("To do"), `{"deploy_env":"staging"}`), 400, "deploy_env on a todo column")
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("Released"), `{"deploy_env":"`+strings.Repeat("x", 101)+`"}`), 400, "deploy_env too long")
	expect(do(alice, "POST", proj+"/statuses", `{"name":"Shipped","deploy_env":"prod"}`), 400, "deploy_env on create")
	expect(do(bob, "PATCH", proj+"/statuses/"+statusID("Released"), `{"deploy_env":"production"}`), 404, "deploy_env on someone else's project")
	if rec := do(alice, "PATCH", proj+"/statuses/"+statusID("QA passed"), `{"deploy_env":" production "}`); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"deploy_env":"production"`) {
		t.Fatalf("set deploy_env: %d %s", rec.Code, rec.Body)
	}
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("Released"), `{"deploy_env":"Production"}`), 200, "deploy_env moves to Released")
	if got := envOf("production"); got != "Released" {
		t.Fatalf("production column: %q", got)
	}
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("On staging"), `{"deploy_env":"staging"}`), 200, "staging")
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("On staging"), `{"category":"todo"}`), 200, "staging column turned todo")
	if got := envOf("staging"); got != "" {
		t.Fatalf("a todo column kept deploy_env: %q", got)
	}
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("On staging"), `{"category":"active","deploy_env":"staging"}`), 200, "back to active, mapped")
	expect(do(alice, "PATCH", proj+"/statuses/"+statusID("On staging"), `{"deploy_env":null}`), 200, "unmap staging")
	if got := envOf("staging"); got != "" {
		t.Fatalf("staging after unmap: %q", got)
	}
	repo := func(id int64) string { return fmt.Sprintf("%s/repos/%d", proj, id) }

	expect(do(alice, "PUT", repo(myRepo), ""), 204, "allocate granted repo")
	expect(do(alice, "PUT", repo(myRepo), ""), 204, "allocate again (idempotent)")
	expect(do(alice, "PUT", repo(otherRepo), ""), 404, "allocate repo of foreign installation")
	expect(do(bob, "PUT", repo(myRepo), ""), 404, "allocate into someone else's project")
	expect(do(bob, "GET", proj, ""), 404, "read someone else's project")

	rec = do(alice, "GET", proj, "")
	expect(rec, 200, "get")
	if !strings.Contains(rec.Body.String(), `"full_name":"a/mine"`) || strings.Contains(rec.Body.String(), "b/theirs") ||
		!strings.Contains(rec.Body.String(), `"languages":{"Go":`) || !strings.Contains(rec.Body.String(), `"stargazers_count":7`) {
		t.Fatalf("project repos: %s", rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"base_branch":null`) {
		t.Fatalf("new repo should have no base branch: %s", rec.Body)
	}

	// Per-repo PR base branch (OSF-103).
	baseBranch := func() (b *string) {
		t.Helper()
		if err := pool.QueryRow(ctx, "SELECT base_branch FROM project_repos WHERE project_id = $1 AND github_repo_id = $2", p.ID, myRepo).Scan(&b); err != nil {
			t.Fatal(err)
		}
		return b
	}
	expect(do(alice, "PATCH", repo(myRepo), `{"base_branch":"release/1.2"}`), 200, "set base branch")
	if b := baseBranch(); b == nil || *b != "release/1.2" {
		t.Fatalf("base branch after set: %v", b)
	}
	if rec := do(alice, "GET", proj, ""); !strings.Contains(rec.Body.String(), `"base_branch":"release/1.2"`) {
		t.Fatalf("base branch not in project repos: %s", rec.Body)
	}
	var audits int
	pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE project_id = $1 AND action = 'repo.base_branch'", p.ID).Scan(&audits)
	if audits != 1 {
		t.Fatalf("repo.base_branch audit events: %d", audits)
	}
	for _, bad := range []string{
		`{"base_branch":"has space"}`, `{"base_branch":"a..b"}`, `{"base_branch":"a~b"}`, `{"base_branch":"a^b"}`,
		`{"base_branch":"a:b"}`, `{"base_branch":"a?b"}`, `{"base_branch":"a*b"}`, `{"base_branch":"a[b"}`,
		`{"base_branch":"a\\b"}`, `{"base_branch":"-x"}`, `{"base_branch":"/x"}`, `{"base_branch":"x/"}`,
		`{"base_branch":"x.lock"}`, `{"base_branch":"a/.b"}`, `{"base_branch":"x."}`, `{"base_branch":"a@{b"}`,
		`{"base_branch":"@"}`, `{"base_branch":"a//b"}`, `{"base_branch":"a\u0001b"}`,
		`{"base_branch":"` + strings.Repeat("x", 256) + `"}`, `{"base_branch":7}`,
		`{"base_branch":"main","extra":1}`, `{"bogus":"main"}`, `{}`, `not json`,
	} {
		expect(do(alice, "PATCH", repo(myRepo), bad), 400, "invalid base branch "+bad)
	}
	if b := baseBranch(); b == nil || *b != "release/1.2" {
		t.Fatalf("rejected update changed the base branch: %v", b)
	}
	expect(do(alice, "PATCH", repo(myRepo), `{"base_branch":"`+strings.Repeat("x", 255)+`"}`), 200, "255-char base branch")
	mustExec("INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", p.ID, bob)
	expect(do(bob, "PATCH", repo(myRepo), `{"base_branch":"dev"}`), 404, "member (not owner) sets base branch")
	if b := baseBranch(); b == nil || *b != strings.Repeat("x", 255) {
		t.Fatalf("non-owner changed the base branch: %v", b)
	}
	mustExec("DELETE FROM project_members WHERE project_id = $1 AND user_id = $2", p.ID, bob)
	expect(do(alice, "PATCH", repo(otherRepo), `{"base_branch":"dev"}`), 404, "base branch on unallocated repo")
	expect(do(alice, "PATCH", repo(myRepo), `{"base_branch":null}`), 200, "clear base branch (null)")
	if b := baseBranch(); b != nil {
		t.Fatalf("base branch after null: %q", *b)
	}
	expect(do(alice, "PATCH", repo(myRepo), `{"base_branch":"main"}`), 200, "set base branch again")
	expect(do(alice, "PATCH", repo(myRepo), `{"base_branch":"  "}`), 200, "clear base branch (empty)")
	if b := baseBranch(); b != nil {
		t.Fatalf("base branch after empty: %q", *b)
	}

	// Suspended installation → no new allocations.
	mustExec("UPDATE github_installations SET suspended_at = now() WHERE id = $1", myInst)
	expect(do(alice, "DELETE", repo(myRepo), ""), 204, "unallocate")
	expect(do(alice, "PUT", repo(myRepo), ""), 404, "allocate on suspended installation")
	mustExec("UPDATE github_installations SET suspended_at = NULL WHERE id = $1", myInst)

	// Repo removed from the installation (gateway sync) → allocation cascades away.
	expect(do(alice, "PUT", repo(myRepo), ""), 204, "re-allocate")
	mustExec("DELETE FROM installation_repos WHERE repo_id = $1", myRepo)
	if rec := do(alice, "GET", proj, ""); strings.Contains(rec.Body.String(), "a/mine") {
		t.Fatalf("revoked repo still allocated: %s", rec.Body)
	}

	req := httptest.NewRequest("DELETE", proj, nil)
	req.Header.Set("X-User-Id", alice)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	expect(rec, 403, "cross-site delete")

	expect(do(alice, "PATCH", proj, `{"name":"Store"}`), 200, "rename")
	expect(do(alice, "DELETE", proj, ""), 204, "delete")
	expect(do(alice, "DELETE", proj, ""), 404, "delete again")
}
