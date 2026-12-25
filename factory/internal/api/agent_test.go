package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Agent queue against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestAgentFlow
func TestAgentFlow(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	logToTest(t) // a 500's real error lands next to the failure (OSF-100)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	srv := &Server{Q: store.New(pool), DB: pool}
	owner, agentAPI := srv.Routes(), srv.AgentRoutes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		owner.ServeHTTP(rec, req)
		return rec
	}
	ag := func(token, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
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
	type task struct {
		ID, Title  string
		Number     int
		StatusID   string `json:"status_id"`
		Actionable *bool
	}

	var proj struct{ ID string }
	must(do(alice, "POST", "/projects", `{"name":"Agents"}`), 201, "project", &proj)
	P := "/projects/" + proj.ID
	var b struct {
		Statuses []struct{ ID, Name string }
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board", &b)
	inProgress, review := b.Statuses[3].ID, b.Statuses[4].ID
	ready := b.Statuses[2]          // seeded Ready for agents, agent_role code
	var backlog struct{ ID string } // status.create and status.update for the audit checks below
	must(do(alice, "POST", P+"/statuses", `{"name":"Backlog","category":"todo"}`), 201, "backlog col", &backlog)
	must(do(alice, "PATCH", P+"/statuses/"+backlog.ID, `{"name":"Later"}`), 200, "rename backlog")

	// --- tokens: owner-only, shown once, hash never listed
	var tok, tok2 struct{ ID, Token string }
	must(do(alice, "POST", P+"/agent-tokens", `{"name":" "}`), 400, "blank token name")
	must(do(bob, "POST", P+"/agent-tokens", `{"name":"x"}`), 404, "token in foreign project")
	must(do(alice, "POST", P+"/agent-tokens", `{"name":"claude-1"}`), 201, "token", &tok)
	must(do(alice, "POST", P+"/agent-tokens", `{"name":"claude-2"}`), 201, "token 2", &tok2)
	if !strings.HasPrefix(tok.Token, "osf_") {
		t.Fatalf("token: %q", tok.Token)
	}
	list := do(alice, "GET", P+"/agent-tokens", "")
	must(list, 200, "list tokens")
	if strings.Contains(list.Body.String(), tok.Token) || strings.Contains(list.Body.String(), "hash") {
		t.Fatal("token list leaks the secret")
	}
	must(do(bob, "GET", P+"/agent-tokens", ""), 404, "bob lists tokens")
	must(do(bob, "DELETE", P+"/agent-tokens/"+tok.ID, ""), 404, "bob revokes")

	// --- agent surface: token required, owner routes unreachable
	must(ag("", "POST", "/agent/claim", ""), 401, "no token")
	must(ag("osf_nope", "POST", "/agent/claim", ""), 401, "bad token")
	must(ag(tok.Token, "GET", P+"/board", ""), 404, "owner route on agent mux")
	req := httptest.NewRequest("POST", "/agent/claim", nil)
	req.Header.Set("X-User-Id", alice) // a session header means nothing here
	rec := httptest.NewRecorder()
	agentAPI.ServeHTTP(rec, req)
	must(rec, 401, "X-User-Id on agent mux")
	must(ag(tok.Token, "POST", "/agent/claim", ""), 204, "nothing ready yet")

	// --- 10 ready tasks; 10 agents claim at once → 10 distinct tasks in rank order
	ids := make([]string, 10)
	for i := range ids {
		var x task
		must(do(alice, "POST", P+"/tasks", fmt.Sprintf(`{"title":"t%d","status_id":"%s","priority":"normal"}`, i, ready.ID)), 201, "task", &x)
		must(do(alice, "PATCH", P+"/tasks/"+x.ID, `{"actionable":true}`), 200, "actionable")
		ids[i] = x.ID
	}
	type claimResp struct {
		Task struct {
			ID, Key, Source string
		}
		Branch     string
		LeaseUntil string `json:"lease_until"`
	}
	got := make([]claimResp, 10)
	var wg sync.WaitGroup
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := ag(tok.Token, "POST", "/agent/claim", "")
			if r.Code != 200 {
				t.Errorf("claim %d: %d %s", i, r.Code, r.Body.String())
				return
			}
			json.Unmarshal(r.Body.Bytes(), &got[i])
		}()
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	seen := map[string]bool{}
	for _, c := range got {
		if seen[c.Task.ID] || c.LeaseUntil == "" || c.Task.Source != "board" || !strings.HasPrefix(c.Branch, strings.ToLower(c.Task.Key)+"-t") {
			t.Fatalf("claims: %+v", got)
		}
		seen[c.Task.ID] = true
	}
	rows, _ := pool.Query(ctx, "SELECT task_id::text FROM audit_events WHERE project_id = $1 AND action = 'agent.claim' ORDER BY id", proj.ID)
	var order []string
	for rows.Next() {
		var id string
		rows.Scan(&id)
		order = append(order, id)
	}
	boardOrder := slices.Clone(ids)
	slices.Reverse(boardOrder) // new tasks go on top
	if !slices.Equal(order, boardOrder) {
		t.Fatalf("claim order %v, want board order %v", order, boardOrder)
	}
	must(ag(tok.Token, "POST", "/agent/claim", ""), 204, "queue empty")
	var cur task
	must(do(alice, "GET", P+"/tasks/1", ""), 200, "claimed task", &cur)
	if cur.StatusID != inProgress {
		t.Fatalf("claimed task not in progress: %+v", cur)
	}
	var bc struct {
		Claims map[string]struct{ Agent string }
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board claims", &bc)
	if len(bc.Claims) != 10 || bc.Claims[ids[0]].Agent != "claude-1" {
		t.Fatalf("board claims: %+v", bc.Claims)
	}

	// --- GET /agent/claims: the caller's own, live ones, with ticket keys
	var mine struct {
		Claims []struct {
			TaskID string `json:"task_id"`
			Key    string
		}
	}
	must(ag("", "GET", "/agent/claims", ""), 401, "claims without a token")
	must(ag(tok.Token, "GET", "/agent/claims", ""), 200, "own claims", &mine)
	if len(mine.Claims) != 10 || !strings.HasPrefix(mine.Claims[0].Key, "AGE-") {
		t.Fatalf("own claims: %+v", mine.Claims)
	}
	pool.Exec(ctx, "UPDATE task_claims SET lease_until = now() - interval '1 minute' WHERE task_id = $1", ids[9])
	must(ag(tok.Token, "GET", "/agent/claims", ""), 200, "claims after one expired", &mine)
	if len(mine.Claims) != 9 || slices.ContainsFunc(mine.Claims, func(c struct {
		TaskID string `json:"task_id"`
		Key    string
	}) bool {
		return c.TaskID == ids[9]
	}) {
		t.Fatalf("an expired claim is listed: %+v", mine.Claims)
	}
	pool.Exec(ctx, "UPDATE task_claims SET lease_until = now() + interval '30 minutes' WHERE task_id = $1", ids[9])
	rec = ag(tok2.Token, "GET", "/agent/claims", "")
	must(rec, 200, "another token's claims")
	if strings.TrimSpace(rec.Body.String()) != `{"claims":[]}` {
		t.Fatalf("another token sees claims: %s", rec.Body.String())
	}

	// --- heartbeat: holder only; progress notes, audited at most once a minute
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/heartbeat", ""), 200, "heartbeat")
	must(ag(tok2.Token, "POST", "/agent/claims/"+ids[0]+"/heartbeat", `{"note":"hijack"}`), 410, "other agent's heartbeat")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/heartbeat", `{"note":" "}`), 400, "blank note")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/heartbeat", `{"note":"reading the code"}`), 200, "note")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/heartbeat", `{"note":"writing tests"}`), 200, "note within a minute")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/heartbeat", ""), 200, "plain heartbeat keeps the note")
	var bn struct {
		Claims map[string]struct{ Note string }
	}
	must(do(alice, "GET", P+"/board", ""), 200, "board note", &bn)
	var progress int
	pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'agent.progress'", ids[0]).Scan(&progress)
	if bn.Claims[ids[0]].Note != "writing tests" || progress != 1 {
		t.Fatalf("note %q, progress audited %d times", bn.Claims[ids[0]].Note, progress)
	}

	// --- complete → next active column (Review); validation first
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/complete", `{"summary":""}`), 400, "empty summary")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/complete", `{"summary":"x","pr_url":"http://evil"}`), 400, "non-https pr")
	must(ag(tok2.Token, "POST", "/agent/claims/"+ids[0]+"/complete", `{"summary":"x"}`), 410, "complete someone else's")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/complete", `{"summary":"x","commits":["not-a-sha"]}`), 400, "bad commit")
	for name, u := range map[string]string{
		"bad kind":           `[{"kind":"free"}]`,
		"negative tokens":    `[{"kind":"tokens","input_tokens":-1}]`,
		"$ with kind tokens": `[{"kind":"tokens","cost_usd":0}]`,
		"cost without $":     `[{"kind":"cost"}]`,
		"multi-line model":   `[{"kind":"not_metered","model":"a\nb"}]`,
		"over 20":            "[" + strings.Repeat(`{"kind":"not_metered"},`, 20) + `{"kind":"not_metered"}]`,
	} {
		must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/complete", `{"summary":"x","usage":`+u+`}`), 400, "usage: "+name)
	}
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/complete", `{"summary":"Fixed it","branch":"osf-1","pr_url":"https://github.com/o/r/pull/1",
		"commits":["abc1234"],"checks":["go test ./...: pass"],"usage":[{"attempt":1,"agent":"claude","kind":"not_metered","duration_ms":5},
		{"attempt":2,"agent":"claude","model":"claude-sonnet-5-5","kind":"cost","cost_usd":0.42,"input_tokens":120000,"output_tokens":8000,"num_turns":14}]}`), 204, "complete")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[0]+"/heartbeat", ""), 410, "heartbeat after complete")
	var withEvents struct {
		StatusID string `json:"status_id"`
		Events   []struct {
			Kind, Agent string
			Detail      map[string]any
		} `json:"agent_events"`
	}
	must(do(alice, "GET", P+"/tasks/1", ""), 200, "completed task", &withEvents)
	if withEvents.StatusID != review || len(withEvents.Events) != 3 || withEvents.Events[0].Kind != "complete" ||
		withEvents.Events[0].Detail["pr_url"] != "https://github.com/o/r/pull/1" || !strings.HasPrefix(withEvents.Events[0].Agent, "claude-1 · ") ||
		fmt.Sprint(withEvents.Events[0].Detail["usage"]) != "[map[agent:claude attempt:1 cache_read_tokens:0 cache_write_tokens:0 duration_ms:5 input_tokens:0 kind:not_metered num_turns:0 output_tokens:0] "+
			"map[agent:claude attempt:2 cache_read_tokens:0 cache_write_tokens:0 cost_usd:0.42 duration_ms:0 input_tokens:120000 kind:cost model:claude-sonnet-5-5 num_turns:14 output_tokens:8000]]" {
		t.Fatalf("after complete: %+v", withEvents)
	}

	// --- release → back to Ready, marked not actionable, held
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[1]+"/release", `{"reason":"meh"}`), 400, "bad reason")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[1]+"/release", `{"reason":"failed","usage":[{"kind":"tokens","cost_usd":1}]}`), 400, "release: bad usage")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[1]+"/release", `{"reason":"failed","run":{"started_at":"2026-12-25T10:00:00Z","outcome":"meh"}}`), 400, "release: bad run")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[1]+"/release", `{"reason":"needs_info","note":"Which page?","usage":[{"attempt":1,"agent":"opencode","kind":"tokens","input_tokens":7}],
		"run":{"started_at":"2026-12-25T10:00:00Z","duration_ms":60000,"attempts":1,"outcome":"needs_info"}}`), 204, "release")
	var relRun string
	pool.QueryRow(ctx, "SELECT detail->'run'->>'duration_ms' FROM audit_events WHERE task_id = $1 AND action = 'agent.release'", ids[1]).Scan(&relRun)
	if relRun != "60000" {
		t.Fatalf("release run stored: %q", relRun)
	}
	var relUsage string
	pool.QueryRow(ctx, "SELECT detail->'usage'->0->>'input_tokens' FROM audit_events WHERE task_id = $1 AND action = 'agent.release'", ids[1]).Scan(&relUsage)
	if relUsage != "7" {
		t.Fatalf("release usage stored: %q", relUsage)
	}
	must(do(alice, "GET", P+"/tasks/2", ""), 200, "released task", &cur)
	if cur.StatusID != ready.ID || cur.Actionable == nil || *cur.Actionable {
		t.Fatalf("after release: %+v", cur)
	}
	must(ag(tok.Token, "POST", "/agent/claim", ""), 204, "released task not handed out again")

	// --- release blocked: names its blockers → edges, stays actionable, freed when they're done
	rel := func(i int, body string) *httptest.ResponseRecorder {
		return ag(tok.Token, "POST", "/agent/claims/"+ids[i]+"/release", body)
	}
	must(rel(4, `{"reason":"blocked","note":"needs t1"}`), 400, "blocked without blockers")
	must(rel(4, `{"reason":"failed","blockers":["AGE-2"]}`), 400, "blockers with failed")
	must(rel(4, `{"reason":"needs_info","blockers":["AGE-2"]}`), 400, "blockers with needs_info")
	must(rel(4, `{"reason":"blocked","blockers":["AGE-99"]}`), 400, "unknown blocker")
	must(rel(4, `{"reason":"blocked","blockers":["5"]}`), 400, "own key as blocker")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[4]+"/heartbeat", ""), 200, "claim kept after rejected releases")
	must(rel(4, `{"reason":"blocked","note":"needs t1","blockers":["AGE-2"]}`), 204, "release blocked")
	var src string
	pool.QueryRow(ctx, "SELECT source FROM task_dependencies WHERE task_id = $1 AND blocker_id = $2", ids[4], ids[1]).Scan(&src)
	must(do(alice, "GET", P+"/tasks/5", ""), 200, "blocked task", &cur)
	if src != "agent" || cur.StatusID != ready.ID || cur.Actionable == nil || !*cur.Actionable {
		t.Fatalf("after release blocked: edge source %q, task %+v", src, cur)
	}
	var held struct {
		Tasks []struct {
			ID      string
			Reasons []string
		}
	}
	must(do(alice, "GET", P+"/ready", ""), 200, "ready with blocked", &held)
	if !slices.ContainsFunc(held.Tasks, func(e struct {
		ID      string
		Reasons []string
	}) bool {
		return e.ID == ids[4] && slices.Contains(e.Reasons, "blocked")
	}) {
		t.Fatalf("blocked task not held as blocked: %+v", held.Tasks)
	}
	must(ag(tok.Token, "POST", "/agent/claim", ""), 204, "blocked task not handed out")
	if _, err := pool.Exec(ctx, `UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $2 AND category = 'done' LIMIT 1)
		WHERE id = $1`, ids[1], proj.ID); err != nil {
		t.Fatal(err)
	}
	var back struct{ Task struct{ ID string } }
	must(ag(tok.Token, "POST", "/agent/claim", ""), 200, "blocker done → task handed out", &back)
	if back.Task.ID != ids[4] {
		t.Fatalf("claimed %s, want the unblocked task %s", back.Task.ID, ids[4])
	}
	// only blocker already done → nothing would hold it: not actionable
	must(rel(5, `{"reason":"blocked","blockers":["AGE-2"]}`), 204, "release blocked on a done task")
	must(do(alice, "GET", P+"/tasks/6", ""), 200, "blocked on done", &cur)
	if cur.Actionable == nil || *cur.Actionable {
		t.Fatalf("blocked on a done task stays actionable: %+v", cur)
	}
	// cycle: t8 already waits on t7, so t7 ← t8 is dropped and counted
	must(do(alice, "PUT", P+"/tasks/"+ids[7]+"/blockers/"+ids[6], ""), 204, "t8 blocked by t7")
	must(rel(6, `{"reason":"blocked","blockers":["AGE-8"]}`), 204, "release blocked with a cycle")
	var edges int
	var detail string
	pool.QueryRow(ctx, "SELECT count(*) FROM task_dependencies WHERE task_id = $1", ids[6]).Scan(&edges)
	pool.QueryRow(ctx, "SELECT detail->>'skipped_blockers' || ' ' || (detail->'blockers')::text FROM audit_events WHERE task_id = $1 AND action = 'agent.release'", ids[6]).Scan(&detail)
	must(do(alice, "GET", P+"/tasks/7", ""), 200, "cycle release", &cur)
	if edges != 0 || detail != `1 ["AGE-8"]` || cur.Actionable == nil || *cur.Actionable {
		t.Fatalf("cycle release: %d edges, audit %q, task %+v", edges, detail, cur)
	}

	// --- a person moves a claimed task → claim dropped
	must(do(alice, "POST", P+"/tasks/"+ids[2]+"/move", `{"status_id":"`+ready.ID+`"}`), 200, "person moves claimed task")
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[2]+"/heartbeat", ""), 410, "heartbeat after move")
	must(ag(tok.Token, "POST", "/agent/claim", ""), 200, "moved-back task is claimable again")

	// --- expiry: lease ran out → reaper hands it back
	pool.Exec(ctx, "UPDATE task_claims SET lease_until = now() - interval '1 minute' WHERE task_id = $1", ids[3])
	must(ag(tok.Token, "POST", "/agent/claims/"+ids[3]+"/heartbeat", ""), 410, "heartbeat after expiry")
	if err := srv.ReapOnce(ctx); err != nil {
		t.Fatal(err)
	}
	must(do(alice, "GET", P+"/tasks/4", ""), 200, "expired task", &cur)
	if cur.StatusID != ready.ID {
		t.Fatalf("expired task not handed back: %+v", cur)
	}

	// --- revoke: token dead, its claims handed back by the reaper
	must(do(alice, "DELETE", P+"/agent-tokens/"+tok.ID, ""), 204, "revoke")
	must(do(alice, "DELETE", P+"/agent-tokens/"+tok.ID, ""), 204, "revoke again")
	must(ag(tok.Token, "POST", "/agent/claim", ""), 401, "revoked token")
	if err := srv.ReapOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	pool.QueryRow(ctx, "SELECT count(*) FROM task_claims WHERE project_id = $1", proj.ID).Scan(&left)
	if left != 0 {
		t.Fatalf("%d claims left after revoke", left)
	}
	must(ag(tok2.Token, "POST", "/agent/claim", ""), 200, "second agent picks up handed-back work")

	// --- follow-ups: land untriaged in the first todo column, never in the queue
	must(ag(tok2.Token, "POST", "/agent/tasks", `{"title":"  "}`), 400, "blank follow-up")
	must(ag(tok2.Token, "POST", "/agent/tasks", `{"title":"x","priority":"urgent"}`), 400, "agent can't set priority")
	must(ag(tok2.Token, "POST", "/agent/tasks", `{"title":"x","from":"00000000-0000-0000-0000-000000000001"}`), 400, "from outside project")
	must(ag(tok.Token, "POST", "/agent/tasks", `{"title":"x"}`), 401, "revoked token files")
	var filed struct{ ID, Key string }
	must(ag(tok2.Token, "POST", "/agent/tasks", `{"title":"Add retry to webhook","description":"Seen while on t0","from":"`+ids[0]+`"}`), 201, "file", &filed)
	var ft struct {
		task
		Priority string
		Agent    []struct{ Kind, Agent string } `json:"agent_events"`
	}
	must(do(alice, "GET", P+"/tasks/"+filed.Key, ""), 200, "filed task", &ft)
	if ft.StatusID != b.Statuses[0].ID || ft.Priority != "none" || ft.Actionable != nil || len(ft.Agent) != 1 || ft.Agent[0].Kind != "file" || !strings.HasPrefix(ft.Agent[0].Agent, "claude-2 · ") {
		t.Fatalf("filed task: %+v", ft)
	}
	var q struct {
		Tasks []struct{ ID string }
	}
	must(do(alice, "GET", P+"/ready", ""), 200, "ready", &q)
	for _, e := range q.Tasks {
		if e.ID == filed.ID {
			t.Fatal("unjudged follow-up is in the ready queue")
		}
	}
	pool.Exec(ctx, `INSERT INTO audit_events (project_id, task_id, actor_kind, actor_id, actor_name, action)
		SELECT $1, $2, 'agent', $3, 'claude-2', 'agent.file' FROM generate_series(1, $4)`, proj.ID, filed.ID, tok2.ID, 19)
	capped := ag(tok2.Token, "POST", "/agent/tasks", `{"title":"one too many"}`)
	must(capped, 429, "per-token cap, default 20")
	if ra, _ := strconv.Atoi(capped.Header().Get("Retry-After")); ra < 86000 || ra > 86401 || !strings.Contains(capped.Body.String(), "try again after ") {
		t.Fatalf("cap 429 without a reset time: Retry-After %q, %q", capped.Header().Get("Retry-After"), capped.Body.String())
	}
	// filing caps (ADR-Q06): owner tunes them; the project cap bounds all tokens together
	must(do(bob, "PUT", P+"/filing-caps", `{"per_token":21,"per_project":21}`), 404, "filing caps, not owner")
	must(do(alice, "PUT", P+"/filing-caps", `{"per_token":30,"per_project":21,"x":1}`), 400, "filing caps, unknown field")
	must(do(alice, "PUT", P+"/filing-caps", `{"per_token":30,"per_project":29}`), 400, "filing caps, per_token > per_project")
	must(do(alice, "PUT", P+"/filing-caps", `{"per_token":0,"per_project":21}`), 400, "filing caps, zero")
	must(do(alice, "PUT", P+"/filing-caps", `{"per_token":21,"per_project":2001}`), 400, "filing caps, over 2000")
	var fc struct {
		PerToken   int `json:"filing_per_token"`
		PerProject int `json:"filing_per_project"`
	}
	must(do(alice, "PUT", P+"/filing-caps", `{"per_token":21,"per_project":21}`), 200, "filing caps raised", &fc)
	if fc.PerToken != 21 || fc.PerProject != 21 {
		t.Fatalf("filing caps: %+v", fc)
	}
	must(ag(tok2.Token, "POST", "/agent/tasks", `{"title":"room after the raise"}`), 201, "file under raised cap")
	var tok3 struct{ ID, Token string }
	must(do(alice, "POST", P+"/agent-tokens", `{"name":"claude-3"}`), 201, "token 3", &tok3)
	if rec := ag(tok3.Token, "POST", "/agent/tasks", `{"title":"fresh token"}`); rec.Code != 429 || !strings.Contains(rec.Body.String(), "project's agents filed 21") {
		t.Fatalf("project cap: %d %q", rec.Code, rec.Body.String())
	}
	var fcEvents int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE project_id = $1 AND action = 'project.filing_caps' AND (detail->'old'->>'per_token')::int = 20", proj.ID).Scan(&fcEvents); err != nil || fcEvents != 1 {
		t.Fatalf("filing caps audit: %d %v", fcEvents, err)
	}

	// --- refine role: vague ticket → refiner → code column, actionable, spec in the code claim
	must(ag(tok2.Token, "POST", "/agent/claim?role=review", ""), 400, "bad role")
	must(ag(tok2.Token, "POST", "/agent/claim?role=refine", ""), 204, "seeded Refine column empty")
	refineCol := b.Statuses[1] // seeded Refine, agent_role refine
	var vague, vague2 task
	// new tasks go on top: Slow, created last, is first in the column
	must(do(alice, "POST", P+"/tasks", `{"title":"Ugly","status_id":"`+refineCol.ID+`"}`), 201, "vague2", &vague2)
	must(do(alice, "POST", P+"/tasks", `{"title":"Slow","status_id":"`+refineCol.ID+`"}`), 201, "vague", &vague)
	var rc claimResp
	must(ag(tok2.Token, "POST", "/agent/claim?role=refine", ""), 200, "refine claim", &rc)
	if rc.Task.ID != vague.ID {
		t.Fatalf("refine claim got %s, want the unprioritised, unjudged %s", rc.Task.ID, vague.ID)
	}
	must(do(alice, "GET", P+"/tasks/"+rc.Task.Key, ""), 200, "refining task", &cur)
	if cur.StatusID != refineCol.ID {
		t.Fatal("a refine claim moved the task")
	}
	must(ag(tok2.Token, "POST", "/agent/claims/"+vague.ID+"/complete", `{"summary":"x"}`), 400, "refine needs blast_radius")
	must(ag(tok2.Token, "POST", "/agent/claims/"+vague.ID+"/complete", `{"summary":"x","blast_radius":"low","touches":["../etc"]}`), 400, "touches escape")
	must(ag(tok2.Token, "POST", "/agent/claims/"+vague.ID+"/complete", `{"summary":"x","blast_radius":"low","blockers":["NOPE-1"]}`), 400, "unknown blocker")
	// triage's open guesses on actionable, priority and blockers are the refiner's to settle; a tag stays open
	open := `[{"kind":"actionable","value":"false","p":0.6,"state":"open"},{"kind":"priority","value":"high","p":0.5,"state":"open"},
		{"kind":"dependency","value":"AGE-1","p":0.75,"state":"open"},{"kind":"tag","value":"bug","p":0.6,"state":"open"},
		{"kind":"actionable","value":"true","p":0.9,"state":"accepted"}]`
	if _, err := pool.Exec(ctx, `INSERT INTO triage_runs (project_id, task_id, model, request, response, applied, suggested)
		VALUES ($1, $2, 'm', '{}', '{}', '[]', $3)`, proj.ID, vague.ID, open); err != nil {
		t.Fatal(err)
	}
	must(ag(tok2.Token, "POST", "/agent/claims/"+vague.ID+"/complete", `{"summary":"Spec: cache the board query. Done when p95 < 200ms.","blast_radius":"low","touches":["factory/internal/api/board.go"]}`), 204, "refine done")
	var states []string
	pool.QueryRow(ctx, `SELECT array_agg(e->>'kind' || ':' || (e->>'state')) FROM triage_runs r, jsonb_array_elements(r.suggested) e WHERE r.task_id = $1`, vague.ID).Scan(&states)
	if want := []string{"actionable:superseded", "priority:superseded", "dependency:superseded", "tag:open", "actionable:accepted"}; !slices.Equal(states, want) {
		t.Fatalf("suggestions after refine: %v, want %v", states, want)
	}
	must(do(alice, "GET", P+"/tasks/"+rc.Task.Key, ""), 200, "refined task", &cur)
	if cur.StatusID != ready.ID || cur.Actionable == nil || !*cur.Actionable {
		t.Fatalf("refined task: %+v, want actionable in the code column", cur)
	}
	// released by a refiner → parked in the first plain todo column, not re-handed out
	var rc2 claimResp
	must(ag(tok2.Token, "POST", "/agent/claim?role=refine", ""), 200, "refine claim 2", &rc2)
	must(ag(tok2.Token, "POST", "/agent/claims/"+vague2.ID+"/release", `{"reason":"needs_info","note":"which page?"}`), 204, "refine release")
	must(do(alice, "GET", P+"/tasks/"+rc2.Task.Key, ""), 200, "released refine", &cur)
	if cur.StatusID != b.Statuses[0].ID {
		t.Fatalf("refine release went to %s, want the plain To do column", cur.StatusID)
	}
	must(ag(tok2.Token, "POST", "/agent/claim?role=refine", ""), 204, "refine queue empty")
	// a code claim needs a priority; then it carries the refinement
	must(do(alice, "PATCH", P+"/tasks/"+vague.ID, `{"priority":"urgent"}`), 200, "prioritise")
	var cc struct {
		claimResp
		Role, Refinement string
	}
	must(ag(tok2.Token, "POST", "/agent/claim?role=any", ""), 200, "any claim: the urgent code task", &cc)
	if cc.Task.ID != vague.ID || cc.Role != "code" || !strings.HasPrefix(cc.Refinement, "Spec: cache") {
		t.Fatalf("code claim: %+v", cc)
	}
	must(ag(tok2.Token, "POST", "/agent/claims/"+cc.Task.ID+"/complete", `{"summary":"x","blast_radius":"low"}`), 400, "refine fields on a code claim")

	// --- policy gate: protected path → held for approval; split parts block the parent;
	// a refiner's priority fills the blank; any member approves
	must(do(bob, "PUT", P+"/protected-paths", `{"paths":["db/"]}`), 404, "protected paths, not owner")
	must(do(alice, "PUT", P+"/protected-paths", `{"paths":["/abs"]}`), 400, "absolute protected path")
	must(do(alice, "PUT", P+"/protected-paths", `{"paths":["factory/db/migrations/"," ",""]}`), 200, "protected paths")
	must(do(bob, "PUT", P+"/check-categories", `{"categories":{"build":"static"}}`), 404, "check categories, not owner")
	must(do(alice, "PUT", P+"/check-categories", `{"categories":{"build":"fast"}}`), 400, "unknown check category")
	must(do(alice, "PUT", P+"/check-categories", `{"categories":{" Node (web) ":"dynamic"}}`), 200, "check categories")
	// auto-merge (OSF-30): off by default, owner only, all fields, enum values, audited old → new
	var am struct {
		AutoMergeEnabled         bool   `json:"auto_merge_enabled"`
		AutoMergeMaxBlast        string `json:"auto_merge_max_blast"`
		AutoMergeRequireApproval bool   `json:"auto_merge_require_approval"`
		AutoMergeMethod          string `json:"auto_merge_method"`
	}
	var projectBefore struct {
		Project struct {
			AutoMergeEnabled         bool   `json:"auto_merge_enabled"`
			AutoMergeMaxBlast        string `json:"auto_merge_max_blast"`
			AutoMergeRequireApproval bool   `json:"auto_merge_require_approval"`
			AutoMergeMethod          string `json:"auto_merge_method"`
		} `json:"project"`
	}
	must(do(alice, "GET", P, ""), 200, "project before auto-merge", &projectBefore)
	if projectBefore.Project.AutoMergeEnabled || projectBefore.Project.AutoMergeMaxBlast != "low" ||
		!projectBefore.Project.AutoMergeRequireApproval || projectBefore.Project.AutoMergeMethod != "squash" {
		t.Fatalf("auto-merge defaults: %+v", projectBefore.Project)
	}
	const amOn = `{"enabled":true,"max_blast_radius":"medium","require_approval":false,"method":"rebase"}`
	must(do(bob, "PUT", P+"/auto-merge", amOn), 404, "auto-merge, not owner")
	must(ag(tok2.Token, "PUT", P+"/auto-merge", amOn), 404, "auto-merge, agent token: no such route")
	must(do(alice, "PUT", P+"/auto-merge", `{"enabled":true,"max_blast_radius":"huge","require_approval":false,"method":"rebase"}`), 400, "auto-merge, bad blast")
	must(do(alice, "PUT", P+"/auto-merge", `{"enabled":true,"max_blast_radius":"medium","require_approval":false,"method":"invalid"}`), 400, "auto-merge, bad method")
	must(do(alice, "PUT", P+"/auto-merge", `{"enabled":true}`), 400, "auto-merge, missing fields")
	must(do(alice, "PUT", P+"/auto-merge", amOn), 200, "auto-merge on", &am)
	if !am.AutoMergeEnabled || am.AutoMergeMaxBlast != "medium" || am.AutoMergeRequireApproval || am.AutoMergeMethod != "rebase" {
		t.Fatalf("auto-merge: %+v", am)
	}
	var projectAfter struct {
		Project struct {
			AutoMergeEnabled         bool   `json:"auto_merge_enabled"`
			AutoMergeMaxBlast        string `json:"auto_merge_max_blast"`
			AutoMergeRequireApproval bool   `json:"auto_merge_require_approval"`
			AutoMergeMethod          string `json:"auto_merge_method"`
		} `json:"project"`
	}
	must(do(alice, "GET", P, ""), 200, "project after auto-merge", &projectAfter)
	if !projectAfter.Project.AutoMergeEnabled || projectAfter.Project.AutoMergeMaxBlast != "medium" ||
		projectAfter.Project.AutoMergeRequireApproval || projectAfter.Project.AutoMergeMethod != "rebase" {
		t.Fatalf("auto-merge reloaded: %+v", projectAfter.Project)
	}
	var amEvents int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_events
		WHERE project_id = $1 AND action = 'project.auto_merge'
		  AND detail->'old'->>'enabled' = 'false'
		  AND detail->'old'->>'max_blast_radius' = 'low'
		  AND detail->'old'->>'require_approval' = 'true'
		  AND detail->'old'->>'method' = 'squash'
		  AND detail->'new'->>'enabled' = 'true'
		  AND detail->'new'->>'max_blast_radius' = 'medium'
		  AND detail->'new'->>'require_approval' = 'false'
		  AND detail->'new'->>'method' = 'rebase'`,
		P[len("/projects/"):]).Scan(&amEvents); err != nil || amEvents != 1 {
		t.Fatalf("auto-merge audit: %d %v", amEvents, err)
	}
	// reset the daily cap hit above (audit rows are append-only outside maintenance)
	if _, err := pool.Exec(ctx, "BEGIN; SET LOCAL audit.maintenance = on; DELETE FROM audit_events WHERE actor_id = '"+tok2.ID+"' AND action = 'agent.file'; COMMIT"); err != nil {
		t.Fatal(err)
	}
	var risky task
	must(do(alice, "POST", P+"/tasks", `{"title":"Add column","status_id":"`+refineCol.ID+`"}`), 201, "risky", &risky)
	var rc3 claimResp
	must(ag(tok2.Token, "POST", "/agent/claim?role=refine", ""), 200, "refine risky", &rc3)
	must(ag(tok2.Token, "POST", "/agent/claims/"+risky.ID+"/complete", `{"summary":"Add a column","acceptance":["migrates up and down"],
		"blast_radius":"medium","touches":["factory/db/migrations/000099_x.up.sql"],"priority":"high",
		"blockers":["`+cc.Task.Key+`"],"split":[{"title":"Backfill script"}]}`), 204, "refine risky done")
	var rt struct {
		task
		Priority         string
		BlastRadius      string   `json:"blast_radius"`
		ApprovalRequired bool     `json:"approval_required"`
		BlockerIDs       []string `json:"blocker_ids"`
	}
	must(do(alice, "GET", P+"/tasks/"+rc3.Task.Key, ""), 200, "risky after refine", &rt)
	if rt.StatusID != ready.ID || rt.Priority != "high" || rt.BlastRadius != "medium" || !rt.ApprovalRequired || len(rt.BlockerIDs) != 2 {
		t.Fatalf("risky refined: %+v", rt)
	}
	var rq struct {
		Tasks []struct {
			ID      string
			Reasons []string
		}
	}
	must(do(alice, "GET", P+"/ready", ""), 200, "ready with risky", &rq)
	for _, e := range rq.Tasks {
		if e.ID == risky.ID && !slices.Contains(e.Reasons, "approval") {
			t.Fatalf("risky reasons: %v", e.Reasons)
		}
	}
	must(do(bob, "POST", P+"/tasks/"+risky.ID+"/approve", ""), 404, "foreign approve")
	must(do(alice, "POST", P+"/tasks/"+vague.ID+"/approve", ""), 409, "approve unheld task")
	must(do(alice, "POST", P+"/tasks/"+risky.ID+"/approve", ""), 200, "approve")
	must(do(alice, "POST", P+"/tasks/"+risky.ID+"/approve", ""), 409, "approve twice")
	must(do(alice, "GET", P+"/ready", ""), 200, "ready after approve", &rq)
	for _, e := range rq.Tasks {
		if e.ID == risky.ID && slices.Contains(e.Reasons, "approval") {
			t.Fatal("still held after approval")
		}
	}

	// --- overlap: a coding claim on api/ holds back another api/ task until its PR merges
	must(ag(tok2.Token, "POST", "/agent/claims/"+cc.Task.ID+"/complete", `{"summary":"done"}`), 204, "hand back Slow (it holds api/board.go)")
	if _, err := pool.Exec(ctx, "UPDATE tasks SET archived_at = now() WHERE project_id = $1", proj.ID); err != nil { // clear the code queue
		t.Fatal(err)
	}
	mkRefined := func(title, touch string) string {
		var x task
		must(do(alice, "POST", P+"/tasks", `{"title":"`+title+`","status_id":"`+ready.ID+`","priority":"normal"}`), 201, title, &x)
		if _, err := pool.Exec(ctx, "UPDATE tasks SET actionable = true, blast_radius = 'low', touches = $2 WHERE id = $1", x.ID, []string{touch}); err != nil {
			t.Fatal(err)
		}
		return x.ID
	}
	// created bottom-up (new tasks go on top): board order api one, api two, ui
	other := mkRefined("ui", "storefront/")
	a2 := mkRefined("api two", "factory/internal/api/")
	a1 := mkRefined("api one", "factory/internal/api/board.go")
	var o1, o2 claimResp
	must(ag(tok2.Token, "POST", "/agent/claim", ""), 200, "claim api one", &o1)
	must(ag(tok2.Token, "POST", "/agent/claim", ""), 200, "claim next", &o2)
	if o1.Task.ID != a1 || o2.Task.ID != other {
		t.Fatalf("overlap: got %s then %s, want api one then ui (api two waits)", o1.Task.Key, o2.Task.Key)
	}
	must(do(alice, "GET", P+"/ready", ""), 200, "ready with overlap", &rq)
	if len(rq.Tasks) != 1 || rq.Tasks[0].ID != a2 || !slices.Equal(rq.Tasks[0].Reasons, []string{"overlap"}) {
		t.Fatalf("held for overlap: %+v", rq.Tasks)
	}
	must(ag(tok2.Token, "POST", "/agent/claim", ""), 204, "only an overlapping task left")
	must(ag(tok2.Token, "POST", "/agent/claims/"+a1+"/complete", `{"summary":"done","touched":["/etc/passwd"]}`), 400, "absolute touched path")
	must(ag(tok2.Token, "POST", "/agent/claims/"+a1+"/complete", `{"summary":"done","touched":["factory/internal/api/board.go","README.md"]}`), 204, "hand back api one")
	var a1t struct {
		Agent []struct {
			Kind   string
			Detail struct{ Touched []string }
		} `json:"agent_events"`
	}
	must(do(alice, "GET", P+"/tasks/"+o1.Task.Key, ""), 200, "api one events", &a1t)
	if len(a1t.Agent) == 0 || a1t.Agent[0].Kind != "complete" || len(a1t.Agent[0].Detail.Touched) != 2 {
		t.Fatalf("touched not recorded: %+v", a1t.Agent)
	}
	// handed back ≠ free: api one sits in Review (its PR not merged yet)
	must(ag(tok2.Token, "POST", "/agent/claim", ""), 204, "api one in Review still holds api/")
	if _, err := pool.Exec(ctx, `UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $2 AND category = 'done' LIMIT 1)
		WHERE id = $1`, a1, proj.ID); err != nil { // what the syncer does when the PR merges
		t.Fatal(err)
	}
	var o3 claimResp
	must(ag(tok2.Token, "POST", "/agent/claim", ""), 200, "api two after api one merged", &o3)
	if o3.Task.ID != a2 {
		t.Fatalf("after hand-back got %s, want api two", o3.Task.ID)
	}

	// --- requeue: editing a refined task waiting in a code column sends it back to Refine
	var rq2 task
	must(do(alice, "POST", P+"/tasks", `{"title":"Stale spec","status_id":"`+ready.ID+`","priority":"normal"}`), 201, "stale", &rq2)
	if _, err := pool.Exec(ctx, "UPDATE tasks SET actionable = true, blast_radius = 'high', touches = '{x/}', refined_at = now(), approval_required = true WHERE id = $1", rq2.ID); err != nil {
		t.Fatal(err)
	}
	must(do(alice, "PATCH", P+"/tasks/"+rq2.ID, `{"priority":"high"}`), 200, "non-text edit")
	var st struct {
		task
		BlastRadius *string `json:"blast_radius"`
		RefinedAt   *string `json:"refined_at"`
		Touches     []string
	}
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(rq2.Number), ""), 200, "after priority edit", &st)
	if st.StatusID != ready.ID || st.RefinedAt == nil {
		t.Fatal("a priority edit requeued the task")
	}
	must(do(alice, "PATCH", P+"/tasks/"+rq2.ID, `{"description":"Now it also needs an export button."}`), 200, "description edit")
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(rq2.Number), ""), 200, "after description edit", &st)
	if st.StatusID != refineCol.ID || st.RefinedAt != nil || st.BlastRadius != nil || len(st.Touches) != 0 {
		t.Fatalf("not requeued: %+v", st)
	}
	var requeued int
	pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'task.requeue' AND actor_kind = 'system'", rq2.ID).Scan(&requeued)
	if requeued != 1 {
		t.Fatalf("requeue audited %d times", requeued)
	}
	// claimed: an edit stays with the holder
	if _, err := pool.Exec(ctx, "UPDATE tasks SET status_id = $2, position = 'zzz', refined_at = now() WHERE id = $1", rq2.ID, ready.ID); err != nil {
		t.Fatal(err)
	}
	pool.Exec(ctx, "UPDATE tasks SET archived_at = now() WHERE project_id = $1 AND id <> $2", proj.ID, rq2.ID)
	must(ag(tok2.Token, "POST", "/agent/claim", ""), 200, "claim stale")
	must(do(alice, "PATCH", P+"/tasks/"+rq2.ID, `{"title":"Stale spec, renamed"}`), 200, "edit while claimed")
	must(do(alice, "GET", P+"/tasks/"+fmt.Sprint(rq2.Number), ""), 200, "while claimed", &st)
	if st.StatusID == refineCol.ID || st.RefinedAt == nil {
		t.Fatal("requeued a claimed task")
	}
	must(do(alice, "DELETE", P, ""), 204, "delete project cascades")

	// --- audit trail outlives the project, names and keys copied in; append-only
	var n int
	var key, actor string
	if err := pool.QueryRow(ctx, `SELECT count(*), max(task_key), max(actor_name) FILTER (WHERE action = 'agent.claim')
		FROM audit_events WHERE project_id = $1`, proj.ID).Scan(&n, &key, &actor); err != nil || n == 0 || key == "" || !strings.Contains(actor, " · ") {
		t.Fatalf("audit after delete: n=%d key=%q actor=%q err=%v", n, key, actor, err)
	}
	// people's actions, with who did them
	for _, action := range []string{"project.create", "status.create", "status.update", "task.create", "task.update", "task.move",
		"task.approve", "token.create", "token.revoke", "project.protected_paths", "project.check_categories", "project.delete"} {
		var who string
		if err := pool.QueryRow(ctx, "SELECT actor_user::text FROM audit_events WHERE project_id = $1 AND action = $2 AND actor_kind = 'user' LIMIT 1",
			proj.ID, action).Scan(&who); err != nil || who != alice {
			t.Errorf("%s: not recorded as alice (%q, %v)", action, who, err)
		}
	}
	// a refused write leaves no record
	var foreign int
	pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE project_id = $1 AND actor_user = $2", proj.ID, bob).Scan(&foreign)
	if foreign != 0 {
		t.Errorf("bob's refused writes were recorded: %d", foreign)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM audit_events WHERE project_id = $1", proj.ID); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("audit delete allowed: %v", err)
	}
}

