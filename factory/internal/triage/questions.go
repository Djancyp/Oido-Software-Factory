package triage

// All question wording and thresholds live here (docs/architecture/triage.md):
// they are what gets audited and tuned. Jev answers judgments; decide.go maps
// them to actions.

import (
	"fmt"
	"unicode/utf8"
)

// Model is pinned: aliases move, and thresholds are tuned per version.
const Model = "jev-1.16.0"

// Thresholds. Noul starting points 0.7 / 0.3 (TypeSafe docs), Choice gated on
// the chosen option's probability, not confidence.
const (
	StatusApply   = 0.8 // P(chosen column) to move…
	StatusFit     = 0.7 // …and P(some column fits)
	StatusSuggest = 0.5
	FitNo         = 0.3 // below: no column fits, say nothing

	TagApply   = 0.8
	TagSuggest = 0.5

	PriorityApply   = 0.6 // P(top level), and only if the ticket is concrete:
	PrioritySuggest = 0.4
	ConcreteYes     = 0.7 // P(ticket describes a concrete problem/request)
	ConcreteNo      = 0.3

	DupArchive = 0.9 // local tasks only; linked tasks are only flagged
	DupSuggest = 0.6

	NotTicketArchive = 0.1 // P(work item) at or below: archive (local tasks only)
	NotTicketSuggest = 0.3 // below: suggest archiving

	// Ready for an agent (agent-queue.md). Only fills a blank actionable.
	// Tuned on 2026-12-25 from 39 suggestions: none was ever dismissed, and the 11
	// resolved between 0.7 and 0.8 were all accepted (triage.md).
	ActionableYes = 0.7 // at or above: actionable
	ActionableNo  = 0.3 // at or below: not actionable; between: suggest the nearer side

	// A wrong edge only delays work and Undo removes it. Past dependency
	// answers ran 0.77-0.99; 18 accepted, 1 dismissed (at 0.76).
	DepSuggest = 0.7
	DepApply   = 0.85
)

// Priority levels, least to most urgent; index = Score level.
var priorityLevels = []string{"low", "normal", "high", "urgent"}

var priorityCriteria = []string{
	"Nice to have: a cosmetic issue, an idea or a small improvement, and nobody is blocked",
	"Ordinary work: a feature request, or a bug with an easy workaround",
	"An important feature is broken or many users are affected, but there is a workaround and no data is at risk",
	"Production is down, data is being lost or corrupted, or a security hole is exposed",
}

// Clip limits keep a request well under the 32k-token per-question limit.
const (
	descRunes    = 8000
	dupDescRunes = 1000
)

