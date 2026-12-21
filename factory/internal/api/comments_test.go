package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestComments(t *testing.T) {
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
	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	srv := &Server{Q: store.New(pool), DB: pool}
	owner, agentAPI := srv.Routes(), srv.AgentRoutes()
	call := func(h http.Handler, header, value, method, path, body string, code int, out any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(header, value)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("%s %s: got %d %q, want %d", method, path, rec.Code, rec.Body.String(), code)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
		}
	}
	do := func(user, method, path, body string, code int, out any) {
		t.Helper()
		call(owner, "X-User-Id", user, method, path, body, code, out)
	}

	var proj struct{ ID string }
	do(alice, "POST", "/projects", `{"name":"Comments"}`, 201, &proj)
	P := "/projects/" + proj.ID
	var ready struct{ ID string }
	do(alice, "POST", P+"/statuses", `{"name":"Ready","category":"todo"}`, 201, &ready)
	do(alice, "PATCH", P+"/statuses/"+ready.ID, `{"agent_role":"code"}`, 200, nil)
	var task struct {
		ID     string
		Number int
	}
	do(alice, "POST", P+"/tasks", `{"title":"talk","status_id":"`+ready.ID+`","priority":"normal"}`, 201, &task)
	do(alice, "PATCH", P+"/tasks/"+task.ID, `{"actionable":true}`, 200, nil)
	C := P + "/tasks/" + task.ID + "/comments"

	do(alice, "POST", C, `{"body":"  \n "}`, 400, nil)
	do(alice, "POST", C, `{"body":"`+strings.Repeat("x", maxComment+1)+`"}`, 400, nil)
	do(bob, "POST", C, `{"body":"hi"}`, 404, nil)
	do(alice, "POST", C, `{"body":"**why** <script>x</script>"}`, 201, nil)

	var tok struct{ Token string }
	do(alice, "POST", P+"/agent-tokens", `{"name":"claude"}`, 201, &tok)
	ag := func(path, body string, code int, out any) {
		t.Helper()
		call(agentAPI, "Authorization", "Bearer "+tok.Token, "POST", path, body, code, out)
	}
	reply := "/agent/claims/" + task.ID + "/comments"
	ag(reply, `{"body":"before the claim"}`, 410, nil)
	var claimed struct {
		Comments []store.ListTaskCommentsRow
	}
	ag("/agent/claim", "", 200, &claimed)
	if len(claimed.Comments) != 1 || claimed.Comments[0].Body != "**why** <script>x</script>" || claimed.Comments[0].AuthorName != "t" {
		t.Fatalf("claim comments: %+v", claimed.Comments)
	}
	ag(reply, `{"body":"because"}`, 204, nil)

	var got struct {
		Comments    []store.ListTaskCommentsRow `json:"comments"`
		AgentEvents []struct{ Kind string }     `json:"agent_events"`
	}
	do(alice, "GET", P+"/tasks/1", "", 200, &got)
	if len(got.Comments) != 2 || got.Comments[1].Body != "because" || got.Comments[1].AuthorName != "claude · t" || got.Comments[1].AuthorKind != store.AuditActorAgent {
		t.Fatalf("task comments: %+v", got.Comments)
	}
	for _, e := range got.AgentEvents {
		if e.Kind == "comment" {
			t.Fatal("comments are shown once, not also as agent activity")
		}
	}
	var n int
	pool.QueryRow(ctx, "SELECT count(*) FROM audit_events WHERE project_id = $1 AND action = 'task.comment' AND task_id = $2", proj.ID, task.ID).Scan(&n)
	if n != 2 {
		t.Fatalf("audit records: %d, want 2", n)
	}
}