// ?repos= on claim: a daemon with checkouts of some repos never gets an
// issue task of another; board tasks always pass (agent-runner.md).
func TestClaimRepos(t *testing.T) {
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var alice string
	pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&alice)
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)
	n := time.Now().UnixNano()
	inst, ax, by := n, n+1, n+2
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'a', 'User')", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'a/x', false), ($1, $3, 'b/y', false)", inst, ax, by)

	srv := &Server{Q: store.New(pool), DB: pool}
	owner, agentAPI := srv.Routes(), srv.AgentRoutes()
	call := func(h http.Handler, auth func(*http.Request), method, path, body string, out ...any) int {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		auth(req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if len(out) > 0 && rec.Code < 300 {
			json.Unmarshal(rec.Body.Bytes(), out[0])
		}
		return rec.Code
	}
	user := func(r *http.Request) { r.Header.Set("X-User-Id", alice); r.Header.Set("Sec-Fetch-Site", "same-origin") }
	var proj, ready, tok struct{ ID, Token string }
	call(owner, user, "POST", "/projects", `{"name":"Repos"}`, &proj)
	P := "/projects/" + proj.ID
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", proj.ID)
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3), ($1, $2, $4)", proj.ID, inst, ax, by)
	call(owner, user, "POST", P+"/statuses", `{"name":"Ready","category":"todo"}`, &ready)
	call(owner, user, "PATCH", P+"/statuses/"+ready.ID, `{"agent_role":"code"}`)
	call(owner, user, "POST", P+"/agent-tokens", `{"name":"d"}`, &tok)
	ag := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok.Token) }

	ids := map[string]string{}
	for i, link := range []struct {
		name string
		repo int64
	}{{"of-a", ax}, {"board", 0}, {"of-b", by}} { // new tasks go on top: of-b ranks 1
		var x struct{ ID string }
		call(owner, user, "POST", P+"/tasks", fmt.Sprintf(`{"title":"%s","status_id":"%s","priority":"normal"}`, link.name, ready.ID), &x)
		call(owner, user, "PATCH", P+"/tasks/"+x.ID, `{"actionable":true}`)
		if link.repo != 0 {
			exec(`INSERT INTO task_github (task_id, project_id, github_repo_id, issue_number, issue_node_id, snapshot, remote_updated_at)
				VALUES ($1, $2, $3, $4, $5, '{"title":"x","body":"","closed":false,"labels":[]}', now())`, x.ID, proj.ID, link.repo, i+1, fmt.Sprint("N", n, i))
		}
		ids[x.ID] = link.name
	}
	var bases map[string]string // the last claim's repo_bases
	claimed := func(q string, want int) string {
		t.Helper()
		var c struct {
			Task      struct{ ID string }
			RepoBases map[string]string `json:"repo_bases"`
		}
		if code := call(agentAPI, ag, "POST", "/agent/claim"+q, "", &c); code != want {
			t.Fatalf("claim%s: %d, want %d", q, code, want)
		}
		bases = c.RepoBases
		return ids[c.Task.ID]
	}
	claimed("?repos=a/x,c/z", 400)
	if got := claimed("?repos=", 200); got != "board" {
		t.Fatalf("board-only claim: %q", got)
	}
	if bases == nil || len(bases) != 0 {
		t.Fatalf("repo_bases with none configured: %v, want {}", bases)
	}
	exec("UPDATE project_repos SET base_branch = 'release/1' WHERE project_id = $1 AND github_repo_id = $2", proj.ID, ax)
	if got := claimed("?repos=A/X", 200); got != "of-a" {
		t.Fatalf("a/x claim: %q, want of-a (b/y's rank-1 issue skipped)", got)
	}
	if len(bases) != 1 || bases["a/x"] != "release/1" {
		t.Fatalf("repo_bases: %v, want only a/x → release/1", bases)
	}
	claimed("?repos=a/x", 204)
	if got := claimed("", 200); got != "of-b" {
		t.Fatalf("unfiltered claim: %q", got)
	}
}