// Ticket is the task as the model sees it: what a person triaging would read.
type Ticket struct {
	Key         string `json:"key"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
}

// Option is a hinted status or tag (ADR-T03).
type Option struct {
	ID, Name, Hint string
}

// Candidate is an older open task that may be the same ticket.
type Candidate struct {
	ID, Key, Title, Description string
}

type Input struct {
	Ticket   Ticket
	Statuses []Option
	Tags     []Option
	Dups     []Candidate
}

// Request/response of POST /v1/systemone (https://api.typesafe.ai/openapi.json).
type Request struct {
	Model     string              `json:"model"`
	State     any                 `json:"state"`
	Questions map[string]Question `json:"questions"`
}

type Question struct {
	Type         string `json:"type"`
	Instructions any    `json:"instructions"`
	Criteria     any    `json:"criteria,omitempty"`
}

type Response struct {
	Model   string            `json:"model"`
	Answers map[string]Answer `json:"answers"`
}

type Answer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
}

// Question ids (not sent to the model).
const (
	qStatus     = "status"
	qStatusFit  = "status_fits"
	qPriority   = "priority"
	qConcrete   = "concrete"
	qWorkItem   = "work_item"
	qActionable = "actionable"
)

func qTag(id string) string { return "tag_" + id }
func qDup(id string) string { return "dup_" + id }
func qDep(id string) string { return "dep_" + id }

// BuildRequest asks everything in one call (shared state, speculative
// fan-out): decide.go ignores what it doesn't need.
func BuildRequest(in Input) Request {
	t := in.Ticket
	t.Description = clip(t.Description, descRunes)
	qs := map[string]Question{
		qPriority: {
			Type:         "score",
			Instructions: "How urgent is the work `ticket` asks for?",
			Criteria:     priorityCriteria,
		},
		// Is it a ticket at all? Vague tickets are; placeholders are not.
		qWorkItem: {
			Type:         "noul",
			Instructions: "Is `ticket` a work item for the project?",
			Criteria: map[string]string{
				"true":  "It reports a problem, asks for a change or asks a question about the product, even if vaguely (\"crashes sometimes\", \"export?\")",
				"false": "It is a placeholder, a test entry or a remark with nothing to do (\"asdf\", \"hello\", \"nice work\")",
			},
		},
		// Companion Noul: a Score always picks a level, even for "test".
		qConcrete: {
			Type:         "noul",
			Instructions: "Does `ticket` describe a concrete problem or request?",
			Criteria: map[string]string{
				"true":  "It says what is wrong or what is wanted, so someone could judge how urgent it is",
				"false": "It is a placeholder, or too vague to tell what is wrong or wanted",
			},
		},
	}
	// Could an agent (or a new engineer) start without asking anything?
	qs[qActionable] = Question{
		Type:         "noul",
		Instructions: "Could an engineer start work on `ticket` without asking anyone a question, and tell when it is done?",
		Criteria: map[string]string{
			"true":  "It says what to change or what is broken, where, and what the result should be",
			"false": "Steps, the expected result, the scope or what is wanted are missing or unclear",
		},
	}
	if len(in.Statuses) > 0 {
		cols := map[string]string{}
		for _, o := range in.Statuses {
			cols[o.Name] = o.Hint
		}
		qs[qStatus] = Question{
			Type:         "choice",
			Instructions: "Which board column does `ticket` belong in?",
			Criteria:     cols,
		}
		// Companion Noul: a Choice always picks something (ADR-T04).
		qs[qStatusFit] = Question{
			Type: "noul",
			Instructions: map[string]any{
				"question": "Does `ticket` match the description of any column in `columns`?",
				"columns":  cols,
			},
		}
	}
	for _, o := range in.Tags {
		qs[qTag(o.ID)] = Question{
			Type: "noul",
			Instructions: map[string]any{
				"question": "Does `label.applies_to` describe `ticket`?",
				"label":    map[string]string{"name": o.Name, "applies_to": o.Hint},
			},
		}
	}
	for _, c := range in.Dups {
		qs[qDup(c.ID)] = Question{
			Type: "noul",
			Instructions: map[string]any{
				"question": "Does `ticket` report the same problem or request as `existing_ticket`?",
				"existing_ticket": Ticket{
					Key: c.Key, Title: c.Title, Description: clip(c.Description, dupDescRunes), Source: "already on the board",
				},
			},
			Criteria: map[string]string{
				"true":  "Fixing one ticket would also resolve the other",
				"false": "The tickets are about different problems, even if they touch the same part of the product",
			},
		}
		qs[qDep(c.ID)] = Question{
			Type: "noul",
			Instructions: map[string]any{
				"question": "Must `existing_ticket` be finished before work on `ticket` can start?",
				"existing_ticket": Ticket{
					Key: c.Key, Title: c.Title, Description: clip(c.Description, dupDescRunes), Source: "already on the board",
				},
			},
			Criteria: map[string]string{
				"true":  "`ticket` builds on, extends or needs something that `existing_ticket` adds or fixes",
				"false": "Both could be worked on at the same time, in any order",
			},
		}
	}
	return Request{Model: Model, State: map[string]any{"ticket": t}, Questions: qs}
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// Source describes where a ticket came from, for the state.
func Source(repo string) string {
	if repo == "" {
		return "created on the project board"
	}
	return fmt.Sprintf("GitHub issue in %s", repo)
}
