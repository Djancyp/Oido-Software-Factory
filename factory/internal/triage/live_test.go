package triage

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Live probe against TypeSafe with synthetic tickets (build step 4):
//
//	TYPESAFE_API_KEY=… go test ./internal/triage -run TestLive -v
//
// Prints every answer and saves request/response pairs to testdata/live/
// for replay. Checks direction only (expected outcome above/below the
// thresholds), never exact probabilities.
func TestLive(t *testing.T) {
	key := os.Getenv("TYPESAFE_API_KEY")
	if key == "" {
		t.Skip("TYPESAFE_API_KEY not set")
	}
	c := &Client{BaseURL: "https://api.typesafe.ai", HTTP: &http.Client{Timeout: 60 * time.Second}}
	statuses := []Option{
		{ID: "ready", Name: "To do", Hint: "A clear bug report or feature request someone could start on now"},
		{ID: "info", Name: "Needs info", Hint: "A report that is missing steps to reproduce, the expected result, or what the user is asking for"},
	}
	tags := []Option{
		{ID: "bug", Name: "bug", Hint: "Something that used to work, or should work, is broken"},
		{ID: "feature", Name: "feature", Hint: "A request for new behaviour or a new capability"},
		{ID: "docs", Name: "docs", Hint: "Documentation is missing, wrong or unclear"},
	}
	existing := []Candidate{
		{ID: "login", Key: "OSF-1", Title: "Login fails with Google SSO", Description: "Clicking 'Sign in with Google' returns to the login page with no error. Started after the 2.3 release."},
		{ID: "export", Key: "OSF-2", Title: "Add CSV export to reports", Description: "Users want to download the monthly report as CSV."},
	}
	fresh := Current{StatusID: "ready", StatusCategory: "todo", Priority: "none", TagIDs: map[string]bool{}}

	type want struct {
		status   string // "" = no move expected
		tags     []string
		priority string // expected top level, "" = don't check, "-" = none
		dup      string
		noise    bool   // archived as not a work item
		act      string // "true" | "false" | "" = don't check (agent-queue.md)
		dep      string // expected blocked-by candidate key
	}
	// A sure duplicate is archived and nothing else is applied (decide.go).
	cases := []struct {
		title, desc string
		want        want
	}{
		{"Google sign-in loops back to login", "Since 2.3, SSO with Google just bounces me back to the sign-in screen. No error shown.", want{dup: "OSF-1"}},
		{"Export reports to CSV", "Please let us download reports as CSV files for Excel.", want{dup: "OSF-2"}},
		{"it doesn't work", "", want{status: "Needs info"}},
		{"Production database is dropping writes", "Since 09:10 UTC every order insert fails with a constraint error; customers can't check out.", want{tags: []string{"bug"}, priority: "urgent"}},
		{"Typo on pricing page", "'Anual' should be 'Annual' in the pricing table header.", want{tags: []string{"bug"}, priority: "low"}},
		{"Dark mode for the dashboard", "Would love a dark theme option, my eyes hurt at night.", want{tags: []string{"feature"}}},
		{"README install steps are outdated", "The README still says `npm install -g oido`, but the package was renamed.", want{tags: []string{"docs"}}},
		{"Webhook retries", "", want{status: "Needs info"}},
		{"Password reset email never arrives", "Requested a reset 3 times for a@b.c, nothing in inbox or spam. Expected an email within a minute.", want{tags: []string{"bug"}}},
		{"API docs show wrong auth header", "Docs say `X-Api-Key` but the API only accepts `Authorization: Bearer`. Copy-pasting the example fails.", want{tags: []string{"docs"}}},
		{"Add SAML login", "Enterprise customers need SAML SSO (Okta, Azure AD).", want{tags: []string{"feature"}}},
		{"Slow", "Page is slow", want{status: "Needs info"}},
		{"Security: session cookie lacks Secure flag", "The sid cookie is sent over http on the staging domain; it should be Secure and HttpOnly.", want{tags: []string{"bug"}}},
		{"Keyboard shortcut to create a task", "Pressing 'c' on the board could open the quick-add field.", want{tags: []string{"feature"}, priority: "low"}},
		{"test", "", want{noise: true}},
		{"this is cool", "", want{noise: true}},
		{"asdfgh", "", want{noise: true}},
		{"Can't log in with Google since last update", "Google login redirects to /login again. Other providers work.", want{dup: "OSF-1"}},
		// actionable and dependency (agent-queue.md step 3)
		{"Rename 'Anual' to 'Annual' on the pricing page", "In app/pricing/table.tsx the header says 'Anual'. Change it to 'Annual'. Done when the pricing page shows 'Annual'.", want{act: "true"}}, // no tag check: a copy fix reads as neither bug nor feature
		{"Make it better", "", want{status: "Needs info", act: "false"}},
		{"Add a date-range filter to the CSV report export", "Once CSV export exists, add from/to date pickers so users export only that range.", want{tags: []string{"feature"}, dep: "OSF-2"}},
	}
	dir := filepath.Join("testdata", "live")
	os.MkdirAll(dir, 0o755)
	misses := 0
	for i, tc := range cases {
		in := Input{Ticket: Ticket{Key: "OSF-9", Title: tc.title, Description: tc.desc, Source: Source("")}, Statuses: statuses, Tags: tags, Dups: existing}
		req := BuildRequest(in)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		res, raw, err := c.Ask(ctx, key, req)
		cancel()
		if err != nil {
			t.Fatalf("%q: %v", tc.title, err)
		}
		reqJSON, _ := json.MarshalIndent(req, "", "  ")
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("%02d.request.json", i)), reqJSON, 0o644)
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("%02d.response.json", i)), raw, 0o644)

		cur := fresh
		cur.Actionable = "" // judge it
		applied, suggested, err := Decide(in, cur, res.Answers, nil)
		if err != nil {
			t.Fatalf("%q: %v", tc.title, err)
		}
		got := map[string][]string{}
		for _, a := range append(applied, suggested...) {
			got[a.Kind] = append(got[a.Kind], a.Value+"/"+a.State)
		}
		t.Logf("%-45q model=%s status=%v tags=%v priority=%v dup=%v act=%v dep=%v", tc.title, res.Model, got[KindStatus], got[KindTag], got[KindPriority], got[KindDuplicate], got[KindActionable], got[KindDependency])
		for id, a := range res.Answers {
			if a.Noul != nil {
				t.Logf("    %-14s noul=%.2f", id, *a.Noul)
			} else {
				t.Logf("    %-14s %s %v", id, a.Choice, a.Probabilities)
			}
		}
		check := func(ok bool, what string) {
			if !ok {
				misses++
				t.Logf("    MISS: %s", what)
			}
		}
		has := func(kind, v string) bool {
			for _, g := range got[kind] {
				if len(g) > len(v) && g[:len(v)+1] == v+"/" {
					return true
				}
			}
			return false
		}
		check(has(KindNotTicket, "not a work item") == tc.want.noise, "not a ticket")
		if tc.want.noise {
			continue
		}
		if tc.want.status != "" {
			check(has(KindStatus, tc.want.status), "status "+tc.want.status)
		}
		for _, tag := range tc.want.tags {
			check(has(KindTag, tag), "tag "+tag)
		}
		if tc.want.priority == "-" {
			check(len(got[KindPriority]) == 0, "no priority")
		} else if tc.want.priority != "" {
			check(has(KindPriority, tc.want.priority), "priority "+tc.want.priority)
		}
		if tc.want.act != "" {
			check(has(KindActionable, tc.want.act), "actionable "+tc.want.act)
		}
		if tc.want.dep != "" {
			check(has(KindDependency, tc.want.dep), "dependency "+tc.want.dep)
		} else {
			check(len(got[KindDependency]) == 0, "no dependency")
		}
		if tc.want.dup != "" {
			check(has(KindDuplicate, tc.want.dup), "duplicate "+tc.want.dup)
		} else {
			check(len(got[KindDuplicate]) == 0, "no duplicate")
		}
	}
	t.Logf("%d misses over %d tickets", misses, len(cases))
}
