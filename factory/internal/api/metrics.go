package api

import (
	"cmp"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// runReport: one osf run of a ticket, claim to hand-back, as osf reports it
// (agent-runner.md, Run telemetry). Optional: older daemons, MCP and osf done
// send none. Stored as is in the hand-back's event detail.
type runReport struct {
	StartedAt  time.Time `json:"started_at"`
	DurationMS int64     `json:"duration_ms"`
	Attempts   int       `json:"attempts"` // agent runs; 0: it failed before the first
	Outcome    string    `json:"outcome"`  // done, or the release reason
	Model      string    `json:"model,omitempty"`
	CostUSD    *float64  `json:"cost_usd,omitempty"` // absent: no price known, not $0
}

// validate: "" or why r is rejected; nil (not sent) is fine.
func (r *runReport) validate() string {
	switch {
	case r == nil:
		return ""
	case r.StartedAt.IsZero():
		return "run.started_at is required"
	case r.DurationMS < 0 || r.Attempts < 0 || r.Attempts > 1000 || r.CostUSD != nil && *r.CostUSD < 0:
		return "run numbers must be non-negative, attempts at most 1000"
	case !slices.Contains([]string{"done", "needs_info", "blocked", "failed"}, r.Outcome):
		return "run.outcome must be done, needs_info, blocked or failed"
	case (clientInfo{Model: r.Model}).validate() != "":
		return "run.model must be a single line of at most 100 characters"
	}
	return ""
}

// withRun adds run to a hand-back's event detail when the daemon sent one.
func withRun(detail map[string]any, run *runReport) map[string]any {
	if run != nil {
		detail["run"] = run
	}
	return detail
}

const (
	metricsDefaultDays = 28
	metricsMaxDays     = 400 // about the default audit retention (13 months)
)

// parseSince: ?since= as a date (UTC midnight) or RFC 3339; "" = the last 28 days.
func parseSince(v string, now time.Time) (time.Time, string) {
	if v == "" {
		return now.UTC().Truncate(24*time.Hour).AddDate(0, 0, -metricsDefaultDays), ""
	}
	t, err := time.Parse(time.DateOnly, v)
	if err != nil {
		if t, err = time.Parse(time.RFC3339, v); err != nil {
			return t, "since must be a date (2026-12-01) or an RFC 3339 time"
		}
	}
	if t.After(now) || t.Before(now.AddDate(0, 0, -metricsMaxDays)) {
		return t, "since must be in the last 400 days"
	}
	return t.UTC(), ""
}

type stageMetric struct {
	Stage string   `json:"stage"`
	Count int      `json:"count"`
	P50   *float64 `json:"p50_secs"` // null: nothing finished this stage
	P90   *float64 `json:"p90_secs"`
}

type tokenMetric struct {
	TokenID        pgtype.UUID `json:"token_id"`
	Name           string      `json:"name"`
	Runs           int         `json:"runs"` // claims that ended: completed, released or expired
	Completed      int         `json:"completed"`
	Failed         int         `json:"failed"`  // released as failed
	Expired        int         `json:"expired"` // stopped responding
	FailureRate    float64     `json:"failure_rate"`
	FeedbackRounds int         `json:"feedback_rounds"`
	// from osf run's own report; null when no run sent one
	Reported    int      `json:"reported_runs"`
	AvgAttempts *float64 `json:"avg_attempts"`
	RunP50      *float64 `json:"run_p50_secs"`
	CostUSD     *float64 `json:"cost_usd"`

	attempts int
	runSecs  []float64
}

type reasonMetric struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type flowMetrics struct {
	Stages  []stageMetric
	Tokens  []*tokenMetric // by first appearance; the caller names and sorts them
	Reasons []reasonMetric // most frequent first
}

var metricStages = []string{"refine", "ready", "code", "review", "release"}

// computeMetrics walks each task's events (grouped by task, oldest first) and
// counts what happened at or after since. Stages, each measured where it ends:
//
//	refine   refining claim → its hand-back
//	ready    refined → first coding claim (approval and queue wait)
//	code     coding claim → its hand-back (one sample per pass)
//	review   last coding hand-back → PR merged
//	release  PR merged → released (MetricsEvents)
func computeMetrics(events []store.MetricsEventsRow, since time.Time) flowMetrics {
	secs := map[string][]float64{}
	reasons := map[string]int{}
	tokens := map[pgtype.UUID]*tokenMetric{}
	out := flowMetrics{Tokens: []*tokenMetric{}, Reasons: []reasonMetric{}}
	var task, coder pgtype.UUID
	var claimed, refined, coded, merged time.Time // zero: not in that state
	var role string
	for _, e := range events {
		if e.TaskID != task {
			task, coder, role = e.TaskID, pgtype.UUID{}, ""
			claimed, refined, coded, merged = time.Time{}, time.Time{}, time.Time{}, time.Time{}
		}
		at := e.CreatedAt.Time
		in := !at.Before(since)
		ends := func(stage string, start *time.Time) {
			if in && !start.IsZero() {
				secs[stage] = append(secs[stage], at.Sub(*start).Seconds())
			}
			*start = time.Time{}
		}
		token := func(id pgtype.UUID) *tokenMetric {
			t := tokens[id]
			if t == nil {
				t = &tokenMetric{TokenID: id}
				tokens[id] = t
				out.Tokens = append(out.Tokens, t)
			}
			return t
		}
		switch e.Action {
		case "agent.claim":
			if e.Role == "code" {
				ends("ready", &refined)
			}
			claimed, role = at, e.Role
		case "agent.complete":
			if role == e.Role {
				ends(e.Role, &claimed)
			}
			claimed = time.Time{}
			if e.Role == "refine" {
				refined = at
			} else {
				coded, coder = at, e.ActorID
			}
		case "agent.release", "agent.expire":
			claimed = time.Time{}
			if in && e.Action == "agent.release" {
				reasons[e.Reason]++
			}
		case "pr.feedback":
			if in && coder.Valid {
				token(coder).FeedbackRounds++
			}
		case "pr.merged":
			ends("review", &coded)
			merged = at
		}
		if e.Released {
			ends("release", &merged)
		}
		if !in || !e.ActorID.Valid || !slices.Contains([]string{"agent.complete", "agent.release", "agent.expire"}, e.Action) {
			continue
		}
		t := token(e.ActorID)
		t.Runs++
		switch {
		case e.Action == "agent.complete":
			t.Completed++
		case e.Action == "agent.expire":
			t.Expired++
		case e.Reason == "failed":
			t.Failed++
		}
		var run *runReport
		if json.Unmarshal(e.Run, &run) == nil && run != nil {
			t.Reported++
			t.attempts += run.Attempts
			t.runSecs = append(t.runSecs, float64(run.DurationMS)/1000)
			if run.CostUSD != nil {
				if t.CostUSD == nil {
					t.CostUSD = new(float64)
				}
				*t.CostUSD += *run.CostUSD
			}
		}
	}
	for _, s := range metricStages {
		out.Stages = append(out.Stages, stageMetric{s, len(secs[s]), percentile(secs[s], 0.5), percentile(secs[s], 0.9)})
	}
	for _, t := range out.Tokens {
		if t.Runs > 0 {
			t.FailureRate = float64(t.Failed+t.Expired) / float64(t.Runs)
		}
		if t.Reported > 0 {
			avg := float64(t.attempts) / float64(t.Reported)
			t.AvgAttempts = &avg
		}
		t.RunP50 = percentile(t.runSecs, 0.5)
	}
	for r, n := range reasons {
		out.Reasons = append(out.Reasons, reasonMetric{r, n})
	}
	slices.SortFunc(out.Reasons, func(a, b reasonMetric) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Reason, b.Reason))
	})
	return out
}

