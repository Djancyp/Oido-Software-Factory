// Package queue decides which tasks an agent may take and in what order
// (docs/architecture/agent-queue.md, ADR-Q02/Q03). Pure: the facts come from
// store.QueueFacts; GET /ready and the claim endpoint both rank through Rank.
package queue

import (
	"slices"
	"strings"
	"time"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// DueSoon: a due date within this many days jumps ahead of undated work.
const DueSoon = 3

// Reasons a task in a Ready column is held back, in display order.
const (
	Blocked       = "blocked"     // a blocker isn't in a done column
	NoPriority    = "no_priority" // priority is none
	Unjudged      = "unjudged"    // actionable not set yet (triage or a person)
	NotActionable = "not_actionable"
	Suggestions   = "suggestions" // open disposition suggestions (not a ticket, duplicate, not actionable) to review
	Approval      = "approval"    // refined as risky: a person must approve
	Overlap       = "overlap"     // touches paths a coding agent is changing now
	MainRed       = "main_red"    // CI fails on the branch it would start from
)

// RedMain names the red repo that holds t back (ADR-P10), "" when none does.
// An issue task belongs to its issue's repo. A board task names no repo: it
// waits only when every repo of the project is red (with one repo, the usual
// case, when that one is). A fixes-main task is what turns main green, so it
// always passes, as does everything when the project's gate is off.
func RedMain(t store.QueueFactsRow, mains []store.ProjectMainsRow) string {
	if t.Role != store.AgentRoleCode || t.FixesMain {
		return ""
	}
	red := ""
	for _, m := range mains {
		isRed := m.MainGate && m.State == "failure"
		switch {
		case t.IssueRepo == m.FullName:
			if isRed {
				return m.FullName
			}
			return ""
		case t.IssueRepo != "":
		case !isRed:
			return ""
		case red == "":
			red = m.FullName
		}
	}
	return red
}

// NeedsApproval is the policy gate after refining (pipeline.md): high blast
// radius, or a touched path overlapping a protected one, needs a person's OK;
// anything else goes straight to the coding queue. Prefixes overlap when one
// starts the other at a path boundary, so "auth/" covers "auth/login.go" and
// "auth" covers "auth/x" but not "author.go".
func NeedsApproval(blast store.BlastRadius, touches, protected []string) bool {
	if blast == store.BlastRadiusHigh {
		return true
	}
	return Overlaps(touches, protected)
}

// Overlaps: some path in a lies inside one in b, or the other way round.
func Overlaps(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if within(x, y) || within(y, x) {
				return true
			}
		}
	}
	return false
}

// Outside lists the paths of changed that lie inside none of predicted:
// what a refinement didn't foresee.
func Outside(changed, predicted []string) []string {
	out := []string{}
	for _, c := range changed {
		if !slices.ContainsFunc(predicted, func(p string) bool { return within(c, p) }) {
			out = append(out, c)
		}
	}
	return out
}

// within: path a lies inside prefix b ("auth/x" in "auth"; "author" not).
func within(a, b string) bool {
	a, b = strings.TrimPrefix(a, "./"), strings.TrimSuffix(strings.TrimPrefix(b, "./"), "/")
	return b != "" && (a == b || strings.HasPrefix(a, b+"/"))
}

type Entry struct {
	store.QueueFactsRow
	Rank    int      `json:"rank,omitempty"` // 1 = next; 0 = held back
	Reasons []string `json:"reasons"`
	MainRed string   `json:"main_red,omitempty"` // the red repo behind reason main_red
}

// Gate lists why t can't be handed out; empty = ready. busy: paths coding
// agents hold right now; a coding task touching them waits, so two
// developers don't land in the same files (pipeline.md step 5). Refine columns feed
// refining agents, which make a ticket actionable and find its blockers, so
// they only wait for a person to review triage's suggestions. mains: the CI
// state of the project's repos (RedMain); nil skips that check.
func Gate(t store.QueueFactsRow, busy []string, mains []store.ProjectMainsRow) []string {
	r := []string{}
	if t.Role == store.AgentRoleRefine {
		if t.OpenSuggestions > 0 {
			r = append(r, Suggestions)
		}
		return r
	}
	if t.OpenBlockers > 0 {
		r = append(r, Blocked)
	}
	if t.Priority == store.TaskPriorityNone {
		r = append(r, NoPriority)
	}
	switch {
	case !t.Actionable.Valid:
		r = append(r, Unjudged)
	case !t.Actionable.Bool:
		r = append(r, NotActionable)
	}
	if t.OpenSuggestions > 0 {
		r = append(r, Suggestions)
	}
	if t.AwaitingApproval {
		r = append(r, Approval)
	}
	if Overlaps(t.Touches, busy) {
		r = append(r, Overlap)
	}
	if RedMain(t, mains) != "" {
		r = append(r, MainRed)
	}
	return r
}

// Rank returns ready tasks first, best first, then held-back ones by board
// order. Ranks count per role: each role has its own rank 1. Order: tasks
// tagged fixes-main (a broken base stops everyone), priority, due within DueSoon (earliest first), how many open tasks it unblocks, lower
// blast radius (unrefined counts as medium), column position, card position.
// Card position last means dragging a card up is the human override.
func Rank(facts []store.QueueFactsRow, busy []string, mains []store.ProjectMainsRow, today time.Time) []Entry {
	soon := today.AddDate(0, 0, DueSoon)
	due := func(t store.QueueFactsRow) (bool, time.Time) {
		return t.DueAt.Valid && !t.DueAt.Time.After(soon), t.DueAt.Time
	}
	out := make([]Entry, len(facts))
	for i, f := range facts {
		out[i] = Entry{QueueFactsRow: f, Reasons: Gate(f, busy, mains), MainRed: RedMain(f, mains)}
	}
	slices.SortStableFunc(out, func(a, b Entry) int {
		if ra, rb := len(a.Reasons) == 0, len(b.Reasons) == 0; ra != rb {
			if ra {
				return -1
			}
			return 1
		} else if ra {
			if a.FixesMain != b.FixesMain {
				if a.FixesMain {
					return -1
				}
				return 1
			}
			if c := prio(a.Priority) - prio(b.Priority); c != 0 {
				return c
			}
			da, ta := due(a.QueueFactsRow)
			db, tb := due(b.QueueFactsRow)
			switch {
			case da && !db:
				return -1
			case db && !da:
				return 1
			case da && db && !ta.Equal(tb):
				return ta.Compare(tb)
			}
			if c := int(b.Unblocks) - int(a.Unblocks); c != 0 {
				return c
			}
			if c := blast(a.BlastRadius) - blast(b.BlastRadius); c != 0 {
				return c // smaller change first
			}
		}
		if c := strings.Compare(a.StatusPosition, b.StatusPosition); c != 0 {
			return c
		}
		return strings.Compare(a.Position, b.Position)
	})
	next := map[store.AgentRole]int{}
	for i := range out {
		if len(out[i].Reasons) == 0 {
			next[out[i].Role]++
			out[i].Rank = next[out[i].Role]
		}
	}
	return out
}

// enum order = urgency (migration 000002)
func prio(p store.TaskPriority) int {
	return slices.Index([]store.TaskPriority{
		store.TaskPriorityUrgent, store.TaskPriorityHigh, store.TaskPriorityNormal, store.TaskPriorityLow, store.TaskPriorityNone,
	}, p)
}

func blast(b store.NullBlastRadius) int {
	if !b.Valid {
		return 1
	}
	return slices.Index([]store.BlastRadius{store.BlastRadiusLow, store.BlastRadiusMedium, store.BlastRadiusHigh}, b.BlastRadius)
}
