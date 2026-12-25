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
	}, nil, nil, today)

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
	got := Rank([]store.QueueFactsRow{refine("vague", "a1", 0), refine("sugg", "a2", 1), code, refine("vague2", "a3", 0)}, nil, nil, time.Now())
	ranks := map[string]int{}
	for _, e := range got {
		ranks[e.Title] = e.Rank
	}
	if ranks["vague"] != 1 || ranks["vague2"] != 2 || ranks["code"] != 1 || ranks["sugg"] != 0 {
		t.Fatalf("ranks: %v", ranks)
	}
}

func TestNeedsApproval(t *testing.T) {
	prot := []string{"factory/db/migrations/", "auth-gateway", ".github/workflows"}
	for _, c := range []struct {
		blast   store.BlastRadius
		touches []string
		want    bool
	}{
		{store.BlastRadiusLow, []string{"storefront/components/"}, false},
		{store.BlastRadiusMedium, nil, false},
		{store.BlastRadiusHigh, nil, true},                                         // risky whatever it touches
		{store.BlastRadiusLow, []string{"factory/db/migrations/000016.sql"}, true}, // inside a protected dir
		{store.BlastRadiusLow, []string{"auth-gateway/internal/api"}, true},        // protected without slash
		{store.BlastRadiusLow, []string{"factory/"}, true},                         // contains a protected dir
		{store.BlastRadiusLow, []string{"./.github/workflows/ci.yml"}, true},       // ./ ignored
		{store.BlastRadiusLow, []string{"auth-gateway-docs/readme.md"}, false},     // boundary, not prefix
	} {
		if got := NeedsApproval(c.blast, c.touches, prot); got != c.want {
			t.Errorf("NeedsApproval(%s, %v) = %v, want %v", c.blast, c.touches, got, c.want)
		}
	}
}

func TestRankApprovalAndBlast(t *testing.T) {
	yes := pgtype.Bool{Bool: true, Valid: true}
	row := func(title string, b store.BlastRadius, awaiting bool) store.QueueFactsRow {
		return store.QueueFactsRow{Title: title, Priority: store.TaskPriorityHigh, Actionable: yes, Role: store.AgentRoleCode,
			StatusPosition: "a1", Position: "a" + title, BlastRadius: store.NullBlastRadius{BlastRadius: b, Valid: true}, AwaitingApproval: awaiting}
	}
	got := Rank([]store.QueueFactsRow{row("1", store.BlastRadiusMedium, false), row("2", store.BlastRadiusLow, false), row("3", store.BlastRadiusHigh, true)}, nil, nil, time.Now())
	if got[0].Title != "2" || got[1].Title != "1" || got[2].Rank != 0 || !slices.Equal(got[2].Reasons, []string{Approval}) {
		t.Fatalf("got %+v", got)
	}
}

func TestRankOverlap(t *testing.T) {
	yes := pgtype.Bool{Bool: true, Valid: true}
	row := func(title string, touches ...string) store.QueueFactsRow {
		return store.QueueFactsRow{Title: title, Priority: store.TaskPriorityHigh, Actionable: yes, Role: store.AgentRoleCode,
			StatusPosition: "a1", Position: "a" + title, Touches: touches}
	}
	got := Rank([]store.QueueFactsRow{row("1", "factory/internal/api/board.go"), row("2", "storefront/"), row("3")},
		[]string{"factory/internal/api/"}, nil, time.Now())
	if got[0].Title != "2" || got[1].Title != "3" || got[2].Rank != 0 || !slices.Equal(got[2].Reasons, []string{Overlap}) {
		t.Fatalf("got %+v", got)
	}
}

// Main-green gate (OSF-134, ADR-P10): what is claimable while a repo's main
// is green, red, exempt or not gated.
func TestRankMainGate(t *testing.T) {
	row := func(title, repo string, fixes bool) store.QueueFactsRow {
		return store.QueueFactsRow{Title: title, Priority: store.TaskPriorityHigh, Actionable: pgtype.Bool{Bool: true, Valid: true},
			Role: store.AgentRoleCode, StatusPosition: "a1", Position: "a1", IssueRepo: repo, FixesMain: fixes}
	}
	main := func(repo, state string) store.ProjectMainsRow {
		return store.ProjectMainsRow{FullName: repo, State: state, MainGate: true}
	}
	off := main("a/x", "failure")
	off.MainGate = false
	refine := row("refine", "a/x", false)
	refine.Role = store.AgentRoleRefine
	for _, c := range []struct {
		name  string
		task  store.QueueFactsRow
		mains []store.ProjectMainsRow
		want  string // the red repo holding it, "" = claimable
	}{
		{"green", row("t", "a/x", false), []store.ProjectMainsRow{main("a/x", "success")}, ""},
		{"pending", row("t", "a/x", false), []store.ProjectMainsRow{main("a/x", "pending")}, ""},
		{"never read", row("t", "a/x", false), []store.ProjectMainsRow{main("a/x", "")}, ""},
		{"red", row("t", "a/x", false), []store.ProjectMainsRow{main("a/x", "failure")}, "a/x"},
		{"red, fixes-main", row("t", "a/x", true), []store.ProjectMainsRow{main("a/x", "failure")}, ""},
		{"red, gate off", row("t", "a/x", false), []store.ProjectMainsRow{off}, ""},
		{"red, refining", refine, []store.ProjectMainsRow{main("a/x", "failure")}, ""},
		{"another repo red", row("t", "b/y", false), []store.ProjectMainsRow{main("a/x", "failure"), main("b/y", "success")}, ""},
		{"board task, only repo red", row("t", "", false), []store.ProjectMainsRow{main("a/x", "failure")}, "a/x"},
		{"board task, one of two red", row("t", "", false), []store.ProjectMainsRow{main("a/x", "failure"), main("b/y", "success")}, ""},
		{"board task, both red", row("t", "", false), []store.ProjectMainsRow{main("a/x", "failure"), main("b/y", "failure")}, "a/x"},
		{"board task, no repos", row("t", "", false), nil, ""},
	} {
		e := Rank([]store.QueueFactsRow{c.task}, nil, c.mains, time.Now())[0]
		if held := slices.Equal(e.Reasons, []string{MainRed}); e.MainRed != c.want || held != (c.want != "") || (e.Rank == 0) != held {
			t.Errorf("%s: rank %d reasons %v red %q, want red %q", c.name, e.Rank, e.Reasons, e.MainRed, c.want)
		}
	}

	// the fix goes first, even before an urgent task
	urgent := row("urgent", "a/x", false)
	urgent.Priority = store.TaskPriorityUrgent
	if got := Rank([]store.QueueFactsRow{urgent, row("fix", "a/x", true)}, nil, nil, time.Now()); got[0].Title != "fix" {
		t.Errorf("fixes-main ranked behind %s", got[0].Title)
	}
}

func TestOutside(t *testing.T) {
	got := Outside([]string{"src/a.js", "srcx/b.js", "README.md", "cart.js"}, []string{"src/", "cart.js"})
	if !slices.Equal(got, []string{"srcx/b.js", "README.md"}) {
		t.Fatalf("%v", got)
	}
}
