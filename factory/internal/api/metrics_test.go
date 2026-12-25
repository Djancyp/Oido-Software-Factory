package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func near(got *float64, want float64) bool { return got != nil && math.Abs(*got-want) < 5 }

func TestPercentile(t *testing.T) {
	if percentile(nil, 0.5) != nil {
		t.Fatal("no data must be nil, not 0")
	}
	xs := []float64{40, 10, 30, 20}
	if p := percentile(xs, 0.5); *p != 25 {
		t.Fatalf("p50 %v", *p)
	}
	if p := percentile(xs, 0.9); math.Abs(*p-37) > 1e-9 {
		t.Fatalf("p90 %v", *p)
	}
	if xs[0] != 40 {
		t.Fatal("input reordered")
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC)
	if s, msg := parseSince("", now); msg != "" || s.Format(time.RFC3339) != "2026-11-27T00:00:00Z" {
		t.Fatalf("default: %v %q", s, msg)
	}
	for v, ok := range map[string]bool{
		"2026-12-01": true, "2026-12-01T10:00:00+02:00": true,
		"yesterday": false, "2027-01-01": false, "2020-01-01": false,
	} {
		if _, msg := parseSince(v, now); (msg == "") != ok {
			t.Errorf("%s: %q", v, msg)
		}
	}
}

func TestWeekly(t *testing.T) {
	day := func(d int, n int32) store.FlowThroughputRow {
		return store.FlowThroughputRow{Day: pgtype.Date{Time: time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC), Valid: true}, Done: n}
	}
	// Dec 7, 14 and 21 are Mondays; Dec 13 is a Sunday
	weeks, total := weekly([]store.FlowThroughputRow{day(9, 1), day(13, 2), day(21, 4)},
		time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 25, 13, 0, 0, 0, time.UTC))
	want := []weekMetric{{"2026-12-07", 3}, {"2026-12-14", 0}, {"2026-12-21", 4}}
	if total != 7 || len(weeks) != 3 || weeks[0] != want[0] || weeks[1] != want[1] || weeks[2] != want[2] {
		t.Fatalf("%v total %d", weeks, total)
	}
}

