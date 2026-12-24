package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeFactory: the agent API refine_bulk talks to, scripted per key.
// claim: key → status (200 hands out a refine claim of that key, unless
// wrong names another); complete: task id → status. Records every call.
type fakeFactory struct {
	mu       sync.Mutex
	claim    map[string]int
	wrong    map[string]string // key → the key the factory hands out instead
	complete map[string]int
	calls    []string
	bodies   map[string]map[string]any // "complete id" / "release id" → body
}

func (f *fakeFactory) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, _ := io.ReadAll(r.Body)
	var body map[string]any
	json.Unmarshal(b, &body)
	switch {
	case r.URL.Path == "/agent/claim":
		key := r.URL.Query().Get("key")
		f.calls = append(f.calls, "claim "+r.URL.Query().Get("role")+" "+key)
		code, ok := f.claim[key]
		if key == "" { // claim_next: the rank-1 refine ticket
			code, key, ok = 200, "OSF-100", true
		}
		if !ok {
			code = 404
		}
		if code != 200 {
			http.Error(w, fmt.Sprintf("scripted %d for %s", code, key), code)
			return
		}
		got := key
		if f.wrong[key] != "" {
			got = f.wrong[key]
		}
		json.NewEncoder(w).Encode(map[string]any{"role": "refine", "task": map[string]any{"id": "id-" + got, "key": got, "title": "t"}, "heartbeat_secs": 600})
	case strings.HasPrefix(r.URL.Path, "/agent/claims/"):
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/agent/claims/"), "/")
		id, op := parts[0], parts[1]
		f.calls = append(f.calls, op+" "+id)
		f.bodies[op+" "+id] = body
		code := 204
		if op == "complete" {
			if c, ok := f.complete[id]; ok {
				code = c
			}
		}
		if code >= 300 {
			http.Error(w, fmt.Sprintf("scripted %d on %s", code, op), code)
			return
		}
		w.WriteHeader(code)
	default:
		http.NotFound(w, r)
	}
}

