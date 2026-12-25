package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

const goodWT = `{"path":"/home/d/repo/.osf/wt/OSF-1","branch":"osf-1-x","head_sha":"0123abc","ahead":2,"behind":1,"dirty":true,"updated_at":"2026-12-25T10:00:00Z"}`

// The heartbeat's worktree field: optional, strict, capped at 2 KB.
func TestParseWorktree(t *testing.T) {
	for _, raw := range []string{"", "null", " null "} {
		if out, msg := parseWorktree(json.RawMessage(raw)); out != nil || msg != "" {
			t.Fatalf("%q: %s %q", raw, out, msg)
		}
	}
	out, msg := parseWorktree(json.RawMessage(goodWT))
	var back worktreeReport
	if msg != "" || json.Unmarshal(out, &back) != nil || back.Branch != "osf-1-x" || back.Ahead != 2 || !back.Dirty {
		t.Fatalf("good: %s %q", out, msg)
	}
	bad := map[string]string{
		"unknown field":    strings.Replace(goodWT, `"dirty"`, `"diff":"+secret","dirty"`, 1),
		"over 2 KB":        strings.Replace(goodWT, `"osf-1-x"`, `"osf-1-x"`+strings.Repeat(" ", 2048), 1),
		"no path":          strings.Replace(goodWT, `"/home/d/repo/.osf/wt/OSF-1"`, `""`, 1),
		"long path":        strings.Replace(goodWT, `/home/d/repo`, strings.Repeat("d", 501), 1),
		"multi-line path":  strings.Replace(goodWT, `/home/d/repo`, `/home\n/repo`, 1),
		"long branch":      strings.Replace(goodWT, `osf-1-x`, strings.Repeat("b", 256), 1),
		"bad sha":          strings.Replace(goodWT, `0123abc`, `xyz`, 1),
		"negative ahead":   strings.Replace(goodWT, `"ahead":2`, `"ahead":-1`, 1),
		"huge behind":      strings.Replace(goodWT, `"behind":1`, `"behind":10000000`, 1),
		"no updated_at":    strings.Replace(goodWT, `,"updated_at":"2026-12-25T10:00:00Z"`, ``, 1),
		"bad updated_at":   strings.Replace(goodWT, `2026-12-25T10:00:00Z`, `yesterday`, 1),
		"not an object":    `"dirty"`,
		"wrong type dirty": strings.Replace(goodWT, `"dirty":true`, `"dirty":"yes"`, 1),
	}
	for name, raw := range bad {
		if out, msg := parseWorktree(json.RawMessage(raw)); out != nil || msg == "" {
			t.Errorf("%s: accepted: %s", name, out)
		}
	}
}

// POST /agent/worktrees validates before it looks anything up.
func TestPostWorktreeValidation(t *testing.T) {
	s := &Server{}
	good := `{"key":"OSF-1","path":"/r/.osf/wt/OSF-1","branch":"osf-1-x","ahead":1,"dirty":false,"reason":"unpushed work, kept"}`
	for name, body := range map[string]string{
		"unknown field": strings.Replace(good, `"dirty"`, `"files":["a.go"],"dirty"`, 1),
		"over 2 KB":     strings.Replace(good, `"OSF-1"`, `"OSF-1"`+strings.Repeat(" ", 2048), 1),
		"no path":       strings.Replace(good, `"/r/.osf/wt/OSF-1"`, `""`, 1),
		"no reason":     strings.Replace(good, `"unpushed work, kept"`, `" "`, 1),
		"long reason":   strings.Replace(good, `unpushed work, kept`, strings.Repeat("r", 201), 1),
		"negative":      strings.Replace(good, `"ahead":1`, `"ahead":-3`, 1),
		"not JSON":      `{`,
	} {
		rec := httptest.NewRecorder()
		s.postWorktree(rec, httptest.NewRequest("POST", "/agent/worktrees", strings.NewReader(body)))
		if rec.Code != 400 {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body.String())
		}
	}
}

