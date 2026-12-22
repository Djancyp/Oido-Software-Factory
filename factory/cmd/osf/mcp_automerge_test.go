package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/api"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/syncer"
)

// The MCP code hand-back must carry a linkable PR (OSF-43). No DB.
func TestCheckPRHandBack(t *testing.T) {
	var cl claim
	cl.Role, cl.Branch, cl.Repos = "code", "osf-12-fix-login", []string{"acme/app"}
	cl.Task.Key = "OSF-12"
	cases := []struct {
		name, args, err string
	}{
		{"ok", `{"branch":"osf-12-fix-login","pr_url":"https://github.com/acme/app/pull/7"}`, ""},
		{"own branch naming the key, any case", `{"branch":"feature/OSF-12","pr_url":"https://github.com/ACME/app/pull/7/"}`, ""},
		{"no branch", `{"pr_url":"https://github.com/acme/app/pull/7"}`, "needs branch and pr_url"},
		{"no pr_url", `{"branch":"osf-12-fix-login"}`, "needs branch and pr_url"},
		{"blank pr_url", `{"branch":"osf-12-fix-login","pr_url":"  "}`, "needs branch and pr_url"},
		{"not https", `{"branch":"osf-12-x","pr_url":"http://github.com/acme/app/pull/7"}`, "isn't a pull request URL"},
		{"not a PR", `{"branch":"osf-12-x","pr_url":"https://github.com/acme/app/issues/7"}`, "isn't a pull request URL"},
		{"other repo", `{"branch":"osf-12-x","pr_url":"https://github.com/evil/app/pull/7"}`, "isn't a repo of this project"},
		{"branch without the key", `{"branch":"fix-login","pr_url":"https://github.com/acme/app/pull/7"}`, "doesn't name OSF-12"},
		{"branch with another key", `{"branch":"osf-123-fix","pr_url":"https://github.com/acme/app/pull/7"}`, "doesn't name OSF-12"},
	}
	for _, tc := range cases {
		args := map[string]any{}
		json.Unmarshal([]byte(tc.args), &args)
		_, err := checkPRHandBack(cl, args)
		switch {
		case tc.err == "" && err != nil:
			t.Errorf("%s: %v", tc.name, err)
		case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
			t.Errorf("%s: err %v, want %q", tc.name, err, tc.err)
		}
	}
}

// mergeGH: the GitHub reads auto-merge makes, and the merge.
type mergeGH struct {
	mu        sync.Mutex
	review    string
	mergeCode int
	merges    []map[string]string
}

func (f *mergeGH) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/token"):
		json.NewEncoder(w).Encode(map[string]any{"token": "t", "expires_at": time.Now().Add(time.Hour)})
	case strings.HasSuffix(p, "/files"):
		json.NewEncoder(w).Encode([]map[string]any{{"filename": "web/login.ts"}})
	case strings.HasSuffix(p, "/check-runs"):
		json.NewEncoder(w).Encode(map[string]any{"check_runs": []map[string]any{
			{"name": "tests", "head_sha": "sha1", "status": "completed", "conclusion": "success"}}})
	case strings.HasSuffix(p, "/reviews"):
		json.NewEncoder(w).Encode([]map[string]any{{"state": f.review, "user": map[string]any{"login": "alice"}}})
	case strings.HasSuffix(p, "/merge") && r.Method == http.MethodPut:
		var b map[string]string
		json.NewDecoder(r.Body).Decode(&b)
		f.merges = append(f.merges, b)
		w.WriteHeader(f.mergeCode)
		w.Write([]byte(`{"message":"Head branch was modified. Review and try the merge again."}`))
	case strings.Contains(p, "/pulls/"):
		json.NewEncoder(w).Encode(map[string]any{"state": "open", "user": map[string]any{"login": "dev"},
			"head": map[string]any{"sha": "sha1"}, "base": map[string]any{"ref": "main", "repo": map[string]any{"default_branch": "main"}}})
	default:
		http.NotFound(w, r)
	}
}

