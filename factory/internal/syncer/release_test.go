package syncer

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Release lifecycle (OSF-127, board.md ADR-B09): merged != released. Where a
// merged PR moves its task, and when the linked issue closes, per close_on.
// DATABASE_URL=... go test ./internal/syncer -run TestReleaseLifecycle
func TestReleaseLifecycle(t *testing.T) {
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

	for i, tc := range []struct {
		name      string
		closeOn   string
		noOnMerge bool   // drop the seed's on_merge flag
		merged    string // column after the merge
		closed    bool   // issue closed right after the merge
	}{
		{name: "merge closes at once", closeOn: "merge", merged: "Released", closed: true},
		{name: "deploy waits for Released", closeOn: "deploy", merged: "Merged"},
		{name: "manual waits for Released", closeOn: "manual", merged: "Merged"},
		{name: "deploy without an on_merge column", closeOn: "deploy", noOnMerge: true, merged: "Released", closed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec := func(sql string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, sql, args...); err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
			}
			one := func(dst any, sql string, args ...any) {
				t.Helper()
				if err := pool.QueryRow(ctx, sql, args...).Scan(dst); err != nil {
					t.Fatalf("%s: %v", sql, err)
				}
			}
			n := time.Now().UnixNano()
			inst, repoID := n, n+1
			var user string
			one(&user, "INSERT INTO users (name) VALUES ('t') RETURNING id::text")
			defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", user)
			defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
			exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
			exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repoID)
			key := fmt.Sprintf("RL%c", 'A'+i)
			p, err := store.New(pool).CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "Release " + key, Key: key})
			if err != nil {
				t.Fatal(err)
			}
			exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id, issues_sync) VALUES ($1, $2, $3, true)", p.ID, inst, repoID)
			exec("UPDATE projects SET close_on = $2 WHERE id = $1", p.ID, tc.closeOn)
			if tc.noOnMerge {
				exec("UPDATE board_statuses SET on_merge = false WHERE project_id = $1", p.ID)
			}

			gh := &fakeGitHub{repoID: repoID, issues: map[int]*github.Issue{}, labels: map[string]string{}, clock: time.Now().Add(-time.Hour)}
			srv := httptest.NewServer(http.HandlerFunc(gh.handler))
			defer srv.Close()
			s := New(pool, &github.Client{API: srv.URL, HTTP: srv.Client(), Tokens: &github.Tokens{GatewayURL: srv.URL, Secret: "x", HTTP: srv.Client()}})
			pushAll := func() {
				t.Helper()
				for {
					ok, err := s.PushOne(ctx)
					if err != nil {
						t.Fatalf("push: %v", err)
					}
					if !ok {
						return
					}
				}
			}
			closes := func() (c int) {
				gh.mu.Lock()
				defer gh.mu.Unlock()
				for _, p := range gh.patches {
					if strings.Contains(p, `"state":"closed"`) {
						c++
					}
				}
				return
			}
			issueState := func() string { gh.mu.Lock(); defer gh.mu.Unlock(); return gh.issues[1].State }

			// a task linked to issue #1
			if err := s.ApplyIssue(ctx, repoID, gh.set(1, func(is *github.Issue) { is.Title = "Export" }), "opened"); err != nil {
				t.Fatal(err)
			}
			var taskID string
			var num int
			one(&taskID, "SELECT task_id::text FROM task_github WHERE github_repo_id = $1 AND issue_number = 1", repoID)
			one(&num, "SELECT number FROM tasks WHERE id = $1", taskID)
			column := func() (name string) {
				one(&name, "SELECT s.name FROM tasks t JOIN board_statuses s ON s.id = t.status_id WHERE t.id = $1", taskID)
				return
			}
			moveTo := func(name string) { // a person's move: the outbox trigger path
				t.Helper()
				exec(`UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = $2), position = 'zz' WHERE id = $3`, p.ID, name, taskID)
			}
			moveTo("Review")
			pr := func(number int) github.PullRequest {
				pr := github.PullRequest{Number: number, Title: fmt.Sprintf("%s-%d export", key, num), HTMLURL: "https://x/pull", State: "closed", Merged: true, UpdatedAt: time.Now()}
				pr.Head.Ref = "x"
				return pr
			}

			// merged
			if err := s.ApplyPullRequest(ctx, repoID, pr(10)); err != nil {
				t.Fatal(err)
			}
			pushAll()
			if got := column(); got != tc.merged {
				t.Fatalf("after merge: column %q, want %q", got, tc.merged)
			}
			if want := map[bool]string{true: "closed", false: "open"}[tc.closed]; issueState() != want {
				t.Fatalf("after merge: issue %s, want %s", issueState(), want)
			}
			if tc.closed {
				if closes() != 1 {
					t.Fatalf("issue closed %d times", closes())
				}
				return
			}

			// on through the release columns: the issue stays open until Released
			moveTo("On staging")
			pushAll()
			if err := s.ApplyPullRequest(ctx, repoID, pr(11)); err != nil { // a later merge doesn't pull it back
				t.Fatal(err)
			}
			if got := column(); got != "On staging" || issueState() != "open" || closes() != 0 {
				t.Fatalf("on staging: column %q, issue %s, %d closes", got, issueState(), closes())
			}
			moveTo("QA passed")
			pushAll()
			if issueState() != "open" || closes() != 0 {
				t.Fatalf("QA passed: issue %s, %d closes", issueState(), closes())
			}
			moveTo("Released")
			pushAll()
			if issueState() != "closed" || closes() != 1 {
				t.Fatalf("released: issue %s, %d closes", issueState(), closes())
			}
			// idempotent: queued again (any path) the push finds nothing to change
			exec("SELECT github_enqueue($1)", taskID)
			pushAll()
			if err := s.ApplyPullRequest(ctx, repoID, pr(12)); err != nil {
				t.Fatal(err)
			}
			pushAll()
			if closes() != 1 || column() != "Released" {
				t.Fatalf("after re-push: %d closes, column %q", closes(), column())
			}
		})
	}
}