// Against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestWorktreeReport
func TestWorktreeReport(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	logToTest(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var alice string
	pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&alice)
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)
	srv := &Server{Q: store.New(pool), DB: pool}
	owner, agentAPI := srv.Routes(), srv.AgentRoutes()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", alice)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		owner.ServeHTTP(rec, req)
		return rec
	}
	var token string
	ag := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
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
	type wtJSON struct {
		Path, Branch string
		Ahead        int
		Dirty        bool
	}
	type board struct {
		Statuses []struct{ ID string }
		Claims   map[string]struct{ Worktree *wtJSON }
		Worktree []struct {
			Key, Path, Branch, Reason string
			Ahead                     int
			Dirty                     bool
		} `json:"worktrees"`
	}

	var proj struct{ ID string }
	must(do("POST", "/projects", `{"name":"Worktrees"}`), 201, "project", &proj)
	P := "/projects/" + proj.ID
	var b board
	must(do("GET", P+"/board", ""), 200, "board", &b)
	var tok struct{ Token string }
	must(do("POST", P+"/agent-tokens", `{"name":"daemon"}`), 201, "token", &tok)
	token = tok.Token
	var x struct{ ID string }
	must(do("POST", P+"/tasks", fmt.Sprintf(`{"title":"t","status_id":"%s","priority":"normal"}`, b.Statuses[2].ID)), 201, "task", &x)
	must(do("PATCH", P+"/tasks/"+x.ID, `{"actionable":true}`), 200, "actionable")
	var cl struct {
		Task struct{ Key string }
	}
	must(ag("POST", "/agent/claim", ""), 200, "claim", &cl)
	hb := "/agent/claims/" + x.ID + "/heartbeat"

	// --- heartbeat: optional field, stored; old daemons keep working
	must(ag("POST", hb, ""), 200, "heartbeat without a body")
	must(ag("POST", hb, `{"note":"reading"}`), 200, "heartbeat without worktree")
	must(do("GET", P+"/board", ""), 200, "board", &b)
	if b.Claims[x.ID].Worktree != nil {
		t.Fatalf("worktree before any report: %+v", b.Claims[x.ID].Worktree)
	}
	must(ag("POST", hb, `{"worktree":`+goodWT+`}`), 200, "heartbeat with worktree")
	must(ag("POST", hb, `{"worktree":`+strings.Replace(goodWT, `"dirty"`, `"patch":"x","dirty"`, 1)+`}`), 400, "unknown worktree field")
	must(ag("POST", hb, `{"worktree":`+strings.Replace(goodWT, `"osf-1-x"`, `"osf-1-x"`+strings.Repeat(" ", 2048), 1)+`}`), 400, "worktree over 2 KB")
	must(ag("POST", hb, `{"note":"testing"}`), 200, "a later heartbeat without it keeps it")
	must(do("GET", P+"/board", ""), 200, "board", &b)
	if w := b.Claims[x.ID].Worktree; w == nil || w.Branch != "osf-1-x" || w.Ahead != 2 || !w.Dirty {
		t.Fatalf("stored worktree: %+v", w)
	}

	// --- orphans: reported once (a repeat refreshes), listed, dropped
	orphan := `{"key":"` + cl.Task.Key + `","path":"/r/.osf/wt/x","branch":"osf-1-x","ahead":1,"dirty":true,"reason":"unpushed work, kept"}`
	must(ag("POST", "/agent/worktrees", orphan), 204, "orphan")
	must(ag("POST", "/agent/worktrees", strings.Replace(orphan, `"ahead":1`, `"ahead":3`, 1)), 204, "orphan again")
	must(ag("POST", "/agent/worktrees", strings.Replace(orphan, cl.Task.Key, "NOPE-1", 1)), 404, "orphan of another project")
	must(ag("POST", "/agent/worktrees", strings.Replace(orphan, `"dirty"`, `"diff":"x","dirty"`, 1)), 400, "orphan with unknown field")
	must(do("GET", P+"/board", ""), 200, "board", &b)
	if len(b.Worktree) != 1 || b.Worktree[0].Key != cl.Task.Key || b.Worktree[0].Ahead != 3 || !b.Worktree[0].Dirty {
		t.Fatalf("board orphans: %+v", b.Worktree)
	}
	var mine struct{ Worktrees []struct{ Key, Path string } }
	must(ag("GET", "/agent/worktrees", ""), 200, "own orphans", &mine)
	if len(mine.Worktrees) != 1 || mine.Worktrees[0].Path != "/r/.osf/wt/x" {
		t.Fatalf("own orphans: %+v", mine.Worktrees)
	}
	must(ag("DELETE", "/agent/worktrees/"+cl.Task.Key, ""), 204, "drop orphan")
	must(ag("DELETE", "/agent/worktrees/"+cl.Task.Key, ""), 204, "drop again")
	must(do("GET", P+"/board", ""), 200, "board", &b)
	if len(b.Worktree) != 0 {
		t.Fatalf("orphan after drop: %+v", b.Worktree)
	}

	// --- cleared with the claim; a new claim by the same token adopts its orphan
	must(ag("POST", "/agent/claims/"+x.ID+"/release", `{"reason":"failed","note":"x"}`), 204, "release")
	must(ag("POST", "/agent/worktrees", orphan), 204, "orphan after the failure")
	var n int
	pool.QueryRow(ctx, "SELECT count(*) FROM task_claims WHERE task_id = $1", x.ID).Scan(&n)
	if n != 0 {
		t.Fatal("claim (and its worktree) not cleared")
	}
	must(do("PATCH", P+"/tasks/"+x.ID, `{"actionable":true}`), 200, "actionable again")
	pool.Exec(ctx, "UPDATE tasks SET status_id = $1 WHERE id = $2", b.Statuses[2].ID, x.ID)
	must(ag("POST", "/agent/claim", ""), 200, "claim again")
	must(do("GET", P+"/board", ""), 200, "board", &b)
	if len(b.Worktree) != 0 || b.Claims[x.ID].Worktree != nil {
		t.Fatalf("after reclaim: orphans %+v, worktree %+v", b.Worktree, b.Claims[x.ID].Worktree)
	}
}
