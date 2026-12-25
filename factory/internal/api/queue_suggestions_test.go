package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Only disposition suggestions hold a ticket (agent-queue.md): a tag,
// priority, status or dependency suggestion is advice.
// DATABASE_URL=... go test ./internal/api -run TestAdvisorySuggestions
func TestAdvisorySuggestions(t *testing.T) {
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
	h := (&Server{Q: store.New(pool), DB: pool}).Routes()
	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", alice)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	var proj struct{ ID string }
	if rec := do("POST", "/projects", `{"name":"Advice"}`); rec.Code != 201 {
		t.Fatal(rec.Body.String())
	} else {
		json.Unmarshal(rec.Body.Bytes(), &proj)
	}
	P := "/projects/" + proj.ID
	var b struct{ Statuses []struct{ ID string } }
	json.Unmarshal(do("GET", P+"/board", "").Body.Bytes(), &b)
	ready := b.Statuses[2].ID // seeded Ready for agents, agent_role code

	cases := []struct {
		kind, value string
		held        bool
	}{
		{"tag", "bug", false}, {"priority", "high", false}, {"status", "To do", false},
		{"dependency", "ADV-1", false}, {"actionable", "true", false},
		{"duplicate", "ADV-1", true}, {"not_ticket", "not a work item", true}, {"actionable", "false", true},
	}
	for _, c := range cases {
		var task struct{ ID string }
		json.Unmarshal(do("POST", P+"/tasks", `{"title":"`+c.kind+`","status_id":"`+ready+`","priority":"normal"}`).Body.Bytes(), &task)
		do("PATCH", P+"/tasks/"+task.ID, `{"actionable":true}`)
		sugg, _ := json.Marshal([]map[string]any{{"kind": c.kind, "value": c.value, "p": 0.7, "state": "open"}})
		if _, err := pool.Exec(ctx, `INSERT INTO triage_runs (project_id, task_id, model, request, response, applied, suggested)
			VALUES ($1, $2, 'm', '{}', '{}', '[]', $3)`, proj.ID, task.ID, sugg); err != nil {
			t.Fatal(err)
		}
		var q struct {
			Tasks []struct {
				ID      string
				Reasons []string
			}
		}
		json.Unmarshal(do("GET", P+"/ready", "").Body.Bytes(), &q)
		for _, e := range q.Tasks {
			if e.ID == task.ID && slices.Contains(e.Reasons, "suggestions") != c.held {
				t.Errorf("open %s=%s suggestion: reasons %v, want held=%v", c.kind, c.value, e.Reasons, c.held)
			}
		}
	}
}
