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

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestUserCode(t *testing.T) {
	for range 200 {
		c := newUserCode()
		if len(c) != 8 || strings.ContainsAny(c, "01OI") || strings.ToUpper(c) != c {
			t.Fatalf("bad code %q", c)
		}
	}
	if normCode(" abcd-efgh ") != "ABCDEFGH" {
		t.Fatal(normCode(" abcd-efgh "))
	}
}

// Browser-approved login against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestAgentLogin
func TestAgentLogin(t *testing.T) {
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
	var alice, mallory string
	for _, u := range []*string{&alice, &mallory} {
		pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('login') RETURNING id::text").Scan(u)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	srv := &Server{Q: store.New(pool), DB: pool}
	user, agent := srv.Routes(), srv.AgentRoutes()
	call := func(as, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		rec := httptest.NewRecorder()
		if as == "agent" {
			agent.ServeHTTP(rec, req)
		} else {
			req.Header.Set("X-User-Id", as)
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			user.ServeHTTP(rec, req)
		}
		return rec
	}
	must := func(rec *httptest.ResponseRecorder, code int, what string, out ...any) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %q, want %d", what, rec.Code, rec.Body.String(), code)
		}
		if len(out) > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), out[0]); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
	}
	var proj struct{ ID, Key string }
	must(call(alice, "POST", "/projects", `{"name":"Login flow"}`), 201, "project", &proj)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", proj.ID)

	type start struct {
		DeviceCode string `json:"device_code"`
		UserCode   string `json:"user_code"`
		Path       string `json:"verification_path"`
		Interval   int
		ExpiresIn  int `json:"expires_in"`
	}
	begin := func() start {
		var st start
		must(call("agent", "POST", "/agent/login", `{"client":{"osf":"0.3.0","host":"test-box"}}`), 201, "start", &st)
		return st
	}
	poll := func(device string) *httptest.ResponseRecorder {
		return call("agent", "POST", "/agent/login/poll", `{"device_code":"`+device+`"}`)
	}
	// polls in a test come faster than the interval: pretend the last was long ago
	// only this test's rows: the dev DB is shared with tests running in parallel
	mine := func(c string) string { return strings.ReplaceAll(c, "-", "") }
	rewind := func(c string) {
		pool.Exec(ctx, "UPDATE agent_logins SET polled_at = now() - interval '1 minute' WHERE user_code = $1", mine(c))
	}

	// ---- happy path
	st := begin()
	if st.Interval != 5 || st.ExpiresIn < 590 || !strings.HasPrefix(st.Path, "/connect?code=") || len(st.UserCode) != 9 {
		t.Fatalf("start: %+v", st)
	}
	must(poll(st.DeviceCode), 428, "pending")
	must(poll(st.DeviceCode), 429, "slow_down")
	var info struct {
		Client struct{ Host, OSF string }
	}
	must(call(alice, "GET", "/agent-logins/"+strings.ToLower(st.UserCode), ""), 200, "page info (typed code)", &info)
	if info.Client.Host != "test-box" {
		t.Fatalf("client: %+v", info)
	}
	must(call(mallory, "POST", "/agent-logins/"+st.UserCode+"/approve", `{"project_id":"`+proj.ID+`","name":"x"}`), 404, "approve for someone else's project")
	must(call(alice, "POST", "/agent-logins/"+st.UserCode+"/approve", `{"project_id":"`+proj.ID+`","name":""}`), 400, "empty name")
	must(call(alice, "POST", "/agent-logins/"+st.UserCode+"/approve", `{"project_id":"`+proj.ID+`","name":"test-box"}`), 204, "approve")
	must(call(alice, "POST", "/agent-logins/"+st.UserCode+"/approve", `{"project_id":"`+proj.ID+`","name":"again"}`), 404, "approve twice")
	must(call(alice, "GET", "/agent-logins/"+st.UserCode, ""), 404, "decided login no longer shown")
	rewind(st.UserCode)
	var got struct {
		Token   string
		Project struct{ ID, Key string }
	}
	must(poll(st.DeviceCode), 200, "token", &got)
	if !strings.HasPrefix(got.Token, "osf_") || got.Project.ID != proj.ID {
		t.Fatalf("token answer: %+v", got)
	}
	must(poll(st.DeviceCode), 410, "token only once")

	// the token works, belongs to alice, and the record never holds it
	req := httptest.NewRequest("POST", "/agent/claim", nil)
	req.Header.Set("Authorization", "Bearer "+got.Token)
	rec := httptest.NewRecorder()
	agent.ServeHTTP(rec, req)
	if rec.Code != 204 && rec.Code != 409 { // empty board: nothing ready (or no active column)
		t.Fatalf("claim with new token: %d %s", rec.Code, rec.Body.String())
	}
	var owner string
	pool.QueryRow(ctx, "SELECT user_id::text FROM agent_tokens WHERE project_id = $1 AND name = 'test-box'", proj.ID).Scan(&owner)
	if owner != alice {
		t.Fatalf("token owner %q, want alice", owner)
	}
	var actions []string
	rows, _ := pool.Query(ctx, "SELECT action || ':' || detail::text FROM audit_events WHERE project_id = $1 AND action LIKE 'token.%' ORDER BY id", proj.ID)
	for rows.Next() {
		var a string
		rows.Scan(&a)
		actions = append(actions, a)
		if strings.Contains(a, got.Token) || strings.Contains(a, st.DeviceCode) {
			t.Fatal("secret in the audit trail")
		}
	}
	if len(actions) != 2 || !strings.HasPrefix(actions[0], "token.approve_login") || !strings.Contains(actions[1], `"via": "browser"`) {
		t.Fatalf("audit: %v", actions)
	}

	// ---- deny
	st = begin()
	must(call(mallory, "POST", "/agent-logins/"+st.UserCode+"/deny", ""), 204, "deny")
	must(poll(st.DeviceCode), 403, "denied")
	must(poll(st.DeviceCode), 410, "denied answered once")

	// ---- expiry
	st = begin()
	pool.Exec(ctx, "UPDATE agent_logins SET expires_at = now() - interval '1 second' WHERE user_code = $1", mine(st.UserCode))
	must(poll(st.DeviceCode), 410, "expired")
	must(call(alice, "GET", "/agent-logins/"+st.UserCode, ""), 404, "expired not shown")
	must(call(alice, "POST", "/agent-logins/"+st.UserCode+"/approve", `{"project_id":"`+proj.ID+`","name":"late"}`), 404, "approve expired")

	// ---- approver removed from the project before the poll: no token
	var bobProj struct{ ID string }
	must(call(mallory, "POST", "/projects", `{"name":"Login flow 2"}`), 201, "mallory project", &bobProj)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", bobProj.ID)
	must(call(mallory, "POST", "/projects/"+bobProj.ID+"/members", `{"login":"nobody-here"}`), 422, "unknown login")
	st = begin()
	pool.Exec(ctx, "INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", bobProj.ID, alice)
	must(call(alice, "POST", "/agent-logins/"+st.UserCode+"/approve", `{"project_id":"`+bobProj.ID+`","name":"x"}`), 204, "approve as member")
	pool.Exec(ctx, "DELETE FROM project_members WHERE project_id = $1 AND user_id = $2", bobProj.ID, alice)
	must(poll(st.DeviceCode), 403, "no longer a member")

	// ---- repo → suggested project (ADR-Q07): only the approver's, any case
	n := time.Now().UnixNano()
	repoName := fmt.Sprintf("acme/app%d", n)
	pool.Exec(ctx, "INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'Organization')", n)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", n)
	if _, err := pool.Exec(ctx, "INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $1, $2, false)", n, strings.ToUpper(repoName)); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $2)", proj.ID, n); err != nil {
		t.Fatal(err)
	}
	must(call("agent", "POST", "/agent/login", `{"client":{"repo":"`+repoName+`"}}`), 201, "start with repo", &st)
	var sug struct {
		Suggested *string `json:"suggested_project_id"`
		Client    struct{ Repo string }
	}
	must(call(alice, "GET", "/agent-logins/"+st.UserCode, ""), 200, "suggestion", &sug)
	if sug.Suggested == nil || *sug.Suggested != proj.ID || sug.Client.Repo != repoName {
		t.Fatalf("suggestion for alice: %+v", sug)
	}
	sug.Suggested = nil
	must(call(mallory, "GET", "/agent-logins/"+st.UserCode, ""), 200, "no suggestion", &sug)
	if sug.Suggested != nil {
		t.Fatalf("mallory was suggested alice's project: %v", *sug.Suggested)
	}
	must(call("agent", "POST", "/agent/login", `{"client":{"repo":"not a repo"}}`), 400, "bad repo")

	// ---- garbage and the reaper
	must(poll("nope"), 410, "unknown device code")
	must(call("agent", "POST", "/agent/login", `{"client":{"host":"a\nb"}}`), 400, "multi-line client")
	st = begin()
	pool.Exec(ctx, "UPDATE agent_logins SET expires_at = now() - interval '2 minutes' WHERE user_code = $1", mine(st.UserCode))
	if err := srv.Q.DeleteExpiredAgentLogins(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	pool.QueryRow(ctx, "SELECT count(*) FROM agent_logins WHERE user_code = $1", mine(st.UserCode)).Scan(&left)
	if left != 0 {
		t.Fatal("expired login not reaped")
	}
}
