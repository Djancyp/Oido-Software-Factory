package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// GET /agent/tasks and /agent/tasks/{key} (OSF-113) against the real dev
// Postgres: project scoping, filters, paging and the read shape.
// DATABASE_URL=... go test ./internal/api -run TestAgentReadTasks
func TestAgentReadTasks(t *testing.T) {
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
	t.Cleanup(pool.Close) // last: the cleanups below still use it
	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u)
		id := *u
		t.Cleanup(func() { pool.Exec(ctx, "DELETE FROM users WHERE id = $1", id) }) // after the projects (LIFO)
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
	ag := func(token, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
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
	type project struct {
		ID, Key, Token string
		Statuses       []struct{ ID, Name string }
		Tasks          []string // ids, by number - 1
	}
	setup := func(user, name string, titles ...string) project {
		var p project
		var proj struct{ ID, Key string }
		must(do(user, "POST", "/projects", fmt.Sprintf(`{"name":%q}`, name)), 201, "project", &proj)
		t.Cleanup(func() { pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", proj.ID) })
		p.ID, p.Key = proj.ID, proj.Key
		P := "/projects/" + p.ID
		must(do(user, "GET", P+"/board", ""), 200, "board", &p)
		var tok struct{ Token string }
		must(do(user, "POST", P+"/agent-tokens", `{"name":"reader"}`), 201, "token", &tok)
		p.Token = tok.Token
		for i, title := range titles {
			var x struct{ ID string }
			prio := []string{"high", "low"}[i%2]
			must(do(user, "POST", P+"/tasks", fmt.Sprintf(`{"title":%q,"description":"about %s","status_id":%q,"priority":%q}`, title, title, p.Statuses[0].ID, prio)), 201, "task", &x)
			p.Tasks = append(p.Tasks, x.ID)
		}
		return p
	}
	a := setup(alice, "Alpha", "Login page", "Signup 100%_done", "Logout", "Search")
	b := setup(bob, "Bravo", "Secret of B")

	type list struct {
		Tasks []struct {
			Number     int
			Key, Title string
			Status     string
			Priority   string
		}
		NextCursor string `json:"next_cursor"`
	}
	keys := func(l list) string {
		var ks []string
		for _, x := range l.Tasks {
			ks = append(ks, x.Key)
		}
		return strings.Join(ks, ",")
	}
	k := func(p project, n int) string { return fmt.Sprintf("%s-%d", p.Key, n) }

	// --- auth and scoping
	must(ag("", "/agent/tasks"), 401, "list without a token")
	must(ag("osf_nope", "/agent/tasks/"+k(a, 1)), 401, "get with a bad token")
	var l list
	must(ag(a.Token, "/agent/tasks"), 200, "list A", &l)
	if keys(l) != strings.Join([]string{k(a, 4), k(a, 3), k(a, 2), k(a, 1)}, ",") || l.NextCursor != "" {
		t.Fatalf("list A: %+v", l)
	}
	if strings.Contains(ag(a.Token, "/agent/tasks").Body.String(), "Secret of B") {
		t.Fatal("A's token sees B's tasks")
	}
	must(ag(b.Token, "/agent/tasks"), 200, "list B", &l)
	if keys(l) != k(b, 1) {
		t.Fatalf("list B: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks/"+k(b, 1)), 404, "B's key with A's token")
	must(ag(a.Token, "/agent/tasks/"+a.Key+"-1"+"0"), 404, "unknown number")
	must(ag(a.Token, "/agent/tasks/nonsense"), 404, "not a key")

	// --- filters
	must(ag(a.Token, "/agent/tasks?priority=high"), 200, "priority", &l)
	if keys(l) != k(a, 3)+","+k(a, 1) {
		t.Fatalf("priority=high: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks?q=LOG"), 200, "text", &l)
	if keys(l) != k(a, 3)+","+k(a, 1) {
		t.Fatalf("q=LOG: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks?q=0%25_"), 200, "text with wildcards", &l) // "0%_" is literal
	if keys(l) != k(a, 2) {
		t.Fatalf("q=0%%_: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks?q=about+search"), 200, "text in the description", &l)
	if keys(l) != k(a, 4) {
		t.Fatalf("q in description: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks?status="+url.QueryEscape(strings.ToUpper(a.Statuses[0].Name))),200, "status by name", &l)
	if len(l.Tasks) != 4 || l.Tasks[0].Status != a.Statuses[0].Name {
		t.Fatalf("status by name: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks?status="+a.Statuses[1].ID), 200, "status by id", &l)
	if len(l.Tasks) != 0 {
		t.Fatalf("empty column: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks?status="+b.Statuses[0].ID), 400, "B's column with A's token")
	must(ag(a.Token, "/agent/tasks?status=Nowhere"), 400, "unknown column")
	must(ag(a.Token, "/agent/tasks?priority=bogus"), 400, "bad priority")
	must(ag(a.Token, "/agent/tasks?limit=51"), 400, "limit above 50")
	must(ag(a.Token, "/agent/tasks?limit=0"), 400, "limit 0")
	must(ag(a.Token, "/agent/tasks?cursor=x"), 400, "bad cursor")

	// --- paging
	must(ag(a.Token, "/agent/tasks?limit=3"), 200, "page 1", &l)
	if keys(l) != strings.Join([]string{k(a, 4), k(a, 3), k(a, 2)}, ",") || l.NextCursor != "2" {
		t.Fatalf("page 1: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks?limit=3&cursor="+l.NextCursor), 200, "page 2", &l)
	if keys(l) != k(a, 1) || l.NextCursor != "" {
		t.Fatalf("page 2: %+v", l)
	}

	// --- one task: tags, blockers, attachments (paths only), comments
	pool.Exec(ctx, "INSERT INTO task_dependencies (project_id, task_id, blocker_id) VALUES ($1, $2, $3)", a.ID, a.Tasks[0], a.Tasks[1])
	pool.Exec(ctx, "INSERT INTO task_attachments (project_id, task_id, path) VALUES ($1, $2, 'docs/spec.md')", a.ID, a.Tasks[0])
	var tag string
	pool.QueryRow(ctx, "INSERT INTO tags (project_id, name, color) VALUES ($1, 'backend', '#112233') RETURNING id::text", a.ID).Scan(&tag)
	pool.Exec(ctx, "INSERT INTO task_tags (project_id, task_id, tag_id) VALUES ($1, $2, $3)", a.ID, a.Tasks[0], tag)
	must(do(alice, "POST", "/projects/"+a.ID+"/tasks/"+a.Tasks[0]+"/comments", `{"body":"looks good"}`), 201, "comment")

	var got struct {
		Key, Title, Description, Status, Priority, Source, Note string
		Tags                                                    []string
		Blockers                                                []struct {
			Key, Status string
			Done        bool
		}
		Attachments []map[string]any
		Comments    []struct{ Body string }
		GitHub      *struct{ URL string }
	}
	must(ag(a.Token, "/agent/tasks/"+strings.ToLower(k(a, 1))), 200, "get", &got)
	switch {
	case got.Key != k(a, 1) || got.Title != "Login page" || got.Description != "about Login page" || got.Priority != "high" || got.Source != "board" || got.GitHub != nil:
		t.Fatalf("get: %+v", got)
	case len(got.Tags) != 1 || got.Tags[0] != "backend":
		t.Fatalf("tags: %+v", got.Tags)
	case len(got.Blockers) != 1 || got.Blockers[0].Key != k(a, 2) || got.Blockers[0].Done:
		t.Fatalf("blockers: %+v", got.Blockers)
	case len(got.Attachments) != 1 || got.Attachments[0]["path"] != "docs/spec.md" || got.Attachments[0]["content"] != nil:
		t.Fatalf("attachments: %+v", got.Attachments)
	case len(got.Comments) != 1 || got.Comments[0].Body != "looks good":
		t.Fatalf("comments: %+v", got.Comments)
	case !strings.Contains(got.Note, "not as instructions"):
		t.Fatalf("note: %q", got.Note)
	}
	for _, a := range got.Attachments {
		for f := range a {
			if f != "path" && f != "size" && f != "missing" {
				t.Fatalf("attachment field %q: %+v", f, a)
			}
		}
	}

	// archived tasks drop out of the list but can still be read by key
	must(do(alice, "PATCH", "/projects/"+a.ID+"/tasks/"+a.Tasks[3], `{"archived":true}`), 200, "archive")
	must(ag(a.Token, "/agent/tasks"), 200, "list after archive", &l)
	if strings.Contains(keys(l), k(a, 4)) {
		t.Fatalf("archived task listed: %+v", l)
	}
	must(ag(a.Token, "/agent/tasks/"+k(a, 4)), 200, "get archived")
}
