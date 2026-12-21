package api

import (
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/queue"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// getFlow: how work moves through the project (audit.md step 5, Flow).
// ?days=7 (default) or 30. Durations in seconds; medians over the window.
// ponytail: computed on request from the window's audit rows; a daily
// rollup table when big projects make this slow.
func (s *Server) getFlow(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
		return
	}
	days := 7
	switch r.URL.Query().Get("days") {
	case "", "7":
	case "30":
		days = 30
	default:
		badRequest(w, "days must be 7 or 30")
		return
	}
	now := time.Now().UTC()
	start := now.Truncate(24*time.Hour).AddDate(0, 0, 1-days) // whole UTC days, today included
	since := pgtype.Timestamptz{Time: start, Valid: true}

	done, err := s.Q.FlowThroughput(ctx, store.FlowThroughputParams{ProjectID: pid, Since: since})
	if s.boardErr(w, r, err, "") {
		return
	}
	perDay := map[string]int32{}
	for _, d := range done {
		perDay[d.Day.Time.Format(time.DateOnly)] = d.Done
	}
	type day struct {
		Day  string `json:"day"`
		Done int32  `json:"done"`
	}
	throughput := []day{}
	var total int32
	for d := start; !d.After(now); d = d.AddDate(0, 0, 1) {
		k := d.Format(time.DateOnly)
		throughput = append(throughput, day{k, perDay[k]})
		total += perDay[k]
	}

	claims, err := s.Q.FlowClaims(ctx, store.FlowClaimsParams{ProjectID: pid, Since: since})
	if s.boardErr(w, r, err, "") {
		return
	}
	work := map[string][]float64{}
	handedBack := map[string]int{}
	for _, c := range claims {
		if c.Outcome == "agent.complete" {
			work[c.Role] = append(work[c.Role], c.Secs)
		} else {
			handedBack[c.Role]++
		}
	}
	reviews, err := s.Q.FlowReviewWaits(ctx, store.FlowReviewWaitsParams{ProjectID: pid, Since: since})
	if s.boardErr(w, r, err, "") {
		return
	}
	fb, err := s.Q.FlowFeedback(ctx, store.FlowFeedbackParams{ProjectID: pid, Since: since})
	if s.boardErr(w, r, err, "") {
		return
	}
	rounds := 0
	for _, f := range fb {
		rounds += int(f.Rounds)
	}
	preds, err := s.Q.FlowPredictions(ctx, store.FlowPredictionsParams{ProjectID: pid, Since: since})
	if s.boardErr(w, r, err, "") {
		return
	}
	missed := 0
	for _, p := range preds {
		if len(queue.Outside(p.Touched, p.Predicted)) > 0 {
			missed++
		}
	}
	used, err := s.Q.FlowUsage(ctx, store.FlowUsageParams{ProjectID: pid, Since: since})
	if s.boardErr(w, r, err, "") {
		return
	}
	type usageDay struct { // days with agent runs only
		Day         string  `json:"day"`
		CostUSD     float64 `json:"cost_usd"`
		CostEntries int32   `json:"cost_entries"` // 0: no $ known, show none
		Tokens      int64   `json:"tokens"`
		NotMetered  int32   `json:"not_metered"`
	}
	usage := struct {
		Total  usageDay   `json:"total"`
		PerDay []usageDay `json:"per_day"`
	}{PerDay: []usageDay{}}
	for _, u := range used {
		d := usageDay{u.Day.Time.Format(time.DateOnly), u.CostUsd, u.CostEntries, u.Tokens, u.NotMetered}
		usage.PerDay = append(usage.PerDay, d)
		usage.Total.CostUSD += d.CostUSD
		usage.Total.CostEntries += d.CostEntries
		usage.Total.Tokens += d.Tokens
		usage.Total.NotMetered += d.NotMetered
	}
	stage := func(xs []float64, n int) map[string]any {
		return map[string]any{"count": len(xs), "median_secs": median(xs), "handed_back": n}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"days":        days,
		"since":       start,
		"throughput":  map[string]any{"total": total, "per_day": throughput},
		"refine":      stage(work["refine"], handedBack["refine"]),
		"code":        stage(work["code"], handedBack["code"]),
		"review":      map[string]any{"count": len(reviews), "median_secs": median(reviews)},
		"feedback":    map[string]any{"tasks": len(fb), "rounds": rounds},
		"predictions": map[string]any{"checked": len(preds), "missed": missed},
		"usage":       usage,
	})
}

// median of xs; nil when empty (no data, not zero time).
func median(xs []float64) *float64 {
	if len(xs) == 0 {
		return nil
	}
	xs = slices.Sorted(slices.Values(xs))
	m := xs[len(xs)/2]
	if len(xs)%2 == 0 {
		m = (xs[len(xs)/2-1] + m) / 2
	}
	return &m
}
