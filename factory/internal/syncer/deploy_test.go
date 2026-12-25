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

// History used by the deploy tests:
//
//	a ← m1 ← b ← m2 ← c      (main)
//	a ← x                    (a branch that was never merged)
func deployGraph() map[string]string {
	return map[string]string{"a": "", "m1": "a", "b": "m1", "m2": "b", "c": "m2", "x": "a"}
}

// A task ships with a deployment when its merge commit is an ancestor of, or
// equal to, the deployed commit: compare base...head is identical or ahead.
func TestDeployAncestry(t *testing.T) {
	gh := &fakeGitHub{repoID: 9, parents: deployGraph()}
	srv := httptest.NewServer(http.HandlerFunc(gh.handler))
	defer srv.Close()
	c := &github.Client{API: srv.URL, HTTP: srv.Client(), Tokens: &github.Tokens{GatewayURL: srv.URL, Secret: "x", HTTP: srv.Client()}}
	repo := github.Repo{InstallationID: 1, ID: 9, Deploy: true}
	for _, tc := range []struct {
		merge, deployed string
		status          string
		ships           bool
	}{
		{"m1", "m1", "identical", true},
		{"m1", "c", "ahead", true},
		{"m2", "c", "ahead", true},
		{"a", "m2", "ahead", true},
		{"m2", "m1", "behind", false}, // deployed an older commit
		{"x", "c", "diverged", false}, // never reached main
		{"c", "x", "diverged", false},
	} {
		st, err := c.Compare(context.Background(), repo, tc.merge, tc.deployed)
		if err != nil {
			t.Fatalf("%s...%s: %v", tc.merge, tc.deployed, err)
		}
		if st != tc.status || shipped(st) != tc.ships {
			t.Errorf("%s...%s: status %q ships %v, want %q %v", tc.merge, tc.deployed, st, shipped(st), tc.status, tc.ships)
		}
	}
	if _, err := c.Compare(context.Background(), repo, "gone", "c"); github.Status(err) != 404 {
		t.Fatalf("unknown commit: %v, want 404", err)
	}
	for _, s := range []string{"", "behind", "diverged"} {
		if shipped(s) {
			t.Errorf("shipped(%q)", s)
		}
	}
	for s, want := range map[string]bool{"failure": true, "error": true, "success": false, "inactive": false, "pending": false} {
		if deployFailed(s) != want {
			t.Errorf("deployFailed(%q) = %v", s, !want)
		}
	}
}

