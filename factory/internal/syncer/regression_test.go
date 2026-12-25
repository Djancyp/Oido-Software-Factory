package syncer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestPickCulprit(t *testing.T) {
	a, b, c := suspect{number: 3, sha: "aaa"}, suspect{number: 2, sha: "bbb"}, suspect{number: 1, sha: "ccc"} // newest first
	for _, tc := range []struct {
		name   string
		merges []suspect
		red    string
		want   int32
		exact  bool
		ok     bool
	}{
		{"red commit is a merge, not the newest", []suspect{a, b, c}, "bbb", 2, true, true},
		{"red commit is the newest merge", []suspect{a, b, c}, "aaa", 3, true, true},
		{"red commit is not a merge: newest is suspected", []suspect{a, b}, "zzz", 3, false, true},
		{"nothing merged since green", nil, "zzz", 0, false, false},
	} {
		got, exact, ok := pickCulprit(tc.merges, tc.red)
		if ok != tc.ok || exact != tc.exact || got.number != tc.want {
			t.Errorf("%s: #%d exact=%v ok=%v", tc.name, got.number, exact, ok)
		}
	}
}

// A merge turns main red: one urgent, fixes-main ticket naming the PR; the
// culprit task stays put; red again on a newer commit adds an event, not a
// ticket; a red nobody saw go green files nothing.
// DATABASE_URL=... go test ./internal/syncer -run TestRegression
func TestRegression(t *testing.T) {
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
	count := func(sql string, args ...any) (n int) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return n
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
	q := store.New(pool)
	p, err := q.CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "RG", Key: "RG"})
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", p.ID, inst, repoID)

	var mu sync.Mutex
	sha, conclusion := "sha1", "success"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/token"):
			json.NewEncoder(w).Encode(map[string]any{"token": "t", "expires_at": time.Now().Add(time.Hour)})
		case strings.Contains(path, "/branches/"):
			json.NewEncoder(w).Encode(map[string]any{"commit": map[string]any{"sha": sha}})
		case strings.HasSuffix(path, "/check-runs"):
			json.NewEncoder(w).Encode(map[string]any{"check_runs": []any{map[string]any{"name": "unit tests", "head_sha": sha, "status": "completed", "conclusion": conclusion, "html_url": "https://ci/" + sha}}})
		default:
			json.NewEncoder(w).Encode(map[string]any{"default_branch": "main"})
		}
	}))
	defer srv.Close()
	s := New(pool, &github.Client{API: srv.URL, HTTP: srv.Client(), Tokens: &github.Tokens{GatewayURL: srv.URL, Secret: "x", HTTP: srv.Client()}})
	ci := func(newSHA, newConclusion string) {
		t.Helper()
		mu.Lock()
		sha, conclusion = newSHA, newConclusion
		mu.Unlock()
		suite := map[string]any{"head_branch": "main", "head_sha": newSHA, "status": "completed", "conclusion": newConclusion, "updated_at": time.Now()}
		payload := map[string]any{"repository": map[string]any{"id": repoID, "default_branch": "main"}, "check_suite": suite}
		if err := s.HandleEvent(ctx, "check_suite.completed", mustJSON(payload), ""); err != nil {
			t.Fatal(err)
		}
	}
	regressions := func() int {
		return count("SELECT count(*) FROM regressions WHERE project_id = $1", p.ID)
	}

	ci("sha1", "failure") // first read ever: red before we saw green
	if regressions() != 0 {
		t.Fatal("a pre-existing red filed a ticket")
	}
	ci("sha1b", "success")

	status, err := q.FirstStatusFor(ctx, store.FirstStatusForParams{ProjectID: p.ID})
	if err != nil {
		t.Fatal(err)
	}
	num, err := q.NextTaskNumberByID(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	var taskID string
	if err := pool.QueryRow(ctx, "INSERT INTO tasks (project_id, number, status_id, position, title) VALUES ($1, $2, $3, 'a', 'Add login') RETURNING id::text", p.ID, num, status).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO task_pull_requests (task_id, project_id, github_repo_id, number, title, url, state, updated_at, merge_sha)
	      VALUES ($1, $2, $3, 7, 'RG-1 Add login', 'https://github.com/acme/app/pull/7', 'merged', now(), 'sha2')`, taskID, p.ID, repoID)

	ci("sha2", "failure") // the merge turned main red
	if regressions() != 1 {
		t.Fatalf("%d regressions after a red merge, want 1", regressions())
	}
	var ticket, title, desc, prio string
	if err := pool.QueryRow(ctx, `SELECT t.id::text, t.title, t.description, t.priority::text FROM regressions r JOIN tasks t ON t.id = r.ticket_id WHERE r.project_id = $1`, p.ID).Scan(&ticket, &title, &desc, &prio); err != nil {
		t.Fatal(err)
	}
	if title != "Regression: unit tests after RG-"+strconv.Itoa(int(num)) || prio != "urgent" || !strings.Contains(desc, "https://github.com/acme/app/pull/7") || !strings.Contains(desc, "https://ci/sha2") {
		t.Fatalf("ticket: %q %q\n%s", title, prio, desc)
	}
	if got := count(`SELECT count(*) FROM task_tags tt JOIN tags g ON g.id = tt.tag_id WHERE tt.task_id = $1 AND g.name IN ('regression', 'fixes-main')`, ticket); got != 2 {
		t.Fatalf("%d of the 2 tags", got)
	}
	if got := count("SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'regression.culprit'", taskID); got != 1 {
		t.Fatalf("culprit events: %d", got)
	}
	if got := count("SELECT count(*) FROM tasks WHERE id = $1 AND status_id = $2", taskID, status); got != 1 {
		t.Fatal("the culprit task was moved")
	}
	if got := count("SELECT count(*) FROM regression_culprits"); got < 1 {
		t.Fatal("no culprit stored")
	}

	ci("sha3", "failure") // a newer commit, same break
	if regressions() != 1 || count("SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'regression.repeat'", ticket) != 1 {
		t.Fatal("red again on a newer commit: want one ticket and one repeat event")
	}
	ci("sha3", "failure") // the same read again changes nothing
	if count("SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = 'regression.repeat'", ticket) != 1 {
		t.Fatal("a repeated read added another event")
	}
}
