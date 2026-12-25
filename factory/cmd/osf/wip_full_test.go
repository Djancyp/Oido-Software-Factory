package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A 204 claim is errNothing with or without a reason; the reason is kept.
func TestClaimNothingReason(t *testing.T) {
	reason := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if reason != "" {
			w.Header().Set("X-Claim-Reason", reason)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	c := newClient(config{URL: srv.URL, Token: "osf_x"})
	for in, want := range map[string]string{"": "", "wip_full: In review": " (wip_full: In review)"} {
		reason = in
		_, err := c.claim(t.Context(), "code", nil, nil)
		if !errors.Is(err, errNothing) || whyNothing(err) != want {
			t.Errorf("reason %q: got %v, want %q", in, err, want)
		}
	}
}
