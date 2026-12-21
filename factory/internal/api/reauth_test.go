package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Through the real routes, without a database: a request the gate lets pass
// reaches the handler, which answers 404 for the malformed project id.
func TestFreshLoginGate(t *testing.T) {
	const alice = "7f1c9f0e-6a43-4c0e-9d53-1f2f7c1b2a3d"
	do := func(maxAge time.Duration, user, method, path, age string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("X-User-Id", user)
		if age != "" {
			req.Header.Set("X-Login-Age", age)
		}
		rec := httptest.NewRecorder()
		(&Server{ReauthMaxAge: maxAge}).Routes().ServeHTTP(rec, req)
		return rec.Code, strings.TrimSpace(rec.Body.String())
	}

	gated := [][2]string{
		{"PUT", "/projects/x/repos/1"},
		{"PATCH", "/projects/x/repos/1"},
		{"POST", "/projects/x/repos/1/resync"},
		{"POST", "/projects/x/tasks/y/issue"},
	}
	for _, r := range gated {
		for _, c := range []struct {
			maxAge time.Duration
			age    string
			stale  bool
		}{
			{time.Hour, "0", false},
			{time.Hour, "3600", false},
			{time.Hour, "3601", true},
			{0, "28800", false}, // default 8h
			{0, "28801", true},
			{time.Hour, "9223372036", true}, // gateway's age for a legacy session
			{time.Hour, "", true},
			{time.Hour, "-1", true},
			{time.Hour, "junk", true},
		} {
			code, body := do(c.maxAge, alice, r[0], r[1], c.age)
			if c.stale && (code != http.StatusForbidden || body != "reauth_required") {
				t.Errorf("%v age %q max %v: %d %q, want 403 reauth_required", r, c.age, c.maxAge, code, body)
			}
			if !c.stale && code != http.StatusNotFound {
				t.Errorf("%v age %q max %v: %d %q, want it to reach the handler", r, c.age, c.maxAge, code, body)
			}
		}
		if code, _ := do(time.Hour, "", r[0], r[1], "0"); code != http.StatusUnauthorized {
			t.Errorf("%v signed out: %d, want 401", r, code)
		}
	}

	// Reads, board edits and giving access up work with any login age.
	for _, r := range [][2]string{
		{"GET", "/projects/x"},
		{"PATCH", "/projects/x/tasks/y"},
		{"DELETE", "/projects/x/repos/1"},
	} {
		if code, body := do(time.Hour, alice, r[0], r[1], "999999"); code != http.StatusNotFound {
			t.Errorf("%v with an old login: %d %q, want no gate", r, code, body)
		}
	}
}
