package syncer

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// fakeGitHub is an in-memory GitHub (issues + labels of one repo) that also
// serves the gateway's token endpoint.
type fakeGitHub struct {
	mu      sync.Mutex
	repoID  int64
	issues  map[int]*github.Issue
	labels  map[string]string
	patches []string
	fail    int // next N issue PATCHes answer 500
	clock   time.Time

	parents  map[string]string // commit → parent, for the compare API (deploy signals)
	compares int
}

// compare answers GET /compare/{base}...{head} from parents: identical,
// ahead (base is an ancestor of head), behind, diverged; ok=false when a
// commit is unknown.
func (f *fakeGitHub) compare(base, head string) (status string, ok bool) {
	known := func(c string) bool { _, ok := f.parents[c]; return ok }
	if !known(base) || !known(head) {
		return "", false
	}
	reaches := func(from, to string) bool {
		for c := from; c != ""; c = f.parents[c] {
			if c == to {
				return true
			}
		}
		return false
	}
	switch {
	case base == head:
		return "identical", true
	case reaches(head, base):
		return "ahead", true
	case reaches(base, head):
		return "behind", true
	}
	return "diverged", true
}

func (f *fakeGitHub) tick() time.Time { f.clock = f.clock.Add(time.Second); return f.clock }

func (f *fakeGitHub) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	if strings.HasPrefix(p, "/internal/") {
		fmt.Fprint(w, `{"token":"t","expires_at":"2099-01-01T00:00:00Z"}`)
		return
	}
	base := fmt.Sprintf("/repositories/%d", f.repoID)
	body, _ := io.ReadAll(r.Body)
	var num int
	switch {
	case r.Method == "GET" && strings.HasPrefix(p, base+"/compare/"):
		f.compares++
		b, h, _ := strings.Cut(strings.TrimPrefix(p, base+"/compare/"), "...")
		st, ok := f.compare(b, h)
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, 404)
			return
		}
		fmt.Fprintf(w, `{"status":%q}`, st)
	case r.Method == "GET" && p == base+"/issues":
		var out []github.Issue
		for _, is := range f.issues {
			out = append(out, *is)
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "POST" && p == base+"/labels":
		var l github.Label
		json.Unmarshal(body, &l)
		if _, ok := f.labels[l.Name]; ok {
			http.Error(w, `{"message":"exists"}`, 422)
			return
		}
		f.labels[l.Name] = l.Color
		w.WriteHeader(201)
		fmt.Fprint(w, "{}")
	case r.Method == "POST" && p == base+"/issues":
		var in github.IssuePatch
		json.Unmarshal(body, &in)
		n := len(f.issues) + 100
		is := &github.Issue{Number: n, NodeID: fmt.Sprint("N", n), State: "open", UpdatedAt: f.tick()}
		f.apply(is, in)
		f.issues[n] = is
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(is)
	case sscan(p, base+"/issues/%d", &num):
		is, ok := f.issues[num]
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, 404)
			return
		}
		if r.Method == "PATCH" {
			if f.fail > 0 {
				f.fail--
				http.Error(w, `{"message":"boom"}`, 500)
				return
			}
			f.patches = append(f.patches, string(body))
			var in github.IssuePatch
			json.Unmarshal(body, &in)
			f.apply(is, in)
			is.UpdatedAt = f.tick()
		}
		json.NewEncoder(w).Encode(is)
	default:
		http.Error(w, "unexpected "+r.Method+" "+p, 500)
	}
}

func (f *fakeGitHub) apply(is *github.Issue, in github.IssuePatch) {
	if in.Title != nil {
		is.Title = *in.Title
	}
	if in.Body != nil {
		is.Body = in.Body
	}
	if in.State != nil {
		is.State = *in.State
	}
	if in.Labels != nil {
		is.Labels = nil
		for _, n := range *in.Labels {
			is.Labels = append(is.Labels, github.Label{Name: n, Color: f.labels[n]})
		}
	}
}

func sscan(s, format string, v *int) bool {
	_, err := fmt.Sscanf(s, format, v)
	return err == nil && fmt.Sprintf(format, *v) == s
}

func (f *fakeGitHub) set(num int, mut func(*github.Issue)) github.Issue {
	f.mu.Lock()
	defer f.mu.Unlock()
	is, ok := f.issues[num]
	if !ok {
		is = &github.Issue{Number: num, NodeID: fmt.Sprint("N", num), State: "open"}
		f.issues[num] = is
	}
	mut(is)
	is.UpdatedAt = f.tick()
	return *is
}

func (f *fakeGitHub) lastPatch() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.patches) == 0 {
		return ""
	}
	return f.patches[len(f.patches)-1]
}

