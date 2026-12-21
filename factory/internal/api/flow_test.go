package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// GET /projects/{id}/flow from audit rows with known times.
func TestFlow(t *testing.T) {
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
	h := (&Server{Q: store.New(pool), DB: pool}).Routes()
	get := func(user, path string, out any) int {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-User-Id", user)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if out != nil {
			json.Unmarshal(rec.Body.Bytes(), out)
		}
		return rec.Code
	}
	var p struct{ ID string }
	req := httptest.NewRequest("POST", "/projects", strings.NewReader(`{"name":"Flow"}`))
	req.Header.Set("X-User-Id", alice)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	json.Unmarshal(rec.Body.Bytes(), &p)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", p.ID)

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	var task, done string
	pool.QueryRow(ctx, `INSERT INTO tasks (project_id, number, status_id, position, title, touches)
		SELECT $1, 1, id, 'a', 'x', '{src/}' FROM board_statuses WHERE project_id = $1 ORDER BY position LIMIT 1 RETURNING id::text`, p.ID).Scan(&task)
	pool.QueryRow(ctx, "SELECT id::text FROM board_statuses WHERE project_id = $1 AND category = 'done' LIMIT 1", p.ID).Scan(&done)
	exec("UPDATE tasks SET status_id = $2, completed_at = now() WHERE id = $1", task, done)
	ev := func(action, detail, ago string) {
		exec(`INSERT INTO audit_events (project_id, task_id, actor_kind, actor_name, action, detail, created_at)
			VALUES ($1, $2, 'agent', 'a', $3, $4, now() - $5::interval)`, p.ID, task, action, detail, ago)
	}
	ev("agent.claim", `{"role":"refine"}`, "5 hours")
	ev("agent.complete", `{"role":"refine"}`, "4 hours") // refine: 1 h
	ev("agent.claim", `{"role":"code"}`, "3 hours")
	ev("agent.expire", `{}`, "2 hours 30 minutes") // handed back
	ev("agent.claim", `{"role":"code"}`, "2 hours")
	ev("agent.complete", `{"role":"code","touched":["src/a.go","docs/x.md"],"usage":[{"kind":"cost","cost_usd":0.25,"input_tokens":1000,"output_tokens":100,"cache_write_tokens":1}]}`, "1 hour") // code: 1 h, docs/ unpredicted
	ev("pr.feedback", `{"source":"ci"}`, "50 minutes")
	ev("pr.merged", `{}`, "30 minutes")             // review: 30 min after the code hand-back
	ev("agent.claim", `{"role":"code"}`, "40 days") // outside the window
	ev("agent.release", `{"usage":[{"kind":"not_metered"},{"kind":"tokens","input_tokens":100,"output_tokens":10,"cache_read_tokens":5}]}`, "2 hours 10 minutes")
	ev("agent.release", `{"usage":[{"kind":"cost","cost_usd":9,"input_tokens":1}]}`, "40 days") // outside the window

	if code := get(bob, "/projects/"+p.ID+"/flow", nil); code != 404 {
		t.Fatalf("non-member: %d", code)
	}
	if code := get(alice, "/projects/"+p.ID+"/flow?days=9", nil); code != 400 {
		t.Fatalf("bad days: %d", code)
	}
	var f struct {
		Days       int
		Throughput struct {
			Total  int
			PerDay []struct {
				Day  string
				Done int
			} `json:"per_day"`
		}
		Refine, Code struct {
			Count      int
			MedianSecs *float64 `json:"median_secs"`
			HandedBack int      `json:"handed_back"`
		}
		Review struct {
			Count      int
			MedianSecs *float64 `json:"median_secs"`
		}
		Feedback    struct{ Tasks, Rounds int }
		Predictions struct{ Checked, Missed int }
		Usage       struct {
			Total struct {
				CostUSD     float64 `json:"cost_usd"`
				CostEntries int     `json:"cost_entries"`
				Tokens      int
				NotMetered  int `json:"not_metered"`
			}
			PerDay []struct{ Day string } `json:"per_day"`
		}
	}
	if code := get(alice, "/projects/"+p.ID+"/flow", &f); code != 200 {
		t.Fatalf("flow: %d", code)
	}
	approx := func(m *float64, want float64) bool { return m != nil && *m > want-5 && *m < want+5 }
	if f.Days != 7 || f.Throughput.Total != 1 || len(f.Throughput.PerDay) != 7 ||
		f.Refine.Count != 1 || !approx(f.Refine.MedianSecs, 3600) ||
		f.Code.Count != 1 || f.Code.HandedBack != 1 || !approx(f.Code.MedianSecs, 3600) ||
		f.Review.Count != 1 || !approx(f.Review.MedianSecs, 1800) ||
		f.Feedback.Tasks != 1 || f.Feedback.Rounds != 1 || f.Predictions.Checked != 1 || f.Predictions.Missed != 1 ||
		f.Usage.Total.CostUSD != 0.25 || f.Usage.Total.CostEntries != 1 || f.Usage.Total.Tokens != 1216 || f.Usage.Total.NotMetered != 1 ||
		len(f.Usage.PerDay) < 1 || len(f.Usage.PerDay) > 2 {
		t.Fatalf("flow: %+v", f)
	}
}
