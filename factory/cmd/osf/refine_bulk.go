package main

// MCP refine_bulk (OSF-44): refine up to maxBulkRefine named tickets in one
// call. The whole input is checked first, with the factory's refine limits
// (agent.go refineBody.validate), so a bad call claims nothing. Then each
// ticket on its own: claim exactly that key (POST /agent/claim?role=refine&key=),
// hand the refinement back through the same /complete as a single refine,
// and record a per-ticket status. Not atomic: a failed ticket never stops the
// rest, and none is skipped silently. One claim at a time, never more.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const maxBulkRefine = 20

// Per-ticket statuses, stable: callers may switch on them.
const (
	bulkSuccess        = "success"
	bulkInvalidInput   = "invalid_input"   // the factory rejected the refinement (e.g. an unknown blocker key)
	bulkNotFound       = "not_found"       // no such ticket in the logged-in project
	bulkUnavailable    = "unavailable"     // not ready for refining (archived, not in a refine column, held back) or the claim failed
	bulkAlreadyHeld    = "already_held"    // another claim holds it
	bulkCompleteFailed = "complete_failed" // claimed, but the hand-back failed (lease lost, server error)
)

const refineBulkDoc = "Refine several tickets of this project in one call, without changing code: each is claimed by its exact key " +
	"(only a ticket ready for refining: in a refine column, not archived, not claimed, not held back), handed back like `complete` " +
	"on a refine claim, and reported on its own. tickets: 1-20 items {key, summary (the spec, 1-4000 chars), blast_radius (low|medium|high), " +
	"acceptance? (≤30, each 1-500 chars), touches? (≤50 repo-relative paths, 1-300 chars, no ..), blockers? (≤20 task keys), " +
	"priority? (urgent|high|normal|low), split? (≤10 {title 1-500 chars, description ≤100000 chars, attachments? (≤20 paths already attached to that ticket, carried onto the part)})}. No other fields; keys must be unique. " +
	"Invalid input fails the whole call before anything is claimed. Then a failed ticket does not stop the rest. Result: JSON " +
	"{requested, processed, succeeded, failed, results: [{key, status, summary?, error?}]}, status success or " +
	"invalid_input | not_found | unavailable | already_held | complete_failed. Refused while this server holds a ticket. " + refineRules

var (
	limited   = func(n int) map[string]any { return map[string]any{"type": "string", "maxLength": n} }
	limitList = func(item map[string]any, n int) map[string]any {
		return map[string]any{"type": "array", "items": item, "maxItems": n}
	}
	refineBulkSchema = obj(map[string]any{
		"tickets": map[string]any{"type": "array", "minItems": 1, "maxItems": maxBulkRefine, "items": obj(map[string]any{
			"key":          map[string]any{"type": "string", "pattern": `^[A-Za-z][A-Za-z0-9]{1,9}-[1-9][0-9]{0,8}$`},
			"summary":      limited(4000),
			"blast_radius": map[string]any{"type": "string", "enum": []string{"low", "medium", "high"}},
			"acceptance":   limitList(limited(500), 30),
			"touches":      limitList(limited(300), 50),
			"blockers":     limitList(str, 20),
			"priority":     map[string]any{"type": "string", "enum": []string{"urgent", "high", "normal", "low"}},
			"split": limitList(obj(map[string]any{"title": limited(500), "description": limited(100_000),
				"attachments": limitList(limited(512), 20)}, "title"), 10),
		}, "key", "summary", "blast_radius")},
	}, "tickets")
)

type bulkSplit struct {
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Attachments []string `json:"attachments,omitempty"` // paths attached to the refined ticket; the factory checks
}

// bulkItem: one ticket's refinement, the refine hand-back of complete plus
// its key. No code fields (branch, pr_url, touched, …): unknown fields fail.
type bulkItem struct {
	Key         string      `json:"key"`
	Summary     string      `json:"summary"`
	BlastRadius string      `json:"blast_radius"`
	Acceptance  []string    `json:"acceptance,omitempty"`
	Touches     []string    `json:"touches,omitempty"`
	Blockers    []string    `json:"blockers,omitempty"`
	Priority    string      `json:"priority,omitempty"`
	Split       []bulkSplit `json:"split,omitempty"`
}

type bulkResult struct {
	Key     string `json:"key"`
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"` // success: what happened
	Error   string `json:"error,omitempty"`   // failure: why, readable
}