func newBulkTest(t *testing.T, f *fakeFactory) *mcpServer {
	t.Helper()
	if f.bodies == nil {
		f.bodies = map[string]map[string]any{}
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s := &mcpServer{c: newClient(config{URL: srv.URL, Token: "osf_test"}), ctx: ctx}
	t.Cleanup(s.drop)
	return s
}

func item(key string, extra ...string) string {
	return `{"key":"` + key + `","summary":"spec of ` + key + `","blast_radius":"low"` + strings.Join(extra, "") + `}`
}

func tickets(items ...string) json.RawMessage {
	return json.RawMessage(`{"tickets":[` + strings.Join(items, ",") + `]}`)
}

// Mixed input: every item reported on its own, in order; failures after a
// claim are released as failed (except a lost lease); nothing skipped.
func TestRefineBulkMixed(t *testing.T) {
	f := &fakeFactory{
		claim:    map[string]int{"OSF-1": 200, "OSF-3": 409, "OSF-4": 422, "OSF-5": 200, "OSF-6": 200, "OSF-7": 200, "OSF-8": 200, "OSF-9": 500, "OSF-10": 200},
		wrong:    map[string]string{"OSF-8": "OSF-99"},
		complete: map[string]int{"id-OSF-5": 500, "id-OSF-6": 410, "id-OSF-7": 400},
	}
	s := newBulkTest(t, f)
	txt, err := s.call("refine_bulk", tickets(
		item("OSF-1", `,"acceptance":["a"],"touches":["factory/"],"blockers":["OSF-2"],"priority":"high","split":[{"title":"part"}]`),
		item("osf-2"), // unknown here: not_found; lower case is fine
		item("OSF-3"), item("OSF-4"), item("OSF-5"), item("OSF-6"), item("OSF-7"), item("OSF-8"), item("OSF-9"),
		item("OSF-10"),
	))
	if err != nil {
		t.Fatal(err)
	}
	var rep bulkReport
	if err := json.Unmarshal([]byte(txt), &rep); err != nil {
		t.Fatalf("%v: %s", err, txt)
	}
	want := []struct{ key, status, err string }{
		{"OSF-1", bulkSuccess, ""},
		{"OSF-2", bulkNotFound, "scripted 404"},
		{"OSF-3", bulkAlreadyHeld, "scripted 409"},
		{"OSF-4", bulkUnavailable, "scripted 422"},
		{"OSF-5", bulkCompleteFailed, "scripted 500 on complete (HTTP 500); released as failed"},
		{"OSF-6", bulkCompleteFailed, "lost the claim"},
		{"OSF-7", bulkInvalidInput, "scripted 400 on complete (HTTP 400); released as failed"},
		{"OSF-8", bulkCompleteFailed, "handed out OSF-99"},
		{"OSF-9", bulkUnavailable, "scripted 500"},
		{"OSF-10", bulkSuccess, ""},
	}
	if rep.Requested != 10 || rep.Processed != 10 || rep.Succeeded != 2 || rep.Failed != 8 || len(rep.Results) != len(want) {
		t.Fatalf("counts: %s", txt)
	}
	for i, w := range want {
		r := rep.Results[i]
		if r.Key != w.key || r.Status != w.status || !strings.Contains(r.Error, w.err) || (w.status == bulkSuccess) != (r.Error == "") {
			t.Errorf("result %d: %+v, want %+v", i, r, w)
		}
		if w.status == bulkSuccess && r.Summary == "" {
			t.Errorf("result %d: success without a summary", i)
		}
	}
	// claims are exact-key refine claims; releases only for claimed-then-failed, never after a 410
	wantCalls := []string{
		"claim refine OSF-1", "complete id-OSF-1",
		"claim refine OSF-2", "claim refine OSF-3", "claim refine OSF-4",
		"claim refine OSF-5", "complete id-OSF-5", "release id-OSF-5",
		"claim refine OSF-6", "complete id-OSF-6",
		"claim refine OSF-7", "complete id-OSF-7", "release id-OSF-7",
		"claim refine OSF-8", "release id-OSF-99",
		"claim refine OSF-9",
		"claim refine OSF-10", "complete id-OSF-10",
	}
	if fmt.Sprint(f.calls) != fmt.Sprint(wantCalls) {
		t.Fatalf("calls:\n%v\nwant:\n%v", f.calls, wantCalls)
	}
	if b := f.bodies["release id-OSF-5"]; b["reason"] != "failed" || !strings.Contains(b["note"].(string), "scripted 500 on complete") {
		t.Fatalf("release note: %v", b)
	}
	// the refine hand-back goes through as complete's payload, no key, no code fields
	b := f.bodies["complete id-OSF-1"]
	if b["summary"] != "spec of OSF-1" || b["blast_radius"] != "low" || b["priority"] != "high" || b["key"] != nil ||
		fmt.Sprint(b["acceptance"], b["touches"], b["blockers"], b["split"]) != "[a] [factory/] [OSF-2] [map[title:part]]" {
		t.Fatalf("complete body: %v", b)
	}
	if cur, _ := s.holding(); cur != nil {
		t.Fatalf("still holding %s after refine_bulk", cur.Task.Key)
	}
}

// Bad input fails the whole call with one invalid_input error; nothing is claimed.
func TestRefineBulkInvalidInput(t *testing.T) {
	many := make([]string, maxBulkRefine+1)
	for i := range many {
		many[i] = item(fmt.Sprintf("OSF-%d", i+1))
	}
	max := many[:maxBulkRefine]
	cases := []struct {
		name string
		args json.RawMessage
		want string
	}{
		{"no tickets", json.RawMessage(`{}`), "1-20 items"},
		{"empty", tickets(), "1-20 items"},
		{"too many", tickets(many...), "21 items; at most 20"},
		{"not an array", json.RawMessage(`{"tickets":"OSF-1"}`), "arguments must be"},
		{"extra argument", json.RawMessage(`{"tickets":[` + item("OSF-1") + `],"force":true}`), "unknown field"},
		{"duplicate", tickets(item("OSF-1"), item("osf-1")), "duplicate key OSF-1 (also item 1)"},
		{"unknown field", tickets(item("OSF-1", `,"note":"x"`)), `unknown field "note"`},
		{"code field", tickets(item("OSF-1", `,"branch":"b"`)), `unknown field "branch"`},
		{"malformed key", tickets(item("OSF 1")), "must be a ticket key"},
		{"bare number", tickets(item("12")), "must be a ticket key"},
		{"no summary", tickets(`{"key":"OSF-1","blast_radius":"low"}`), "summary must be 1-4000"},
		{"long summary", tickets(`{"key":"OSF-1","blast_radius":"low","summary":"` + strings.Repeat("x", 4001) + `"}`), "summary must be 1-4000"},
		{"blast radius", tickets(`{"key":"OSF-1","summary":"s","blast_radius":"huge"}`), "blast_radius must be"},
		{"priority", tickets(item("OSF-1", `,"priority":"none"`)), "priority must be"},
		{"too many blockers", tickets(item("OSF-1", `,"blockers":[`+strings.Repeat(`"OSF-2",`, 20)+`"OSF-3"]`)), "20 blockers"},
		{"too many splits", tickets(item("OSF-1", `,"split":[`+strings.Repeat(`{"title":"t"},`, 10)+`{"title":"t"}]`)), "10 split"},
		{"split title", tickets(item("OSF-1", `,"split":[{"title":" "}]`)), "split task needs"},
		{"split description", tickets(item("OSF-1", `,"split":[{"title":"t","description":"`+strings.Repeat("x", 100_001)+`"}]`)), "split task needs"},
		{"touches escape", tickets(item("OSF-1", `,"touches":["../etc"]`)), "repo-relative"},
		{"too many touches", tickets(item("OSF-1", `,"touches":[`+strings.Repeat(`"a",`, 50)+`"a"]`)), "50 touches"},
		{"wrong type", tickets(`{"key":"OSF-1","summary":1,"blast_radius":"low"}`), "cannot unmarshal"},
		{"one bad among good", tickets(append(max[:19:19], item("OSF-50", `,"blast_radius":"x"`))...), "item 20 (OSF-50)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &fakeFactory{claim: map[string]int{}}
			s := newBulkTest(t, f)
			_, err := s.call("refine_bulk", c.args)
			if err == nil || !strings.HasPrefix(err.Error(), "invalid_input") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want invalid_input containing %q", err, c.want)
			}
			if len(f.calls) != 0 {
				t.Fatalf("claimed on bad input: %v", f.calls)
			}
		})
	}
	// exactly 20 is fine
	f := &fakeFactory{claim: map[string]int{}}
	s := newBulkTest(t, f)
	txt, err := s.call("refine_bulk", tickets(max...))
	if err != nil || !strings.Contains(txt, `"requested": 20`) || len(f.calls) != 20 {
		t.Fatalf("20 items: %v %d calls", err, len(f.calls))
	}
}