// Main-green gate (OSF-134, ADR-P10): with main red a code claim gets nothing
// and says why, a fixes-main ticket still goes out, green resumes, and the
// owner (per project) or a person (per claim) can override.
func TestClaimMainGate(t *testing.T) {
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	n := time.Now().UnixNano()
	inst, repo := n, n+1
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'a', 'User')", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'a/x', false)", inst, repo)

	srv := &Server{Q: store.New(pool), DB: pool}
	owner, agentAPI := srv.Routes(), srv.AgentRoutes()
	do := func(user, method, path, body string, want int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		owner.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s: %d %q, want %d", method, path, rec.Code, rec.Body, want)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	var proj, tok struct{ ID, Token string }
	do(alice, "POST", "/projects", `{"name":"Gate"}`, 201, &proj)
	P := "/projects/" + proj.ID
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", proj.ID, inst, repo)
	do(alice, "POST", P+"/agent-tokens", `{"name":"d"}`, 201, &tok)
	type board struct {
		Statuses []struct{ ID string }
		MainGate bool                                        `json:"main_gate"`
		MainRed  []struct{ Repo, Branch, URL, Since string } `json:"main_red"`
		Ready    map[string]struct{ Reasons []string }
	}
	var b board
	do(alice, "GET", P+"/board", "", 200, &b)
	if !b.MainGate || len(b.MainRed) != 0 {
		t.Fatalf("new project: gate %v, red %v", b.MainGate, b.MainRed)
	}
	mk := func(title string) string {
		var x struct{ ID string }
		do(alice, "POST", P+"/tasks", fmt.Sprintf(`{"title":"%s","status_id":"%s","priority":"normal"}`, title, b.Statuses[2].ID), 201, &x)
		do(alice, "PATCH", P+"/tasks/"+x.ID, `{"actionable":true}`, 200, nil)
		return x.ID
	}
	claim := func(what, q, wantID, wantReason string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/agent/claim"+q, nil)
		req.Header.Set("Authorization", "Bearer "+tok.Token)
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
		var c struct{ Task struct{ ID string } }
		json.Unmarshal(rec.Body.Bytes(), &c)
		wantCode := 200
		if wantID == "" {
			wantCode = 204
		}
		if got := rec.Header().Get("X-Claim-Reason"); rec.Code != wantCode || c.Task.ID != wantID || got != wantReason {
			t.Fatalf("%s: %d task %q reason %q, want %d %q %q", what, rec.Code, c.Task.ID, got, wantCode, wantID, wantReason)
		}
	}
	main := func(state string) {
		t.Helper()
		exec(`INSERT INTO repo_main_status (project_id, github_repo_id, branch, state, url) VALUES ($1, $2, 'main', $3, 'https://ci/1')
			ON CONFLICT (project_id, github_repo_id) DO UPDATE SET
				branch = EXCLUDED.branch, state = EXCLUDED.state, url = EXCLUDED.url, updated_at = now()`, proj.ID, repo, state)
	}

	claim("empty queue", "", "", "")
	main("failure")
	claim("red, but nothing waits", "", "", "")
	one := mk("one")
	claim("red", "", "", "main_red: a/x")
	claim("red, osf run", "?role=any&repos=a/x", "", "main_red: a/x")
	claim("red, refining", "?role=refine", "", "")
	do(alice, "GET", P+"/board", "", 200, &b)
	if len(b.MainRed) != 1 || b.MainRed[0].Repo != "a/x" || b.MainRed[0].Branch != "main" || b.MainRed[0].URL != "https://ci/1" || b.MainRed[0].Since == "" ||
		!slices.Equal(b.Ready[one].Reasons, []string{"main_red"}) {
		t.Fatalf("board while red: %+v, ready %v", b.MainRed, b.Ready[one])
	}

	fix := mk("fix the build")
	exec("INSERT INTO tags (project_id, name, color) VALUES ($1, 'Fixes-Main', '#87909e')", proj.ID)
	exec("INSERT INTO task_tags (project_id, task_id, tag_id) SELECT project_id, $2, id FROM tags WHERE project_id = $1", proj.ID, fix)
	claim("fixes-main", "", fix, "")
	claim("still red", "", "", "main_red: a/x")

	main("success")
	claim("green", "", one, "")

	main("failure")
	two := mk("two")
	claim("red again", "", "", "main_red: a/x")
	claim("a person's override", "?main_gate=off", two, "")
	var gate string
	pool.QueryRow(ctx, "SELECT detail->>'main_gate' FROM audit_events WHERE task_id = $1 AND action = 'agent.claim'", two).Scan(&gate)
	if gate != "off" {
		t.Fatalf("override not in the claim event: %q", gate)
	}

	three := mk("three")
	do(bob, "PUT", P+"/main-gate", `{"enabled":false}`, 404, nil)
	do(alice, "PUT", P+"/main-gate", `{}`, 400, nil)
	claim("refused writes left the gate on", "", "", "main_red: a/x")
	do(alice, "PUT", P+"/main-gate", `{"enabled":false}`, 200, nil)
	do(alice, "GET", P+"/board", "", 200, &b)
	if b.MainGate || len(b.MainRed) != 1 {
		t.Fatalf("gate off: gate %v, banner %v", b.MainGate, b.MainRed)
	}
	claim("gate off", "", three, "")
}