// GitHub ⇄ board against the dev Postgres (+ RabbitMQ when AMQP_URL is set):
// DATABASE_URL=... AMQP_URL=... go test ./internal/syncer
func TestSync(t *testing.T) {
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
			t.Fatal(err)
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
	var user, proj string
	one(&user, "INSERT INTO users (name) VALUES ('t') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", user)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $2, 'acme/app', false)", inst, repoID)
	q := store.New(pool)
	p, err := q.CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "App", Key: "APP"})
	if err != nil {
		t.Fatal(err)
	}
	proj = p.ID.String()
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id, issues_sync) VALUES ($1, $2, $3, true)", proj, inst, repoID)

	gh := &fakeGitHub{repoID: repoID, issues: map[int]*github.Issue{}, labels: map[string]string{"bug": "d73a4a"}, clock: time.Now().Add(-time.Hour)}
	srv := httptest.NewServer(http.HandlerFunc(gh.handler))
	defer srv.Close()
	s := New(pool, &github.Client{API: srv.URL, HTTP: srv.Client(), Tokens: &github.Tokens{GatewayURL: srv.URL, Secret: "x", HTTP: srv.Client()}})

	type taskRow struct{ title, body, status, tags string }
	task := func(num int) (taskRow, string) {
		t.Helper()
		var r taskRow
		var id string
		err := pool.QueryRow(ctx, `SELECT t.id::text, t.title, t.description, s.name,
			COALESCE((SELECT string_agg(g.name, ',' ORDER BY g.name) FROM task_tags tt JOIN tags g ON g.id = tt.tag_id WHERE tt.task_id = t.id), '')
			FROM task_github l JOIN tasks t ON t.id = l.task_id JOIN board_statuses s ON s.id = t.status_id
			WHERE l.github_repo_id = $1 AND l.issue_number = $2`, repoID, num).Scan(&id, &r.title, &r.body, &r.status, &r.tags)
		if err != nil {
			t.Fatalf("task for issue %d: %v", num, err)
		}
		return r, id
	}
	outbox := func() (c int) {
		one(&c, "SELECT count(*) FROM github_outbox o JOIN task_github l USING (task_id) WHERE l.github_repo_id = $1", repoID)
		return
	}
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

	// 1. backfill: open issue imported with its label, closed one skipped, PRs ignored
	body := "steps"
	gh.set(1, func(is *github.Issue) {
		is.Title = "Crash"
		is.Body = &body
		is.Labels = []github.Label{{Name: "bug", Color: "d73a4a"}}
	})
	gh.set(2, func(is *github.Issue) { is.Title = "Old"; is.State = "closed" })
	gh.set(3, func(is *github.Issue) { is.Title = "PR"; is.PullRequest = &struct{}{} })
	s.ReconcileDue(ctx)
	got, t1 := task(1)
	if got != (taskRow{"Crash", "steps", "To do", "bug"}) {
		t.Fatalf("imported: %+v", got)
	}
	var imported int
	one(&imported, "SELECT count(*) FROM audit_events WHERE project_id = $1 AND action = 'issue.imported' AND actor_name = 'GitHub'", proj)
	if imported != 1 {
		t.Fatalf("import audited %d times", imported)
	}
	var count int
	one(&count, "SELECT count(*) FROM task_github WHERE github_repo_id = $1", repoID)
	var color string
	one(&color, "SELECT color FROM tags WHERE project_id = $1 AND name = 'bug'", proj)
	if count != 1 || color != "#d73a4a" || outbox() != 0 {
		t.Fatalf("backfill: links=%d tag color=%s outbox=%d", count, color, outbox())
	}
	var synced bool
	one(&synced, "SELECT issues_synced_at IS NOT NULL FROM project_repos WHERE github_repo_id = $1", repoID)
	if !synced {
		t.Fatal("issues_synced_at not set")
	}

	// 2. GitHub edit (webhook) → task updated, no echo push
	is := gh.set(1, func(is *github.Issue) { is.Title = "Crash on start" })
	if err := s.ApplyIssue(ctx, repoID, is, "edited"); err != nil {
		t.Fatal(err)
	}
	if got, _ := task(1); got.title != "Crash on start" || outbox() != 0 {
		t.Fatalf("pull title: %+v outbox=%d", got, outbox())
	}
	// stale delivery (older updated_at) is ignored
	stale := is
	stale.Title, stale.UpdatedAt = "stale", is.UpdatedAt.Add(-time.Minute)
	s.ApplyIssue(ctx, repoID, stale, "edited")
	if got, _ := task(1); got.title != "Crash on start" {
		t.Fatal("stale event applied")
	}

	// 3. board edits (trigger → outbox) → push sends only changed fields
	exec("UPDATE tasks SET description = 'steps + logs' WHERE id = $1", t1)
	var tagID string
	one(&tagID, "INSERT INTO tags (project_id, name, color) VALUES ($1, 'p1', '#00ff00') RETURNING id::text", proj)
	exec("INSERT INTO task_tags (project_id, task_id, tag_id) VALUES ($1, $2, $3)", proj, t1, tagID)
	exec("UPDATE tasks SET position = 'zz' WHERE id = $1", t1) // not synced: no extra push
	if outbox() != 1 {
		t.Fatalf("outbox after board edits: %d", outbox())
	}
	pushAll()
	if p := gh.lastPatch(); p != `{"body":"steps + logs","labels":["bug","p1"]}` {
		t.Fatalf("push patch: %s", p)
	}
	if gh.labels["p1"] != "00ff00" || outbox() != 0 {
		t.Fatalf("label colour %q / outbox %d", gh.labels["p1"], outbox())
	}
	// the echo webhook of our push changes nothing
	if err := s.ApplyIssue(ctx, repoID, gh.set(1, func(*github.Issue) {}), "edited"); err != nil || outbox() != 0 {
		t.Fatalf("echo: err=%v outbox=%d", err, outbox())
	}

	// 4. task moved to a done status → issue closed; closed on GitHub → task to Done
	var doneID, todoID string
	one(&doneID, "SELECT id::text FROM board_statuses WHERE project_id = $1 AND category = 'done'", proj)
	one(&todoID, "SELECT id::text FROM board_statuses WHERE project_id = $1 AND name = 'To do'", proj)
	exec("UPDATE tasks SET status_id = $2, position = 'zz' WHERE id = $1", t1, doneID)
	pushAll()
	if gh.issues[1].State != "closed" || gh.lastPatch() != `{"state":"closed"}` {
		t.Fatalf("close push: %s", gh.lastPatch())
	}
	is = gh.set(1, func(is *github.Issue) { is.State = "open" })
	s.ApplyIssue(ctx, repoID, is, "reopened")
	if got, _ := task(1); got.status != "To do" || outbox() != 0 {
		t.Fatalf("reopen: %+v outbox=%d", got, outbox())
	}

	// 5. conflicting edits: GitHub wins on the same field, both survive otherwise
	exec("UPDATE tasks SET title = 'board title', description = 'board body' WHERE id = $1", t1)
	is = gh.set(1, func(is *github.Issue) { is.Title = "github title" })
	s.ApplyIssue(ctx, repoID, is, "edited")
	if got, _ := task(1); got.title != "github title" || got.body != "board body" || outbox() != 1 {
		t.Fatalf("conflict: %+v outbox=%d", got, outbox())
	}
	// push fails once → backoff + error recorded; next attempt succeeds
	gh.fail = 1
	if ok, err := s.PushOne(ctx); !ok || err == nil {
		t.Fatalf("failing push: ok=%v err=%v", ok, err)
	}
	var pushErr string
	one(&pushErr, "SELECT COALESCE(push_error, '') FROM task_github WHERE task_id = $1", t1)
	if pushErr == "" {
		t.Fatal("push_error not recorded")
	}
	exec("UPDATE github_outbox SET next_attempt = now() WHERE task_id = $1", t1)
	pushAll()
	if *gh.issues[1].Body != "board body" || gh.issues[1].Title != "github title" {
		t.Fatalf("after retry: %+v", gh.issues[1])
	}
	one(&pushErr, "SELECT COALESCE(push_error, '') FROM task_github WHERE task_id = $1", t1)
	if pushErr != "" {
		t.Fatal("push_error not cleared")
	}

	// 6. create an issue from a local task (opt-in)
	var local, otherUser string
	one(&local, `INSERT INTO tasks (project_id, number, status_id, position, title, description)
		VALUES ($1, 99, $2, 'zzz', 'Local idea', 'details') RETURNING id::text`, proj, todoID)
	exec("INSERT INTO task_tags (project_id, task_id, tag_id) VALUES ($1, $2, $3)", proj, local, tagID)
	one(&otherUser, "INSERT INTO users (name) VALUES ('o') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", otherUser)
	if _, err := s.CreateIssue(ctx, mustUUID(otherUser), p.ID, mustUUID(local), repoID); err != ErrNotFound {
		t.Fatalf("create as other user: %v", err)
	}
	created, err := s.CreateIssue(ctx, p.ID /* wrong owner on purpose */, p.ID, mustUUID(local), repoID)
	if err != ErrNotFound {
		t.Fatalf("bogus owner: %v %v", created, err)
	}
	created, err = s.CreateIssue(ctx, mustUUID(user), p.ID, mustUUID(local), repoID)
	if err != nil || created.Title != "Local idea" || len(created.Labels) != 1 {
		t.Fatalf("create issue: %+v %v", created, err)
	}
	if _, err := s.CreateIssue(ctx, mustUUID(user), p.ID, mustUUID(local), repoID); err != ErrLinked {
		t.Fatalf("create twice: %v", err)
	}
	if outbox() != 0 {
		t.Fatal("creating an issue queued a push")
	}

	// 7. label renamed on GitHub → reconcile requested
	exec("UPDATE project_repos SET issues_synced_at = now() WHERE github_repo_id = $1", repoID)
	if err := s.HandleEvent(ctx, "label.edited", []byte(fmt.Sprintf(`{"repository":{"id":%d},"label":{"name":"x"}}`, repoID)), ""); err != nil {
		t.Fatal(err)
	}
	one(&synced, "SELECT issues_synced_at IS NOT NULL FROM project_repos WHERE github_repo_id = $1", repoID)
	if synced {
		t.Fatal("label edit didn't request a reconcile")
	}

	// 8. issue deleted on GitHub → task deleted; transferred → link removed, task kept
	_, tCreated := task(created.Number)
	if err := s.HandleEvent(ctx, "issues.transferred", mustJSON(map[string]any{"issue": created, "repository": map[string]any{"id": repoID}}), ""); err != nil {
		t.Fatal(err)
	}
	one(&count, "SELECT count(*) FROM tasks WHERE id = $1 AND NOT EXISTS (SELECT 1 FROM task_github WHERE task_id = $1)", tCreated)
	if count != 1 {
		t.Fatal("transferred: task should stay, unlinked")
	}
	if err := s.HandleEvent(ctx, "issues.deleted", mustJSON(map[string]any{"issue": gh.issues[1], "repository": map[string]any{"id": repoID}}), ""); err != nil {
		t.Fatal(err)
	}
	one(&count, "SELECT count(*) FROM tasks WHERE id = $1", t1)
	if count != 0 {
		t.Fatal("deleted issue left its task")
	}

	// 8b. task deleted on the board (tombstone, as api deleteTask) → never re-imported;
	// issue deleted on GitHub clears the tombstone
	links := func(num int) (c int) {
		one(&c, "SELECT count(*) FROM task_github WHERE github_repo_id = $1 AND issue_number = $2", repoID, num)
		return
	}
	is = gh.set(4, func(is *github.Issue) { is.Title = "Ignore me" })
	if err := s.ApplyIssue(ctx, repoID, is, "opened"); err != nil || links(4) != 1 {
		t.Fatalf("import #4: %v", err)
	}
	_, t4 := task(4)
	if n, err := q.IgnoreTaskIssue(ctx, store.IgnoreTaskIssueParams{TaskID: mustUUID(t4), ProjectID: p.ID}); err != nil || n != 1 {
		t.Fatalf("tombstone: %d %v", n, err)
	}
	exec("DELETE FROM tasks WHERE id = $1", t4)
	for _, action := range []string{"opened", "edited", "reopened"} {
		if err := s.ApplyIssue(ctx, repoID, gh.set(4, func(*github.Issue) {}), action); err != nil || links(4) != 0 {
			t.Fatalf("%s after board delete: err=%v links=%d", action, err, links(4))
		}
	}
	rs, err := q.SyncedRepo(ctx, repoID)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Reconcile(ctx, rs); err != nil || links(4) != 0 {
		t.Fatalf("reconcile after board delete: err=%v links=%d", err, links(4))
	}
	if err := s.ApplyIssue(ctx, repoID, *gh.issues[4], "deleted"); err != nil {
		t.Fatal(err)
	}
	if err := s.ApplyIssue(ctx, repoID, gh.set(4, func(*github.Issue) {}), "opened"); err != nil || links(4) != 1 {
		t.Fatalf("opened after tombstone cleared: err=%v links=%d", err, links(4))
	}

	// 9. through RabbitMQ: a published issues.opened lands on the board
	url := os.Getenv("AMQP_URL")
	if url == "" {
		t.Log("AMQP_URL not set: skipping the RabbitMQ part")
		return
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.Consume(cctx, url)
	conn, err := amqp.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ch, _ := conn.Channel()
	if err := Declare(ch); err != nil {
		t.Fatal(err)
	}
	is = gh.set(7, func(is *github.Issue) { is.Title = "From the queue" })
	if err := ch.PublishWithContext(ctx, Exchange, "issues.opened", true, false, amqp.Publishing{
		Body: mustJSON(map[string]any{"action": "opened", "issue": is, "repository": map[string]any{"id": repoID}}),
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		one(&count, "SELECT count(*) FROM task_github WHERE github_repo_id = $1 AND issue_number = 7", repoID)
		if count == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queued event not applied")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func mustUUID(s string) (u pgtype.UUID) {
	if err := u.Scan(s); err != nil {
		panic(err)
	}
	return u
}