// The walk over events, without a database.
func TestComputeMetrics(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	id := func(b byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{b}, Valid: true} }
	a, b := id(1), id(2)
	var evs []store.MetricsEventsRow
	ev := func(task byte, tok pgtype.UUID, action, role string, hoursAgo float64) *store.MetricsEventsRow {
		evs = append(evs, store.MetricsEventsRow{TaskID: id(task), ActorID: tok, Action: action, Role: role, Run: json.RawMessage("null"),
			CreatedAt: pgtype.Timestamptz{Time: now.Add(-time.Duration(hoursAgo * float64(time.Hour))), Valid: true}})
		return &evs[len(evs)-1]
	}
	none := pgtype.UUID{}
	// task 10: refined before the window, claimed in it; one lost lease, one feedback round
	ev(10, a, "agent.claim", "refine", 60)
	ev(10, a, "agent.complete", "refine", 59)
	// ready: 19 h; the claim after the lost lease is a retry, not a sample
	ev(10, a, "agent.claim", "code", 40)
	ev(10, a, "agent.expire", "code", 39)
	ev(10, b, "agent.claim", "code", 38)
	// code: 2 h, then 4 h after the feedback
	ev(10, b, "agent.complete", "code", 36).Run = json.RawMessage(`{"duration_ms":7200000,"attempts":3,"outcome":"done","cost_usd":0.5}`)
	ev(10, none, "pr.feedback", "code", 35)
	ev(10, b, "agent.claim", "code", 34)
	ev(10, b, "agent.complete", "code", 30)
	// review: 1 h
	ev(10, none, "pr.merged", "code", 29)
	// release: 3 h; a plain move isn't one, and the second release is no new sample
	ev(10, none, "task.move", "code", 28)
	ev(10, none, "deploy.shipped", "code", 26).Released = true
	ev(10, none, "task.move", "code", 25).Released = true
	// task 11: state must not leak from task 10
	ev(11, none, "pr.merged", "code", 20)
	ev(11, b, "agent.claim", "code", 10)
	ev(11, b, "agent.release", "code", 9).Reason = "failed"
	ev(11, b, "agent.claim", "code", 8)
	ev(11, b, "agent.release", "code", 7).Reason = "needs_info"

	m := computeMetrics(evs, now.Add(-48*time.Hour))
	h := 3600.0
	for i, w := range []struct {
		stage    string
		n        int
		p50, p90 float64
	}{{"refine", 0, 0, 0}, {"ready", 1, 19 * h, 19 * h}, {"code", 2, 3 * h, 3.8 * h}, {"review", 1, h, h}, {"release", 1, 3 * h, 3 * h}} {
		s := m.Stages[i]
		if s.Stage != w.stage || s.Count != w.n || w.n == 0 && s.P50 != nil || w.n > 0 && (!near(s.P50, w.p50) || !near(s.P90, w.p90)) {
			got, _ := json.Marshal(s)
			t.Errorf("stage %s: %s", w.stage, got)
		}
	}
	if len(m.Tokens) != 2 {
		t.Fatalf("tokens: %d", len(m.Tokens))
	}
	if x := m.Tokens[0]; x.TokenID != a || x.Runs != 1 || x.Expired != 1 || x.FailureRate != 1 || x.Reported != 0 || x.AvgAttempts != nil || x.CostUSD != nil {
		t.Errorf("token a: %+v", x)
	}
	if x := m.Tokens[1]; x.TokenID != b || x.Runs != 4 || x.Completed != 2 || x.Failed != 1 || x.FailureRate != 0.25 || x.FeedbackRounds != 1 ||
		x.Reported != 1 || *x.AvgAttempts != 3 || !near(x.RunP50, 7200) || *x.CostUSD != 0.5 {
		t.Errorf("token b: %+v", x)
	}
	if len(m.Reasons) != 2 || m.Reasons[0] != (reasonMetric{"failed", 1}) || m.Reasons[1] != (reasonMetric{"needs_info", 1}) {
		t.Errorf("reasons: %v", m.Reasons)
	}
}