// refine_bulk refuses while a single-ticket claim is held, and leaves it
// and the single-ticket complete as they were.
func TestRefineBulkWhileHolding(t *testing.T) {
	f := &fakeFactory{claim: map[string]int{"OSF-1": 200}}
	s := newBulkTest(t, f)
	txt, err := s.call("claim_next", json.RawMessage(`{"role":"refine"}`))
	if err != nil || !strings.Contains(txt, "You are REFINING this ticket") || !strings.Contains(txt, "OSF-100") {
		t.Fatalf("claim_next: %v %q", err, txt)
	}
	if _, err := s.call("refine_bulk", tickets(item("OSF-1"))); err == nil || !strings.Contains(err.Error(), "already holding OSF-100: complete or release it first") {
		t.Fatalf("refine_bulk while holding: %v", err)
	}
	if cur, _ := s.holding(); cur == nil || cur.Task.Key != "OSF-100" {
		t.Fatal("refine_bulk dropped the held claim")
	}
	txt, err = s.call("complete", json.RawMessage(`{"summary":"spec","blast_radius":"medium"}`))
	if err != nil || txt != "OSF-100 handed back (complete)." {
		t.Fatalf("complete: %v %q", err, txt)
	}
	if b := f.bodies["complete id-OSF-100"]; b["summary"] != "spec" || b["blast_radius"] != "medium" {
		t.Fatalf("single complete body: %v", b)
	}
	if fmt.Sprint(f.calls) != "[claim refine  complete id-OSF-100]" {
		t.Fatalf("calls: %v", f.calls)
	}
	// with nothing held it runs
	if txt, err := s.call("refine_bulk", tickets(item("OSF-1"))); err != nil || !strings.Contains(txt, `"succeeded": 1`) {
		t.Fatalf("refine_bulk after complete: %v %q", err, txt)
	}
}

