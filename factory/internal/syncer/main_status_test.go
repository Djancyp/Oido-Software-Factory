package syncer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestMainState(t *testing.T) {
	run := func(status, conclusion string) github.CheckRun {
		r := github.CheckRun{Status: status, HTMLURL: "u/" + conclusion}
		if conclusion != "" {
			r.Conclusion = &conclusion
		}
		return r
	}
	ok, bad, running := run("completed", "success"), run("completed", "failure"), run("in_progress", "")
	for _, c := range []struct {
		name       string
		runs       []github.CheckRun
		state, url string
	}{
		{"no checks", nil, "", ""},
		{"all green", []github.CheckRun{ok, run("completed", "skipped"), run("completed", "neutral")}, "success", ""},
		{"still running", []github.CheckRun{ok, running}, "pending", ""},
		{"one failed", []github.CheckRun{ok, bad}, "failure", "u/failure"},
		{"failed while others run", []github.CheckRun{running, bad}, "failure", "u/failure"},
		{"timed out", []github.CheckRun{run("completed", "timed_out")}, "failure", "u/timed_out"},
		{"cancelled", []github.CheckRun{ok, run("completed", "cancelled")}, "pending", ""},
	} {
		if state, url := mainState(c.runs); state != c.state || url != c.url {
			t.Errorf("%s: %q %q, want %q %q", c.name, state, url, c.state, c.url)
		}
	}
}

// Webhooks and the poll move repo_main_status green → red → (new push, still
// red) → green, whatever the event itself says.
// DATABASE_URL=... go test ./internal/syncer -run TestMainStatus
func TestMainStatus(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	n := time.Now().UnixNano()
	inst, repoID := n, n+1
	var user string
	if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&user); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", user)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repoID)
	p, err := store.New(pool).CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "MG", Key: "MG"})
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", p.ID, inst, repoID)

	var mu sync.Mutex
	sha, status, conclusion, reads := "sha1", "completed", "success", 0
	var branch string // last one asked for
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/token"):
			json.NewEncoder(w).Encode(map[string]any{"token": "t", "expires_at": time.Now().Add(time.Hour)})
		case strings.Contains(path, "/branches/"):
			_, branch, _ = strings.Cut(path, "/branches/")
			json.NewEncoder(w).Encode(map[string]any{"commit": map[string]any{"sha": sha}})
		case strings.HasSuffix(path, "/check-runs"):
			reads++
			cr := map[string]any{"name": "tests", "head_sha": sha, "status": status, "html_url": "https://ci/" + sha}
			if status == "completed" {
				cr["conclusion"] = conclusion
			}
			json.NewEncoder(w).Encode(map[string]any{"check_runs": []any{cr}})
		default: // GET /repositories/{id}
			json.NewEncoder(w).Encode(map[string]any{"default_branch": "main"})
		}
	}))
	defer srv.Close()
	s := New(pool, &github.Client{API: srv.URL, HTTP: srv.Client(), Tokens: &github.Tokens{GatewayURL: srv.URL, Secret: "x", HTTP: srv.Client()}})
	ci := func(newSHA, newStatus, newConclusion string) {
		mu.Lock()
		defer mu.Unlock()
		sha, status, conclusion = newSHA, newStatus, newConclusion
	}
	ev := func(key, headBranch string) {
		t.Helper()
		suite := map[string]any{"head_branch": headBranch, "head_sha": "x", "status": "completed", "conclusion": "success", "updated_at": time.Now()}
		payload := map[string]any{"repository": map[string]any{"id": repoID, "default_branch": "main"}, "check_suite": suite}
		if strings.HasPrefix(key, "check_run") {
			payload["check_run"] = map[string]any{"name": "tests", "head_sha": "x", "status": "completed", "conclusion": "success",
				"started_at": time.Now(), "check_suite": suite}
		}
		if err := s.HandleEvent(ctx, key, mustJSON(payload), ""); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}
	var since time.Time
	want := func(what, state, sha, url string) {
		t.Helper()
		var gotState, gotSHA, gotURL string
		if err := pool.QueryRow(ctx, "SELECT state, sha, url, since FROM repo_main_status WHERE project_id = $1", p.ID).Scan(&gotState, &gotSHA, &gotURL, &since); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if gotState != state || gotSHA != sha || gotURL != url {
			t.Fatalf("%s: %q %q %q, want %q %q %q", what, gotState, gotSHA, gotURL, state, sha, url)
		}
	}

	ev("check_suite.completed", "main")
	want("green", "success", "sha1", "")
	ci("sha2", "completed", "failure")
	before := reads
	ev("check_suite.completed", "some-pr") // not the base branch: not even read
	if want("another branch", "success", "sha1", ""); reads != before {
		t.Fatal("an event of another branch read GitHub")
	}
	ev("check_run.completed", "main") // the event says success; GitHub says the commit failed
	want("red", "failure", "sha2", "https://ci/sha2")
	redSince := since
	ci("sha3", "in_progress", "")
	ev("check_run.completed", "main")
	if want("fix pushed, still running", "failure", "sha2", "https://ci/sha2"); !since.Equal(redSince) {
		t.Fatalf("since moved while red: %v → %v", redSince, since)
	}

	// green arrives without a webhook: the poll reads it once it is 15 min old
	ci("sha3", "completed", "success")
	s.ReadMainsDue(ctx)
	want("read recently: not due", "failure", "sha2", "https://ci/sha2")
	exec("UPDATE repo_main_status SET updated_at = now() - interval '16 minutes' WHERE project_id = $1", p.ID)
	for range 50 { // other tests' projects may share the batch
		s.ReadMainsDue(ctx)
		var state string
		if pool.QueryRow(ctx, "SELECT state FROM repo_main_status WHERE project_id = $1", p.ID).Scan(&state); state == "success" {
			break
		}
	}
	if want("green by poll", "success", "sha3", ""); !since.After(redSince) {
		t.Fatal("since didn't move on green")
	}

	// a configured base branch is what agents start from, so that one counts
	exec("UPDATE project_repos SET base_branch = 'release/1' WHERE project_id = $1", p.ID)
	ci("rel1", "completed", "failure")
	ev("check_suite.completed", "main")
	want("main is no longer the base", "success", "sha3", "")
	ev("check_suite.completed", "release/1")
	want("base branch red", "failure", "rel1", "https://ci/rel1")
	if branch != "release/1" {
		t.Fatalf("read branch %q", branch)
	}
}