// The supported MCP workflow end to end (OSF-43): claim a code ticket over
// MCP, hand it back with branch and PR, GitHub's PR events link the PR and
// auto-merge re-evaluates: blocked with a named reason, merged once (one
// pr.auto_merge event), and a refused merge reported with GitHub's status
// and message while the webhook still succeeds.
// DATABASE_URL=... go test ./cmd/osf -run TestMCPAutoMerge
func TestMCPAutoMerge(t *testing.T) {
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
	one(&user, "INSERT INTO users (name) VALUES ('mcp-am') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", user)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	defer pool.Exec(ctx, "DELETE FROM pr_checks WHERE github_repo_id = $1", repoID)
	var uid pgtype.UUID
	uid.Scan(user)
	p, err := store.New(pool).CreateProject(ctx, store.CreateProjectParams{OwnerID: uid, Name: "mcp-am", Key: "MA"})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", p.ID)
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repoID)
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", p.ID, inst, repoID)
	exec("UPDATE board_statuses SET agent_role = 'code' WHERE project_id = $1 AND name = 'To do'", p.ID)
	var task string
	one(&task, `INSERT INTO tasks (project_id, number, status_id, position, title, priority, actionable, blast_radius, touches)
		SELECT $1, 1, id, 'a1', 'Fix login', 'high', true, 'low', '{web/}' FROM board_statuses WHERE project_id = $1 AND name = 'To do' RETURNING id::text`, p.ID)
	exec("UPDATE projects SET next_task_number = 2 WHERE id = $1", p.ID)
	exec(`UPDATE projects SET auto_merge_enabled = true, auto_merge_max_blast = 'low',
		auto_merge_require_approval = true, auto_merge_method = 'squash' WHERE id = $1`, p.ID)

	// the agent's side: the MCP server against the real agent API
	srv := &api.Server{Q: store.New(pool), DB: pool}
	agents := httptest.NewServer(srv.AgentRoutes())
	defer agents.Close()
	req := httptest.NewRequest("POST", "/projects/"+p.ID.String()+"/agent-tokens", strings.NewReader(`{"name":"mcp"}`))
	req.Header.Set("X-User-Id", user)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	srv.Routes().ServeHTTP(rec, req)
	var tok struct{ Token string }
	json.Unmarshal(rec.Body.Bytes(), &tok)
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go serveMCP(sctx, newClient(config{URL: agents.URL, Token: tok.Token}), nil, nil, inR, outW)
	rd := bufio.NewScanner(outR)
	id := 0
	tool := func(name, args string) (string, bool) {
		t.Helper()
		id++
		fmt.Fprintf(inW, `{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n", id, name, args)
		if !rd.Scan() {
			t.Fatal("no reply")
		}
		var m struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		json.Unmarshal(rd.Bytes(), &m)
		if len(m.Result.Content) == 0 {
			t.Fatalf("%s: %s", name, rd.Bytes())
		}
		return m.Result.Content[0].Text, m.Result.IsError
	}

	if txt, isErr := tool("claim_next", `{}`); isErr || !strings.Contains(txt, "ma-1-fix-login") {
		t.Fatalf("claim: %q", txt)
	}
	if txt, isErr := tool("complete", `{"summary":"Fixed","branch":"ma-1-fix-login","pr_url":"https://github.com/evil/app/pull/7"}`); !isErr || !strings.Contains(txt, "isn't a repo of this project") {
		t.Fatalf("complete with another repo's PR: %q", txt)
	}
	if txt, isErr := tool("complete", `{"summary":"Fixed","branch":"ma-1-fix-login","pr_url":"https://github.com/acme/app/pull/7","touched":["web/login.ts"]}`); isErr || !strings.Contains(txt, "MA-1 handed back") {
		t.Fatalf("complete: %q", txt)
	}
	var status string
	one(&status, "SELECT s.name FROM tasks t JOIN board_statuses s ON s.id = t.status_id WHERE t.id = $1", task)
	if status != "Review" {
		t.Fatalf("after complete: %s", status)
	}

	// GitHub's side: webhooks through the syncer
	gh := &mergeGH{review: "CHANGES_REQUESTED", mergeCode: 200}
	ghSrv := httptest.NewServer(http.HandlerFunc(gh.handler))
	defer ghSrv.Close()
	s := syncer.New(pool, &github.Client{API: ghSrv.URL, HTTP: ghSrv.Client(), Tokens: &github.Tokens{GatewayURL: ghSrv.URL, Secret: "x", HTTP: ghSrv.Client()}})
	pr := map[string]any{"number": 7, "title": "MA-1 Fix login", "html_url": "https://github.com/acme/app/pull/7",
		"state": "open", "updated_at": time.Now(), "head": map[string]any{"ref": "ma-1-fix-login"}}
	ev := func(key string, payload map[string]any) {
		t.Helper()
		payload["repository"] = map[string]any{"id": repoID}
		b, _ := json.Marshal(payload)
		if err := s.HandleEvent(ctx, key, b, ""); err != nil { // never fails on a merge outcome
			t.Fatalf("%s: %v", key, err)
		}
	}
	merges := func() int { gh.mu.Lock(); defer gh.mu.Unlock(); return len(gh.merges) }
	audits := func() (n int) {
		t.Helper()
		one(&n, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'pr.auto_merge'", task)
		return n
	}
	result := func() syncer.MergeResult {
		t.Helper()
		rs := s.EvaluateMerge(ctx, repoID, 7)
		if len(rs) != 1 {
			t.Fatalf("merge results: %+v", rs)
		}
		return rs[0]
	}

	ev("pull_request.opened", map[string]any{"pull_request": pr})
	var linked int
	one(&linked, "SELECT count(*) FROM task_pull_requests WHERE task_id = $1 AND github_repo_id = $2 AND number = 7", task, repoID)
	if linked != 1 {
		t.Fatal("PR not linked to the MCP-completed task")
	}
	ev("check_run.completed", map[string]any{"check_run": map[string]any{"name": "tests", "head_sha": "sha1", "status": "completed",
		"conclusion": "success", "started_at": time.Now(), "app": map[string]any{"slug": "github-actions"}, "pull_requests": []map[string]any{{"number": 7}}}})
	if merges() != 0 || audits() != 0 {
		t.Fatalf("merged with changes requested: merges %d, audits %d", merges(), audits())
	}
	if r := result(); r.Merged || r.Err != nil || r.Blocker != "changes requested" {
		t.Fatalf("blocked: %+v", r)
	}

	gh.mu.Lock()
	gh.review = "APPROVED"
	gh.mu.Unlock()
	ev("pull_request_review.submitted", map[string]any{"pull_request": pr, "review": map[string]any{"state": "approved", "user": map[string]any{"login": "alice"}}})
	if merges() != 1 || gh.merges[0]["sha"] != "sha1" || gh.merges[0]["merge_method"] != "squash" || audits() != 1 {
		t.Fatalf("merge: calls %+v, audits %d", gh.merges, audits())
	}

	gh.mu.Lock()
	gh.mergeCode = http.StatusConflict // the head moved: GitHub refuses
	gh.mu.Unlock()
	r := result()
	if r.Merged || r.Blocker != "" || github.Status(r.Err) != http.StatusConflict || !strings.Contains(r.Err.Error(), "Head branch was modified") {
		t.Fatalf("refused merge: %+v", r)
	}
	ev("pull_request_review.submitted", map[string]any{"pull_request": pr, "review": map[string]any{"state": "approved", "user": map[string]any{"login": "alice"}}})
	if merges() != 3 || audits() != 1 {
		t.Fatalf("after 409: merges %d, audits %d", merges(), audits())
	}
}