// Split parts carry attachments through to /complete; a path the parent lacks
// is the factory's 400, which is invalid_input for that ticket only.
func TestRefineBulkSplitAttachments(t *testing.T) {
	f := &fakeFactory{
		claim:    map[string]int{"OSF-1": 200, "OSF-2": 200},
		complete: map[string]int{"id-OSF-2": 400},
	}
	s := newBulkTest(t, f)
	txt, err := s.call("refine_bulk", tickets(
		item("OSF-1", `,"split":[{"title":"part","attachments":["specs/a.md","shots/b.png"]}]`),
		item("OSF-2", `,"split":[{"title":"part","attachments":["not/attached.md"]}]`),
	))
	if err != nil {
		t.Fatal(err)
	}
	var rep bulkReport
	if err := json.Unmarshal([]byte(txt), &rep); err != nil {
		t.Fatalf("%v: %s", err, txt)
	}
	if rep.Succeeded != 1 || rep.Results[0].Status != bulkSuccess || rep.Results[1].Status != bulkInvalidInput {
		t.Fatalf("report: %s", txt)
	}
	if got := fmt.Sprint(f.bodies["complete id-OSF-1"]["split"]); got != "[map[attachments:[specs/a.md shots/b.png] title:part]]" {
		t.Fatalf("split body: %s", got)
	}
	// shape is checked before anything is claimed
	for _, bad := range []string{`[""]`, `["` + strings.Repeat("x", 513) + `"]`, `[` + strings.Repeat(`"a",`, 20) + `"a"]`} {
		f := &fakeFactory{claim: map[string]int{}}
		s := newBulkTest(t, f)
		if _, err := s.call("refine_bulk", tickets(item("OSF-1", `,"split":[{"title":"t","attachments":`+bad+`}]`))); err == nil ||
			!strings.Contains(err.Error(), "at most 20 attachments") || len(f.calls) != 0 {
			t.Fatalf("bad attachments %.30s: %v, calls %v", bad, err, f.calls)
		}
	}
}

// tools/list documents refine_bulk with its limits.
func TestRefineBulkListed(t *testing.T) {
	s := &mcpServer{}
	res, _ := s.handle("tools/list", nil)
	b, _ := json.Marshal(res)
	var l struct {
		Tools []struct {
			Name        string
			Description string
			InputSchema struct {
				Required   []string
				Properties struct {
					Tickets struct {
						MinItems int `json:"minItems"`
						MaxItems int `json:"maxItems"`
						Items    struct {
							Required             []string
							AdditionalProperties bool `json:"additionalProperties"`
						}
					}
				}
			}
		}
	}
	json.Unmarshal(b, &l)
	for _, tl := range l.Tools {
		if tl.Name != "refine_bulk" {
			continue
		}
		tk := tl.InputSchema.Properties.Tickets
		if tk.MinItems != 1 || tk.MaxItems != 20 || tk.Items.AdditionalProperties || fmt.Sprint(tk.Items.Required) != "[key summary blast_radius]" ||
			!strings.Contains(tl.Description, "1-20 items") || !strings.Contains(tl.Description, "does not stop the rest") {
			t.Fatalf("refine_bulk schema: %+v", tl)
		}
		return
	}
	t.Fatal("refine_bulk not in tools/list")
}
