package queue

import (
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestRank(t *testing.T) {
	today := time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC)
	yes := pgtype.Bool{Bool: true, Valid: true}
	day := func(d int) pgtype.Date { return pgtype.Date{Time: today.AddDate(0, 0, d), Valid: true} }
	f := func(title string, p store.TaskPriority, pos string, mod func(*store.QueueFactsRow)) store.QueueFactsRow {
		r := store.QueueFactsRow{Title: title, Priority: p, Actionable: yes, StatusPosition: "a1", Position: pos, Role: store.AgentRoleCode}
		if mod != nil {
			mod(&r)
		}
		return r
	}
	got := Rank([]store.QueueFactsRow{
		f("normal-top", store.TaskPriorityNormal, "a1", nil),
		f("blocked-urgent", store.TaskPriorityUrgent, "a0", func(r *store.QueueFactsRow) { r.OpenBlockers = 1 }),
		f("high-late", store.TaskPriorityHigh, "a2", func(r *store.QueueFactsRow) { r.DueAt = day(30) }),
		f("high-unblocks", store.TaskPriorityHigh, "a3", func(r *store.QueueFactsRow) { r.Unblocks = 2 }),
		f("high-due-soon", store.TaskPriorityHigh, "a4", func(r *store.QueueFactsRow) { r.DueAt = day(3) }),
		f("high-overdue", store.TaskPriorityHigh, "a5", func(r *store.QueueFactsRow) { r.DueAt = day(-1) }),
		f("normal-second", store.TaskPriorityNormal, "a6", nil),
		f("unjudged", store.TaskPriorityUrgent, "a7", func(r *store.QueueFactsRow) { r.Actionable = pgtype.Bool{} }),
		f("vague-noprio-sugg", store.TaskPriorityNone, "a8", func(r *store.QueueFactsRow) {
			r.Actionable = pgtype.Bool{Valid: true}
			r.OpenSuggestions = 1
		}),
	}, today)

	var titles []string
	for _, e := range got {
		titles = append(titles, e.Title)
	}
	want := []string{
		"high-overdue", "high-due-soon", "high-unblocks", "high-late", "normal-top", "normal-second",
		"blocked-urgent", "unjudged", "vague-noprio-sugg", // held back, board order
	}
	if !slices.Equal(titles, want) {
		t.Fatalf("order:\n got %v\nwant %v", titles, want)
	}
	for i, e := range got {
		if wantRank := i + 1; i >= 6 {
			wantRank = 0
			if e.Rank != wantRank {
				t.Errorf("%s rank %d, want 0", e.Title, e.Rank)
			}
		} else if e.Rank != wantRank {
			t.Errorf("%s rank %d, want %d", e.Title, e.Rank, wantRank)
		}
	}
	if r := got[8].Reasons; !slices.Equal(r, []string{NoPriority, NotActionable, Suggestions}) {
		t.Errorf("reasons: %v", r)
	}
	if r := got[6].Reasons; !slices.Equal(r, []string{Blocked}) {
		t.Errorf("blocked reasons: %v", r)
	}
}

// Refine columns: only open suggestions hold a task back, and ranks count
// separately from code columns.
func TestRankRefine(t *testing.T) {
	refine := func(title, pos string, sugg int32) store.QueueFactsRow {
		return store.QueueFactsRow{Title: title, Priority: store.TaskPriorityNone, Role: store.AgentRoleRefine,
			StatusPosition: "a0", Position: pos, OpenSuggestions: sugg, OpenBlockers: 1}
	}
	code := store.QueueFactsRow{Title: "code", Priority: store.TaskPriorityHigh, Role: store.AgentRoleCode,
		Actionable: pgtype.Bool{Bool: true, Valid: true}, StatusPosition: "a1", Position: "a1"}
	got := Rank([]store.QueueFactsRow{refine("vague", "a1", 0), refine("sugg", "a2", 1), code, refine("vague2", "a3", 0)}, time.Now())
	ranks := map[string]int{}
	for _, e := range got {
		ranks[e.Title] = e.Rank
	}
	if ranks["vague"] != 1 || ranks["vague2"] != 2 || ranks["code"] != 1 || ranks["sugg"] != 0 {
		t.Fatalf("ranks: %v", ranks)
	}
}
