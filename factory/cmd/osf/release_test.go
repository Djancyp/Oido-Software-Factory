package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// osf run's release: blockers reach the factory; a blocked release the
// factory refuses is retried once as needs_info with its answer in the note.
func TestReleaseBlockers(t *testing.T) {
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		got = append(got, b)
		if b["reason"] == "blocked" && b["blockers"] == nil {
			http.Error(w, "name the blocking tickets (blockers, 1-20 task keys), or use needs_info", 400)
			return
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	c := newClient(config{URL: srv.URL, Token: "osf_x"})
	cl := claim{ClaimID: 7}
	cl.Task.ID, cl.Task.Key = "t", "OSF-5"
	o := runOpts{noNotify: true}

	release(c, o, cl, "blocked", "needs the API", strs([]any{"OSF-1", 2, "OSF-2"}), nil, time.Now())
	if len(got) != 1 || got[0]["reason"] != "blocked" || strings.Join(strs(got[0]["blockers"]), ",") != "OSF-1,OSF-2" {
		t.Fatalf("blocked with blockers: %+v", got)
	}

	got = nil
	release(c, o, cl, "blocked", "needs the API", nil, nil, time.Now())
	if len(got) != 2 || got[1]["reason"] != "needs_info" || got[1]["run"].(map[string]any)["outcome"] != "needs_info" || got[1]["blockers"] != nil ||
		!strings.Contains(got[1]["note"].(string), "needs the API") || !strings.Contains(got[1]["note"].(string), "name the blocking tickets") {
		t.Fatalf("refused blocked → needs_info retry: %+v", got)
	}

	got = nil
	release(c, o, cl, "failed", "x", nil, nil, time.Now())
	if len(got) != 1 || got[0]["blockers"] != nil {
		t.Fatalf("no blockers → field omitted: %+v", got)
	}
}
