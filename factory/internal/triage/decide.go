package triage

// The truth table: Jev's answers in, actions out. Pure, so it's tested
// without a database or the API (decide_test.go).
//
// Lock rule (ADR-T05): triage only fills blanks a person hasn't touched —
// priority only while 'none', status only while the task is still in a
// 'todo' column, tags only added, never removed. A dismissed suggestion is
// never suggested again for that task.

import (
	"fmt"
	"strconv"
)

const (
	KindStatus     = "status"
	KindTag        = "tag"
	KindPriority   = "priority"
	KindDuplicate  = "duplicate"
	KindNotTicket  = "not_ticket" // archive: a placeholder, not a work item
	KindActionable = "actionable" // Value "true" | "false"; From "" = was not judged
	KindDependency = "dependency" // blocked by TargetID; applied only when sure (DepApply)

	StateApplied    = "applied"
	StateUndone     = "undone"
	StateOpen       = "open"
	StateAccepted   = "accepted"
	StateDismissed  = "dismissed"
	StateSuperseded = "superseded" // a refiner settled it (SupersedeTriageSuggestions)
)

// Action is one change triage made or suggests. TargetID: status, tag or
// original task id. Value: status/tag name, priority, or original's key.
// From: previous status id or priority, for undo.
type Action struct {
	Kind     string  `json:"kind"`
	TargetID string  `json:"target_id,omitempty"`
	Value    string  `json:"value"`
	From     string  `json:"from,omitempty"`
	P        float64 `json:"p"`
	State    string  `json:"state"`
}

// Key identifies what an action changes, to remember dismissals.
func (a Action) Key() string { return a.Kind + ":" + a.TargetID + ":" + a.Value }

// Current is the task as it is when triage applies (read under the lock).
type Current struct {
	StatusID       string
	StatusCategory string // todo | active | done
	Priority       string
	TagIDs         map[string]bool
	Linked         bool            // to a GitHub issue: archiving wouldn't close it
	Actionable     string          // "" (not judged), "true", "false"
	BlockerIDs     map[string]bool // existing blocked-by edges
}

// Decide maps answers to actions. A missing or malformed answer is an
// error, never read as "no".
// Suggest turns applied actions into open suggestions (auto-apply off).
func Suggest(as []Action) []Action {
	out := make([]Action, len(as))
	for i, a := range as {
		a.State = StateOpen
		out[i] = a
	}
	return out
}

func Decide(in Input, cur Current, ans map[string]Answer, dismissed map[string]bool) (applied, suggested []Action, err error) {
	add := func(a Action, apply bool) {
		if dismissed[a.Key()] {
			return
		}
		if apply {
			a.State = StateApplied
			applied = append(applied, a)
		} else {
			a.State = StateOpen
			suggested = append(suggested, a)
		}
	}

	// Not a ticket at all: archive (or suggest it), nothing else.
	work, err := noul(ans, qWorkItem)
	if err != nil {
		return nil, nil, err
	}
	if work < NotTicketSuggest {
		a := Action{Kind: KindNotTicket, Value: "not a work item", P: 1 - work}
		archive := work <= NotTicketArchive && !cur.Linked
		if !dismissed[a.Key()] {
			add(a, archive)
			return applied, suggested, nil
		}
	}

	// Duplicate next: an archived duplicate needs nothing else.
	var best *Candidate
	bestP := 0.0
	for i, c := range in.Dups {
		p, err := noul(ans, qDup(c.ID))
		if err != nil {
			return nil, nil, err
		}
		if p > bestP {
			best, bestP = &in.Dups[i], p
		}
	}
	if best != nil && bestP >= DupSuggest {
		a := Action{Kind: KindDuplicate, TargetID: best.ID, Value: best.Key, P: bestP}
		archive := bestP >= DupArchive && !cur.Linked
		add(a, archive)
		if archive && !dismissed[a.Key()] {
			return applied, suggested, nil
		}
	}

	if len(in.Statuses) > 0 && cur.StatusCategory == "todo" {
		fit, err := noul(ans, qStatusFit)
		if err != nil {
			return nil, nil, err
		}
		c, ok := ans[qStatus]
		if !ok || c.Choice == "" {
			return nil, nil, fmt.Errorf("triage: no answer for %q", qStatus)
		}
		var target *Option
		for i := range in.Statuses {
			if in.Statuses[i].Name == c.Choice {
				target = &in.Statuses[i]
			}
		}
		if target == nil {
			return nil, nil, fmt.Errorf("triage: unknown column %q", c.Choice)
		}
		p := c.Probabilities[c.Choice]
		if target.ID != cur.StatusID && fit >= FitNo && p >= StatusSuggest {
			add(Action{Kind: KindStatus, TargetID: target.ID, Value: target.Name, From: cur.StatusID, P: p},
				p >= StatusApply && fit >= StatusFit)
		}
	}

	for _, o := range in.Tags {
		p, err := noul(ans, qTag(o.ID))
		if err != nil {
			return nil, nil, err
		}
		if !cur.TagIDs[o.ID] && p >= TagSuggest {
			add(Action{Kind: KindTag, TargetID: o.ID, Value: o.Name, P: p}, p >= TagApply)
		}
	}

	if cur.Actionable == "" { // fill blanks only, like priority
		p, err := noul(ans, qActionable)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case p >= ActionableYes:
			add(Action{Kind: KindActionable, Value: "true", P: p}, true)
		case p <= ActionableNo:
			add(Action{Kind: KindActionable, Value: "false", P: 1 - p}, true)
		case p >= 0.5:
			add(Action{Kind: KindActionable, Value: "true", P: p}, false)
		default:
			add(Action{Kind: KindActionable, Value: "false", P: 1 - p}, false)
		}
	}

	for _, c := range in.Dups {
		p, err := noul(ans, qDep(c.ID))
		if err != nil {
			return nil, nil, err
		}
		if p >= DepSuggest && !cur.BlockerIDs[c.ID] && (best == nil || best.ID != c.ID || bestP < DupSuggest) {
			add(Action{Kind: KindDependency, TargetID: c.ID, Value: c.Key, P: p}, p >= DepApply)
		}
	}

	if cur.Priority == "none" {
		concrete, err := noul(ans, qConcrete)
		if err != nil {
			return nil, nil, err
		}
		s, ok := ans[qPriority]
		if !ok || len(s.Probabilities) != len(priorityLevels) {
			return nil, nil, fmt.Errorf("triage: no answer for %q", qPriority)
		}
		// The most likely level, not the mean: the mean hides two-peaked answers.
		top, topP := 0, -1.0
		for i := range priorityLevels {
			if p := s.Probabilities[strconv.Itoa(i)]; p > topP {
				top, topP = i, p
			}
		}
		if concrete >= ConcreteNo && topP >= PrioritySuggest {
			add(Action{Kind: KindPriority, Value: priorityLevels[top], From: cur.Priority, P: topP},
				concrete >= ConcreteYes && topP >= PriorityApply)
		}
	}
	return applied, suggested, nil
}

func noul(ans map[string]Answer, id string) (float64, error) {
	a, ok := ans[id]
	if !ok || a.Noul == nil {
		return 0, fmt.Errorf("triage: no answer for %q", id)
	}
	return *a.Noul, nil
}