// ?role=refine&key= (MCP refine_bulk, OSF-44): exactly that ticket, only if
// it is ready for refining in the token's project; the unkeyed claim is
// unchanged.
func TestClaimByKey(t *testing.T) {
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
	var alice string
	pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&alice)
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)

	srv := &Server{Q: store.New(pool), DB: pool}
	owner, agentAPI := srv.Routes(), srv.AgentRoutes()
	call := func(h http.Handler, auth func(*http.Request), method, path, body string, out ...any) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		auth(req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if len(out) > 0 && rec.Code < 300 {
			json.Unmarshal(rec.Body.Bytes(), out[0])
		}
		return rec.Code, rec.Body.String()
	}
	user := func(r *http.Request) { r.Header.Set("X-User-Id", alice); r.Header.Set("Sec-Fetch-Site", "same-origin") }
	var proj, other, refineCol, codeCol, plainCol, tok, tok2, otherTok struct{ ID, Token string }
	call(owner, user, "POST", "/projects", `{"name":"Keyed"}`, &proj)
	call(owner, user, "POST", "/projects", `{"name":"Elsewhere"}`, &other)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = ANY($1)", []string{proj.ID, other.ID})
	P := "/projects/" + proj.ID
	var seeded struct{ Statuses []struct{ ID, Name string } }
	call(owner, user, "GET", P+"/board", "", &seeded)
	refineCol.ID = seeded.Statuses[1].ID // seeded Refine, agent_role refine
	call(owner, user, "POST", P+"/statuses", `{"name":"Ready","category":"todo"}`, &codeCol)
	call(owner, user, "PATCH", P+"/statuses/"+codeCol.ID, `{"agent_role":"code"}`)
	call(owner, user, "POST", P+"/statuses", `{"name":"Backlog","category":"todo"}`, &plainCol)
	call(owner, user, "POST", P+"/agent-tokens", `{"name":"a"}`, &tok)
	call(owner, user, "POST", P+"/agent-tokens", `{"name":"b"}`, &tok2)
	call(owner, user, "POST", "/projects/"+other.ID+"/agent-tokens", `{"name":"o"}`, &otherTok)
	var key, otherKey string
	pool.QueryRow(ctx, "SELECT key FROM projects WHERE id = $1", proj.ID).Scan(&key)
	pool.QueryRow(ctx, "SELECT key FROM projects WHERE id = $1", other.ID).Scan(&otherKey)

	mk := func(title, status string) (string, string) {
		var x struct {
			ID     string
			Number int
		}
		call(owner, user, "POST", P+"/tasks", `{"title":"`+title+`","status_id":"`+status+`"}`, &x)
		return x.ID, fmt.Sprintf("%s-%d", key, x.Number)
	}
	firstID, _ := mk("first", refineCol.ID)
	secondID, second := mk("second", refineCol.ID)
	_, archived := mk("archived", refineCol.ID)
	pool.Exec(ctx, "UPDATE tasks SET archived_at = now() WHERE project_id = $1 AND title = 'archived'", proj.ID)
	_, coding := mk("coding", codeCol.ID)
	_, plain := mk("plain", plainCol.ID)

	as := func(token string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	}
	claimKey := func(token, q string, want int, wantMsg string) string {
		t.Helper()
		var c struct {
			Role string
			Task struct{ ID, Key string }
		}
		code, body := call(agentAPI, as(token), "POST", "/agent/claim?"+q, "", &c)
		if code != want || !strings.Contains(body, wantMsg) {
			t.Fatalf("claim ?%s: %d %q, want %d containing %q", q, code, body, want, wantMsg)
		}
		return c.Task.ID
	}
	claimKey(tok.Token, "role=code&key="+second, 400, "role=refine")
	claimKey(tok.Token, "key="+second, 400, "role=refine") // role defaults to code
	claimKey(tok.Token, "role=refine&key=nope", 404, "not a ticket of this project")
	claimKey(tok.Token, "role=refine&key="+key+"-99999", 404, "not a ticket of this project")
	claimKey(otherTok.Token, "role=refine&key="+second, 404, "not a ticket of this project") // foreign
	claimKey(tok.Token, "role=refine&key="+otherKey+"-1", 404, "not a ticket of this project")
	claimKey(tok.Token, "role=refine&key="+archived, 422, "archived")
	claimKey(tok.Token, "role=refine&key="+coding, 422, "not in a refine column")
	claimKey(tok.Token, "role=refine&key="+plain, 422, "not in an agent column")

	// the rank-2 ticket by key, case-insensitively; then it is held
	if got := claimKey(tok.Token, "role=refine&key="+strings.ToLower(second), 200, `"role":"refine"`); got != secondID {
		t.Fatalf("keyed claim got %s, want %s", got, secondID)
	}
	claimKey(tok2.Token, "role=refine&key="+second, 409, "already claimed")
	claimKey(tok.Token, "role=refine&key="+second, 409, "already claimed")
	if code, body := call(agentAPI, as(tok.Token), "POST", "/agent/claims/"+secondID+"/complete", `{"summary":"spec","blast_radius":"low"}`); code != 204 {
		t.Fatalf("complete keyed claim: %d %q", code, body)
	}
	// the unkeyed refine claim still takes the rank-1 one
	if got := claimKey(tok2.Token, "role=refine", 200, ""); got != firstID {
		t.Fatalf("unkeyed refine claim got %s, want %s", got, firstID)
	}
}