// GET /projects/{id}/metrics on a seeded project: the query, percentiles,
// per-token failure rate, and who may read it.
func TestMetrics(t *testing.T) {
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
		if user != "" {
			req.Header.Set("X-User-Id", user)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if out != nil {
			json.Unmarshal(rec.Body.Bytes(), out)
		}
		return rec.Code
	}
	var p struct{ ID string }
	req := httptest.NewRequest("POST", "/projects", strings.NewReader(`{"name":"Metrics"}`))
	req.Header.Set("X-User-Id", alice)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	json.Unmarshal(rec.Body.Bytes(), &p)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", p.ID)
	base := "/projects/" + p.ID + "/metrics"

	var empty struct {
		Tokens  []any
		Reasons []any `json:"release_reasons"`
		Stages  []struct {
			P50 *float64 `json:"p50_secs"`
		}
	}
	if code := get(alice, base, &empty); code != 200 || empty.Tokens == nil || empty.Reasons == nil || len(empty.Stages) != 5 || empty.Stages[0].P50 != nil {
		t.Fatalf("empty project: %d %+v", code, empty)
	}

	var task, tok, doneCol string
	scan := func(out *string, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(out); err != nil {
			t.Fatal(err)
		}
	}
	scan(&task, `INSERT INTO tasks (project_id, number, status_id, position, title)
		SELECT $1, 1, id, 'a', 'x' FROM board_statuses WHERE project_id = $1 ORDER BY position LIMIT 1 RETURNING id::text`, p.ID)
	scan(&tok, "INSERT INTO agent_tokens (project_id, user_id, name, hash) VALUES ($1, $2, 'laptop', sha256($3::text::bytea)) RETURNING id::text", p.ID, alice, p.ID)
	scan(&doneCol, "SELECT name FROM board_statuses WHERE project_id = $1 AND category = 'done' ORDER BY position LIMIT 1", p.ID)
	if _, err := pool.Exec(ctx, `UPDATE tasks SET completed_at = now(),
		status_id = (SELECT id FROM board_statuses WHERE project_id = $2 AND name = $3) WHERE id = $1`, task, p.ID, doneCol); err != nil {
		t.Fatal(err)
	}
	ev := func(action, detail, ago string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO audit_events (project_id, task_id, actor_kind, actor_id, actor_name, action, detail, created_at)
			VALUES ($1, $2, 'agent', $3, 'laptop · t', $4, $5, now() - $6::interval)`, p.ID, task, tok, action, detail, ago); err != nil {
			t.Fatal(err)
		}
	}
	ev("agent.claim", `{"role":"refine"}`, "50 hours")
	ev("agent.complete", `{"role":"refine"}`, "49 hours")
	ev("agent.claim", `{"role":"code"}`, "20 hours")
	ev("agent.release", `{"role":"code","reason":"failed","run":{"started_at":"2026-12-25T10:00:00Z","duration_ms":3600000,"attempts":2,"outcome":"failed"}}`, "19 hours")
	ev("agent.claim", `{"role":"code"}`, "18 hours")
	ev("agent.complete", `{"role":"code"}`, "16 hours") // no run: an older daemon
	ev("pr.feedback", `{"source":"ci"}`, "15 hours")
	ev("pr.merged", `{}`, "14 hours")
	ev("deploy.shipped", `{"environment":"staging","to":"On staging"}`, "13 hours")
	ev("task.move", `{"from":"Review","to":"`+doneCol+`"}`, "12 hours")

	if code := get("", base, nil); code != 401 {
		t.Fatalf("no session: %d", code)
	}
	if code := get(bob, base, nil); code != 404 {
		t.Fatalf("non-member: %d", code)
	}
	if code := get(alice, base+"?since=soon", nil); code != 400 {
		t.Fatalf("bad since: %d", code)
	}
	type result struct {
		Stages []struct {
			Stage string
			Count int
			P50   *float64 `json:"p50_secs"`
			P90   *float64 `json:"p90_secs"`
		}
		Throughput struct {
			Total   int
			PerWeek []weekMetric `json:"per_week"`
		}
		Tokens []struct {
			Name           string
			Runs           int
			FailureRate    float64  `json:"failure_rate"`
			FeedbackRounds int      `json:"feedback_rounds"`
			AvgAttempts    *float64 `json:"avg_attempts"`
		}
		Reasons []reasonMetric `json:"release_reasons"`
	}
	var m result
	if code := get(alice, base, &m); code != 200 {
		t.Fatalf("metrics: %d", code)
	}
	for i, hours := range []float64{1, 29, 2, 2, 2} { // refine, ready, code, review, release
		if s := m.Stages[i]; s.Count != 1 || !near(s.P50, hours*3600) || !near(s.P90, hours*3600) {
			t.Errorf("stage %s: %+v", s.Stage, s)
		}
	}
	if m.Throughput.Total != 1 || len(m.Throughput.PerWeek) < 4 {
		t.Errorf("throughput: %+v", m.Throughput)
	}
	if len(m.Tokens) != 1 || m.Tokens[0].Name != "laptop" || m.Tokens[0].Runs != 3 || math.Abs(m.Tokens[0].FailureRate-1.0/3) > 1e-9 ||
		m.Tokens[0].FeedbackRounds != 1 || m.Tokens[0].AvgAttempts == nil || *m.Tokens[0].AvgAttempts != 2 {
		t.Errorf("tokens: %+v", m.Tokens)
	}
	if len(m.Reasons) != 1 || m.Reasons[0] != (reasonMetric{"failed", 1}) {
		t.Errorf("reasons: %+v", m.Reasons)
	}

	// a window that starts after the refinement still measures the wait that began before it
	var short result
	since := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	if code := get(alice, base+"?since="+since, &short); code != 200 || short.Stages[0].Count != 0 || !near(short.Stages[1].P50, 29*3600) {
		t.Errorf("since: %d %+v", code, short.Stages)
	}
}