// Deploy signals end to end (OSF-128): deployment_status events moving
// merged tasks to the mapped columns, through HandleEvent as the consumer
// would call it.
// DATABASE_URL=... go test ./internal/syncer -run TestDeploySignals
func TestDeploySignals(t *testing.T) {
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

	q := store.New(pool)
	type project = store.CreateProjectRow
	newProject := func(key string, sync bool) project {
		t.Helper()
		p, err := q.CreateProject(ctx, store.CreateProjectParams{OwnerID: mustUUID(user), Name: "Deploy " + key, Key: key})
		if err != nil {
			t.Fatal(err)
		}
		exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id, issues_sync) VALUES ($1, $2, $3, $4)", p.ID, inst, repoID, sync)
		return p
	}
	key := fmt.Sprintf("DS%d", n%100000)
	pa := newProject(key+"A", true) // close_on = deploy (the seed)
	pb := newProject(key+"B", false)
	pc := newProject(key+"C", false) // no CD configured
	mapEnv := func(p project, column, env string) {
		exec("UPDATE board_statuses SET deploy_env = $3 WHERE project_id = $1 AND name = $2", p.ID, column, env)
	}
	mapEnv(pa, "On staging", "staging")
	mapEnv(pa, "Released", "Production") // compared case-insensitively
	mapEnv(pb, "On staging", "staging")  // B ships to staging only

	gh := &fakeGitHub{repoID: repoID, issues: map[int]*github.Issue{}, labels: map[string]string{}, clock: time.Now().Add(-time.Hour), parents: deployGraph()}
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
	compares := func() int { gh.mu.Lock(); defer gh.mu.Unlock(); return gh.compares }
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

	// newTask puts a task in column and merges a PR for it at mergeSHA.
	prNum := 0
	newTask := func(p project, column, mergeSHA string) (id string) {
		t.Helper()
		num, err := q.NextTaskNumberByID(ctx, p.ID)
		if err != nil {
			t.Fatal(err)
		}
		var review string
		one(&review, "SELECT id::text FROM board_statuses WHERE project_id = $1 AND name = 'Review'", p.ID)
		task, err := q.CreateTask(ctx, store.CreateTaskParams{ProjectID: p.ID, Number: num, StatusID: mustUUID(review), Position: "n", Title: "Export", Priority: store.TaskPriorityNone})
		if err != nil {
			t.Fatal(err)
		}
		id = task.ID.String()
		prNum++
		pr := github.PullRequest{Number: prNum, Title: fmt.Sprintf("%s-%d export", p.Key, num), HTMLURL: "https://x/pull", State: "closed", Merged: true, UpdatedAt: time.Now(), MergeCommitSHA: mergeSHA}
		pr.Head.Ref = "x"
		pr.MergedBy = &struct {
			Login string `json:"login"`
		}{"octo"}
		if err := s.ApplyPullRequest(ctx, repoID, pr); err != nil {
			t.Fatal(err)
		}
		if column != "Merged" {
			exec(`UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = $2), position = 'zz' WHERE id = $3`, p.ID, column, id)
		}
		return id
	}
	column := func(taskID string) (name string) {
		one(&name, "SELECT s.name FROM tasks t JOIN board_statuses s ON s.id = t.status_id WHERE t.id = $1", taskID)
		return
	}
	events := func(taskID, action string) (c int) {
		one(&c, "SELECT count(*) FROM audit_events WHERE task_id = $1 AND action = $2", taskID, action)
		return
	}
	deployments := func(p project) (c int) {
		one(&c, "SELECT count(*) FROM deployments WHERE project_id = $1", p.ID)
		return
	}
	deploy := func(id int64, env, sha, state string) {
		t.Helper()
		body := fmt.Sprintf(`{"action":"created","deployment":{"id":%d,"sha":%q,"environment":%q},
			"deployment_status":{"state":%q,"environment":%q,"environment_url":"https://app.example"},
			"repository":{"id":%d,"full_name":"acme/app"}}`, id, sha, env, state, env, repoID)
		if err := s.HandleEvent(ctx, "deployment_status.created", []byte(body), fmt.Sprint("d-", id, state)); err != nil {
			t.Fatalf("deployment %d %s: %v", id, state, err)
		}
	}

	// A: the issue-linked task, merged at m1 → Merged (close_on = deploy)
	if err := s.ApplyIssue(ctx, repoID, gh.set(1, func(is *github.Issue) { is.Title = "Export" }), "opened"); err != nil {
		t.Fatal(err)
	}
	var linked string
	var linkedNum int
	one(&linked, "SELECT task_id::text FROM task_github WHERE github_repo_id = $1 AND issue_number = 1", repoID)
	one(&linkedNum, "SELECT number FROM tasks WHERE id = $1", linked)
	exec(`UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Review') WHERE id = $2`, pa.ID, linked)
	pr := github.PullRequest{Number: 500, Title: fmt.Sprintf("%s-%d export", pa.Key, linkedNum), HTMLURL: "https://x/pull/500", State: "closed", Merged: true, UpdatedAt: time.Now(), MergeCommitSHA: "m1"}
	pr.Head.Ref = "y"
	if err := s.ApplyPullRequest(ctx, repoID, pr); err != nil {
		t.Fatal(err)
	}
	pushAll()
	if column(linked) != "Merged" || issueState() != "open" {
		t.Fatalf("after merge: %q, issue %s", column(linked), issueState())
	}
	ahead := newTask(pa, "QA passed", "m1") // already past staging: never pulled back
	later := newTask(pa, "Merged", "m2")    // merged after what is deployed first
	branch := newTask(pa, "Merged", "x")    // not on main: never ships
	bTask := newTask(pb, "Merged", "m1")    // same repo, other project
	cTask := newTask(pc, "Merged", "m1")    // project without deploy columns
	cBefore := column(cTask)

	// a failed production deploy: an event on the shipped tasks, no move
	deploy(1, "production", "b", "failure")
	if column(linked) != "Merged" || events(linked, "deploy.failed") != 1 || issueState() != "open" {
		t.Fatalf("failed deploy: %q, %d events, issue %s", column(linked), events(linked, "deploy.failed"), issueState())
	}
	if events(later, "deploy.failed") != 0 {
		t.Fatal("failed deploy recorded on a task it doesn't contain")
	}
	// ... and one regression ticket naming the shipped task, the task not moved
	if events(linked, "regression.culprit") != 1 {
		t.Fatalf("failed deploy: %d culprit events, want 1", events(linked, "regression.culprit"))
	}
	deploy(1, "production", "b", "failure") // a replay files nothing more
	if events(linked, "regression.culprit") != 1 {
		t.Fatal("a replayed failed deploy filed another regression")
	}

	// staging at b: ships m1, not m2 nor x
	deploy(2, "staging", "b", "success")
	if got := column(linked); got != "On staging" || issueState() != "open" {
		t.Fatalf("staging: %q, issue %s", got, issueState())
	}
	if column(later) != "Merged" || column(branch) != "Merged" {
		t.Fatalf("staging shipped too much: later %q, branch %q", column(later), column(branch))
	}
	if column(ahead) != "QA passed" {
		t.Fatalf("moved back: %q", column(ahead))
	}
	if column(bTask) != "On staging" { // project B has the repo too
		t.Fatalf("project B: %q", column(bTask))
	}

	// replay: no move, no event, no GitHub call
	exec(`UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Merged') WHERE id = $2`, pb.ID, bTask)
	before, shippedBefore := compares(), events(linked, "deploy.shipped")
	deploy(2, "staging", "b", "success")
	if compares() != before || events(linked, "deploy.shipped") != shippedBefore || column(bTask) != "Merged" {
		t.Fatalf("replay changed things: %d compares, %d events, B %q", compares()-before, events(linked, "deploy.shipped")-shippedBefore, column(bTask))
	}

	// production at c: Released, issue closes once; B maps no production
	exec(`UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'On staging') WHERE id = $2`, pb.ID, bTask)
	deploy(3, "production", "c", "success")
	pushAll()
	if column(linked) != "Released" || issueState() != "closed" || closes() != 1 {
		t.Fatalf("production: %q, issue %s, %d closes", column(linked), issueState(), closes())
	}
	if column(later) != "Released" || column(ahead) != "Released" || column(branch) != "Merged" {
		t.Fatalf("production: later %q, ahead %q, branch %q", column(later), column(ahead), column(branch))
	}
	if column(bTask) != "On staging" {
		t.Fatalf("B moved by an environment it doesn't map: %q", column(bTask))
	}
	// replayed production, after the issue closed: still one close
	deploy(3, "production", "c", "success")
	pushAll()
	if closes() != 1 {
		t.Fatalf("replayed production closed %d times", closes())
	}
	// an older staging deploy later: Released is never pulled back to staging
	deploy(4, "staging", "c", "success")
	if column(linked) != "Released" {
		t.Fatalf("pulled back: %q", column(linked))
	}

	// no CD configured: C records nothing, moves nothing
	if column(cTask) != cBefore || deployments(pc) != 0 {
		t.Fatalf("project C: %q (was %q), %d deployments", column(cTask), cBefore, deployments(pc))
	}
	if deployments(pa) != 4 { // 1 failure, 2 staging (replay deduped), 3 production, 4 staging
		t.Fatalf("project A: %d deployment rows", deployments(pa))
	}

	// Releases (OSF-139): production at b, then at c, which contains b.
	releases := func(p project) (c int) {
		one(&c, "SELECT count(*) FROM releases WHERE project_id = $1", p.ID)
		return
	}
	released := func(taskID string) (shas string) { // every release that lists the task
		one(&shas, "SELECT COALESCE(string_agg(r.sha, ','), '') FROM release_tasks rt JOIN releases r ON r.id = rt.release_id WHERE rt.task_id = $1", taskID)
		return
	}
	previous := func(p project, deployment int64) (sha string) {
		one(&sha, "SELECT COALESCE(previous_sha, '') FROM releases WHERE project_id = $1 AND deployment_id = $2", p.ID, deployment)
		return
	}
	if releases(pa) != 1 || released(linked) != "c" || released(later) != "c" || released(ahead) != "c" || released(branch) != "" {
		t.Fatalf("A: %d releases; linked %q, later %q, ahead %q, branch %q", releases(pa), released(linked), released(later), released(ahead), released(branch))
	}
	if releases(pb) != 0 || releases(pc) != 0 { // staging only; nothing mapped
		t.Fatalf("releases without a production column: B %d, C %d", releases(pb), releases(pc))
	}

	pd := newProject(key+"D", false)
	mapEnv(pd, "Released", "production")
	first := newTask(pd, "Merged", "m1")
	second := newTask(pd, "Merged", "m2")
	byHand := newTask(pd, "Released", "m1") // already dragged to Released: still shipped with b
	never := newTask(pd, "Merged", "x")
	deploy(5, "production", "b", "failure")
	if releases(pd) != 0 {
		t.Fatal("a failed deployment made a release")
	}
	deploy(6, "production", "b", "success")
	deploy(6, "production", "b", "success") // replay
	if releases(pd) != 1 || released(first) != "b" || released(byHand) != "b" || released(second) != "" || previous(pd, 6) != "" {
		t.Fatalf("first release: %d; first %q, byHand %q, second %q, previous %q", releases(pd), released(first), released(byHand), released(second), previous(pd, 6))
	}
	// reopened, so c moves it again: it stays in the release that had it first
	exec(`UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Merged'), position = 'zz' WHERE id = $2`, pd.ID, first)
	deploy(7, "production", "c", "success")
	if releases(pd) != 2 || released(first) != "b" || released(byHand) != "b" || released(second) != "c" || released(never) != "" {
		t.Fatalf("second release: %d; first %q, byHand %q, second %q, never %q", releases(pd), released(first), released(byHand), released(second), released(never))
	}
	if column(first) != "Released" || previous(pd, 7) != "b" {
		t.Fatalf("second release: first in %q, previous %q", column(first), previous(pd, 7))
	}
	deploy(8, "production", "c", "success") // redeploy: the way back is still b
	if releases(pd) != 3 || previous(pd, 8) != "b" || released(second) != "c" {
		t.Fatalf("redeploy: %d releases, previous %q", releases(pd), previous(pd, 8))
	}
	var merger string
	one(&merger, "SELECT merged_by FROM task_pull_requests WHERE task_id = $1", first)
	if merger != "octo" {
		t.Fatalf("merged_by: %q", merger)
	}
}

func TestIsRelease(t *testing.T) {
	for _, tc := range []struct {
		state, env string
		target     store.StatusCategory
		want       bool
	}{
		{"success", "Production", store.StatusCategoryActive, true},
		{"success", "prod", store.StatusCategoryActive, true},
		{"success", "live", store.StatusCategoryDone, true},
		{"success", "staging", store.StatusCategoryActive, false},
		{"failure", "production", store.StatusCategoryDone, false},
		{"inactive", "production", store.StatusCategoryDone, false},
	} {
		if got := isRelease(tc.state, tc.env, tc.target); got != tc.want {
			t.Errorf("isRelease(%q, %q, %q) = %v", tc.state, tc.env, tc.target, got)
		}
	}
}