type bulkReport struct {
	Requested int          `json:"requested"`
	Processed int          `json:"processed"`
	Succeeded int          `json:"succeeded"`
	Failed    int          `json:"failed"`
	Results   []bulkResult `json:"results"`
}

var bulkKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,9}-[1-9][0-9]{0,8}$`)

// parseRefineBulk checks the whole call; any problem is one error naming
// every bad item, and nothing is claimed.
func parseRefineBulk(raw json.RawMessage) ([]bulkItem, error) {
	var args struct {
		Tickets []json.RawMessage `json:"tickets"`
	}
	if err := strictDecode(raw, &args); err != nil {
		return nil, fmt.Errorf("invalid_input: arguments must be {\"tickets\": [...]}: %v", err)
	}
	switch n := len(args.Tickets); {
	case n == 0:
		return nil, errors.New("invalid_input: tickets must hold 1-20 items")
	case n > maxBulkRefine:
		return nil, fmt.Errorf("invalid_input: tickets holds %d items; at most %d per call", n, maxBulkRefine)
	}
	items := make([]bulkItem, len(args.Tickets))
	var problems []string
	seen := map[string]int{}
	for i, r := range args.Tickets {
		it := &items[i]
		msg := ""
		if err := strictDecode(r, it); err != nil {
			msg = err.Error()
		} else {
			it.Key = strings.ToUpper(strings.TrimSpace(it.Key))
			if j, dup := seen[it.Key]; dup && it.Key != "" {
				msg = fmt.Sprintf("duplicate key %s (also item %d)", it.Key, j+1)
			} else {
				seen[it.Key] = i
				msg = it.validate()
			}
		}
		if msg != "" {
			label := it.Key
			if label == "" {
				label = "?"
			}
			problems = append(problems, fmt.Sprintf("item %d (%s): %s", i+1, label, msg))
		}
	}
	if len(problems) > 0 {
		return nil, errors.New("invalid_input: nothing was claimed; fix these and call again:\n- " + strings.Join(problems, "\n- "))
	}
	return items, nil
}

// strictDecode: one JSON object, no unknown fields.
func strictDecode(raw json.RawMessage, v any) error {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return errors.New("missing")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	if d.More() {
		return errors.New("trailing data")
	}
	return nil
}

// validate mirrors the factory's refine checks (agent.go complete and
// refineBody.validate); "" = valid. The factory checks again.
func (it bulkItem) validate() string {
	runes := func(s string, lo, hi int) bool { n := utf8.RuneCountInString(s); return n >= lo && n <= hi }
	switch {
	case !bulkKeyRe.MatchString(it.Key):
		return fmt.Sprintf("key %q must be a ticket key like OSF-12", it.Key)
	case !runes(strings.TrimSpace(it.Summary), 1, 4000):
		return "summary must be 1-4000 characters"
	case !slices.Contains([]string{"low", "medium", "high"}, it.BlastRadius):
		return "blast_radius must be low, medium or high"
	case it.Priority != "" && !slices.Contains([]string{"urgent", "high", "normal", "low"}, it.Priority):
		return "priority must be urgent, high, normal or low"
	case len(it.Acceptance) > 30 || len(it.Blockers) > 20 || len(it.Split) > 10:
		return "at most 30 acceptance criteria, 20 blockers and 10 split tasks"
	case len(it.Touches) > 50:
		return "at most 50 touches"
	}
	for _, a := range it.Acceptance {
		if !runes(strings.TrimSpace(a), 1, 500) {
			return "each acceptance criterion must be 1-500 characters"
		}
	}
	for _, p := range it.Touches {
		if !runes(p, 1, 300) || strings.HasPrefix(p, "/") || slices.Contains(strings.Split(p, "/"), "..") {
			return "touches must be repo-relative paths of 1-300 characters, without .."
		}
	}
	for _, b := range it.Blockers {
		if !runes(strings.TrimSpace(b), 1, 30) {
			return "each blocker must be a task key"
		}
	}
	for _, p := range it.Split {
		if !runes(strings.TrimSpace(p.Title), 1, 500) || utf8.RuneCountInString(p.Description) > 100_000 {
			return "each split task needs a 1-500 character title and a description of at most 100000 characters"
		}
		if len(p.Attachments) > 20 || slices.ContainsFunc(p.Attachments, func(a string) bool { return a == "" || len(a) > 512 }) {
			return "each split task takes at most 20 attachments, each a path of 1-512 bytes"
		}
	}
	return ""
}

// body: the /complete payload of a refine claim.
func (it bulkItem) body() map[string]any {
	b := map[string]any{"summary": it.Summary, "blast_radius": it.BlastRadius}
	if len(it.Acceptance) > 0 {
		b["acceptance"] = it.Acceptance
	}
	if len(it.Touches) > 0 {
		b["touches"] = it.Touches
	}
	if len(it.Blockers) > 0 {
		b["blockers"] = it.Blockers
	}
	if it.Priority != "" {
		b["priority"] = it.Priority
	}
	if len(it.Split) > 0 {
		b["split"] = it.Split
	}
	return b
}

// refineBulk processes the items in order, one claim at a time, and returns
// the report as JSON text.
func (s *mcpServer) refineBulk(ctx context.Context, items []bulkItem) string {
	rep := bulkReport{Requested: len(items), Results: make([]bulkResult, 0, len(items))}
	for _, it := range items {
		var r bulkResult
		if err := ctx.Err(); err != nil { // shutting down: say so for each one left
			r = bulkResult{Key: it.Key, Status: bulkUnavailable, Error: "not attempted: " + err.Error()}
		} else {
			r = s.refineOne(ctx, it)
			rep.Processed++
		}
		if r.Status == bulkSuccess {
			rep.Succeeded++
		} else {
			rep.Failed++
		}
		rep.Results = append(rep.Results, r)
	}
	b, _ := json.MarshalIndent(rep, "", "  ")
	return string(b)
}

func (s *mcpServer) refineOne(ctx context.Context, it bulkItem) bulkResult {
	r := bulkResult{Key: it.Key}
	cl, err := s.c.claimKey(ctx, it.Key, clientInfo(s.runtime))
	switch {
	case isStatus(err, 404):
		r.Status, r.Error = bulkNotFound, apiMsg(err)
		return r
	case isStatus(err, 409):
		r.Status, r.Error = bulkAlreadyHeld, apiMsg(err)
		return r
	case errors.Is(err, errNothing):
		r.Status, r.Error = bulkUnavailable, it.Key+" is not ready for refining"
		return r
	case err != nil: // 422 (not ready for refining) or the claim itself failed
		r.Status, r.Error = bulkUnavailable, apiMsg(err)
		return r
	}
	if !strings.EqualFold(cl.Task.Key, it.Key) || cl.Role != "refine" { // never complete a ticket we didn't ask for
		err = fmt.Errorf("the factory handed out %s (role %s) instead of %s", cl.Task.Key, cl.Role, it.Key)
		r.Status, r.Error = bulkCompleteFailed, s.releaseFailed(ctx, cl, err)
		return r
	}
	err = s.c.complete(ctx, cl, it.body())
	switch {
	case err == nil:
		r.Status, r.Summary = bulkSuccess, it.Key+" refined and handed back"
	case isStatus(err, 410): // the claim is gone already: nothing to release
		r.Status, r.Error = bulkCompleteFailed, "lost the claim before handing back: "+apiMsg(err)
	case isStatus(err, 400):
		r.Status, r.Error = bulkInvalidInput, s.releaseFailed(ctx, cl, err)
	default:
		r.Status, r.Error = bulkCompleteFailed, s.releaseFailed(ctx, cl, err)
	}
	return r
}

// releaseFailed gives a claim back as failed with why in the note, so no
// ticket stays held; returns the readable error for the result.
func (s *mcpServer) releaseFailed(ctx context.Context, cl claim, cause error) string {
	msg := apiMsg(cause)
	note := "refine_bulk: hand-back failed: " + msg
	if r := []rune(note); len(r) > 4000 {
		note = string(r[:4000])
	}
	if err := s.c.release(ctx, cl, "failed", note, nil, nil, nil); err != nil && !isStatus(err, 410) {
		return msg + "; releasing it failed too (" + apiMsg(err) + "): its lease runs out on its own"
	}
	return msg + "; released as failed"
}

// apiMsg: the factory's message with its status, readable.
func apiMsg(err error) string {
	var a *apiError
	if errors.As(err, &a) {
		return fmt.Sprintf("%s (HTTP %d)", a.Msg, a.Status)
	}
	return err.Error()
}