// percentile p (0-1) of xs, interpolated like Postgres' percentile_cont; nil
// when empty (no data, not zero time).
func percentile(xs []float64, p float64) *float64 {
	if len(xs) == 0 {
		return nil
	}
	xs = slices.Sorted(slices.Values(xs))
	pos := p * float64(len(xs)-1)
	lo, hi := xs[int(math.Floor(pos))], xs[int(math.Ceil(pos))]
	v := lo + (hi-lo)*(pos-math.Floor(pos))
	return &v
}

type weekMetric struct {
	Week string `json:"week"` // its Monday, UTC
	Done int32  `json:"done"`
}

// weekly folds tasks done per day into ISO weeks (from Monday), empty ones
// included. The first and the current week may be partial.
func weekly(days []store.FlowThroughputRow, since, now time.Time) (weeks []weekMetric, total int32) {
	monday := func(t time.Time) time.Time {
		t = t.UTC().Truncate(24 * time.Hour)
		return t.AddDate(0, 0, -(int(t.Weekday())+6)%7)
	}
	per := map[string]int32{}
	for _, d := range days {
		per[monday(d.Day.Time).Format(time.DateOnly)] += d.Done
		total += d.Done
	}
	for w := monday(since); !w.After(now); w = w.AddDate(0, 0, 7) {
		k := w.Format(time.DateOnly)
		weeks = append(weeks, weekMetric{k, per[k]})
	}
	return weeks, total
}

// getMetrics: GET /projects/{id}/metrics?since= (members): lead time per
// stage, tasks done per week, failure rate and feedback rounds per agent
// token, release reasons (audit.md, Metrics). Tokens are listed by name, not
// ranked, and without their owner: this measures the pipeline, not people.
// ponytail: computed on request like getFlow; a rollup when it gets slow.
func (s *Server) getMetrics(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
		return
	}
	now := time.Now().UTC()
	start, msg := parseSince(r.URL.Query().Get("since"), now)
	if badRequest(w, msg) {
		return
	}
	since := pgtype.Timestamptz{Time: start, Valid: true}
	events, err := s.Q.MetricsEvents(ctx, store.MetricsEventsParams{ProjectID: pid, Since: since})
	if s.boardErr(w, r, err, "") {
		return
	}
	m := computeMetrics(events, start)
	names, err := s.Q.MetricsTokens(ctx, pid)
	if s.boardErr(w, r, err, "") {
		return
	}
	for _, t := range m.Tokens {
		t.Name = "deleted token"
		if i := slices.IndexFunc(names, func(n store.MetricsTokensRow) bool { return n.ID == t.TokenID }); i >= 0 {
			t.Name = names[i].Name
		}
	}
	slices.SortFunc(m.Tokens, func(a, b *tokenMetric) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.TokenID.String(), b.TokenID.String()))
	})
	done, err := s.Q.FlowThroughput(ctx, store.FlowThroughputParams{ProjectID: pid, Since: since})
	if s.boardErr(w, r, err, "") {
		return
	}
	weeks, total := weekly(done, start, now)
	writeJSON(w, http.StatusOK, map[string]any{
		"since":           start,
		"stages":          m.Stages,
		"throughput":      map[string]any{"total": total, "per_week": weeks},
		"tokens":          m.Tokens,
		"release_reasons": m.Reasons,
	})
}
