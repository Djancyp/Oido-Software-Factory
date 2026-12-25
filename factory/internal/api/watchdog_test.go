package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

var watchDefaults = watchdogSettings{NoPRHours: 4, FeedbackRounds: 3, ReviewDays: 3, QADays: 3, Disabled: []string{}}

// Each kind as a ticket's life: at every step the clock and the facts move,
// and the watchdog may set or clear a flag, or have nothing to say.
func TestFlagChanges(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	task := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	at := func(d time.Duration) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t0.Add(d), Valid: true} }
	const day = 24 * time.Hour
	type facts = store.WatchFactsRow
	claim := func(role string) facts { // claimed at t0; the lease renewed far ahead
		return facts{Active: true, FirstActive: true, ColumnSince: at(0), ClaimRole: role, ClaimedAt: at(0), LeaseUntil: at(100 * day)}
	}
	with := func(f facts, edit func(*facts)) facts { edit(&f); return f }
	lease := with(claim("code"), func(f *facts) { f.LeaseUntil = at(30 * time.Minute) })
	review := facts{Active: true, ColumnSince: at(0), OpenPr: true, HasPr: true, PrHealthy: true}
	merged := facts{Active: true, PostMerge: true, ColumnSince: at(0), HasPr: true}
	loop := facts{FeedbackRounds: 3, OpenPr: true, HasPr: true} // back in the coding queue

	type step struct {
		after time.Duration // since t0
		facts *facts        // nil = closed or archived
		want  string        // "+kind", "-kind" or ""
	}
	for name, tc := range map[string]struct {
		settings func(*watchdogSettings)
		steps    []step
	}{
		"lease_stale: until the reaper hands it back": {steps: []step{
			{29 * time.Minute, &lease, ""},
			{31 * time.Minute, &lease, "+lease_stale"},
			{36 * time.Minute, &lease, ""},
			{41 * time.Minute, &facts{ColumnSince: at(40 * time.Minute)}, "-lease_stale"},
		}},
		"no_pr: once, until a PR appears": {steps: []step{
			{4 * time.Hour, ptr(claim("code")), ""},
			{4*time.Hour + time.Minute, ptr(claim("code")), "+no_pr"},
			{9 * time.Hour, ptr(claim("code")), ""},
			{10 * time.Hour, ptr(with(claim("code"), func(f *facts) { f.OpenPr, f.HasPr = true, true })), "-no_pr"},
		}},
		"no_pr: a new claim starts over": {steps: []step{
			{5 * time.Hour, ptr(claim("code")), "+no_pr"},
			{6 * time.Hour, ptr(with(claim("code"), func(f *facts) { f.ClaimedAt = at(5 * time.Hour) })), "-no_pr"},
			{10 * time.Hour, ptr(with(claim("code"), func(f *facts) { f.ClaimedAt = at(5 * time.Hour) })), "+no_pr"},
		}},
		"no_pr: refining opens no PR": {steps: []step{{50 * time.Hour, ptr(claim("refine")), ""}}},
		"no_pr: the project's own threshold": {
			settings: func(c *watchdogSettings) { c.NoPRHours = 8 },
			steps:    []step{{5 * time.Hour, ptr(claim("code")), ""}, {9 * time.Hour, ptr(claim("code")), "+no_pr"}},
		},
		"no_pr: turned off": {
			settings: func(c *watchdogSettings) { c.Disabled = []string{"no_pr"} },
			steps:    []step{{5 * time.Hour, ptr(claim("code")), ""}},
		},
		"feedback_loop: until the PR is healthy": {steps: []step{
			{0, ptr(with(loop, func(f *facts) { f.FeedbackRounds = 2 })), ""},
			{time.Hour, &loop, "+feedback_loop"},
			{2 * time.Hour, ptr(with(loop, func(f *facts) { f.FeedbackRounds = 4 })), ""},
			{3 * time.Hour, ptr(with(loop, func(f *facts) { f.PrHealthy = true })), "-feedback_loop"},
		}},
		"feedback_loop: or it is merged": {steps: []step{
			{0, &loop, "+feedback_loop"},
			{time.Hour, &merged, "-feedback_loop"},
		}},
		"waiting_review: until it moves": {steps: []step{
			{3 * day, &review, ""},
			{3*day + time.Minute, &review, "+waiting_review"},
			{5 * day, &review, ""},
			{6 * day, ptr(with(merged, func(f *facts) { f.ColumnSince = at(6 * day) })), "-waiting_review"},
		}},
		"waiting_review: in the coding column only with a PR": {steps: []step{
			{4 * day, &facts{Active: true, FirstActive: true, ColumnSince: at(0)}, ""},
			{4 * day, &facts{Active: true, FirstActive: true, ColumnSince: at(0), OpenPr: true, HasPr: true}, "+waiting_review"},
		}},
		"waiting_qa: until it is released": {steps: []step{
			{3 * day, &merged, ""},
			{4 * day, &merged, "+waiting_qa"},
			{5 * day, &merged, ""},
			{6 * day, nil, "-waiting_qa"},
		}},
		"waiting_qa: the next column starts over": {steps: []step{
			{4 * day, &merged, "+waiting_qa"},
			{5 * day, ptr(with(merged, func(f *facts) { f.ColumnSince = at(5 * day) })), "-waiting_qa"},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c := watchDefaults
			if tc.settings != nil {
				tc.settings(&c)
			}
			var have []store.ListTaskFlagsRow
			for i, s := range tc.steps {
				var fs []facts
				if s.facts != nil {
					fs = []facts{with(*s.facts, func(f *facts) { f.ID = task })}
				}
				set, clear := flagChanges(fs, have, c, t0.Add(s.after))
				got := []string{}
				for _, f := range set {
					got = append(got, "+"+f.kind)
					have = append(have, store.ListTaskFlagsRow{TaskID: f.task, Kind: f.kind, Since: pgtype.Timestamptz{Time: f.since, Valid: true}})
				}
				for _, f := range clear {
					got = append(got, "-"+f.kind)
					have = nil // one flag at a time in these stories
				}
				if strings.Join(got, " ") != s.want {
					t.Fatalf("step %d: got %v, want %q", i, got, s.want)
				}
			}
		})
	}

	// every kind can be turned off, which also clears a stored flag
	have := []store.ListTaskFlagsRow{{TaskID: task, Kind: flagNoPR}}
	off := watchDefaults
	off.Disabled = flagKinds
	f := with(lease, func(f *facts) { f.ID, f.FeedbackRounds = task, 3 })
	if set, clear := flagChanges([]facts{f}, have, off, t0.Add(9*day)); len(set) != 0 || len(clear) != 1 {
		t.Errorf("all disabled: set %v, clear %v", set, clear)
	}
	// since is when it got stuck, not when it was noticed
	if got := flagsOf(lease, watchDefaults, t0.Add(9*time.Hour)); !got[flagNoPR].Equal(t0) || !got[flagLeaseStale].Equal(t0.Add(30*time.Minute)) {
		t.Errorf("since: %v", got)
	}
}

func TestWatchdogSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*watchdogSettings)
		ok   bool
	}{
		"defaults":     {func(*watchdogSettings) {}, true},
		"some off":     {func(c *watchdogSettings) { c.Disabled = []string{"no_pr", "waiting_qa"} }, true},
		"unknown kind": {func(c *watchdogSettings) { c.Disabled = []string{"nope"} }, false},
		"zero hours":   {func(c *watchdogSettings) { c.NoPRHours = 0 }, false},
		"round 4":      {func(c *watchdogSettings) { c.FeedbackRounds = 4 }, false}, // parked by then
		"zero days":    {func(c *watchdogSettings) { c.QADays = 0 }, false},
		"too long":     {func(c *watchdogSettings) { c.ReviewDays = 91 }, false},
	} {
		c := watchDefaults
		tc.edit(&c)
		if msg := c.validate(); (msg == "") != tc.ok {
			t.Errorf("%s: %q", name, msg)
		}
	}
}

// Against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestWatchdogFlow
func TestWatchdogFlow(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	logToTest(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	one := func(out any, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	var owner, dev string
	for name, u := range map[string]*string{"owner": &owner, "dev": &dev} {
		one(u, "INSERT INTO users (name) VALUES ($1) RETURNING id::text", name)
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}
	s := &Server{Q: store.New(pool), DB: pool}
	h := s.Routes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	var proj struct {
		ID       pgtype.UUID
		Watchdog json.RawMessage
	}
	if rec := do(owner, "POST", "/projects", `{"name":"Watchdog"}`); rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &proj) != nil {
		t.Fatalf("project: %d %s", rec.Code, rec.Body)
	}
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", proj.ID)
	var settings watchdogSettings
	if json.Unmarshal(proj.Watchdog, &settings) != nil || !reflect.DeepEqual(settings, watchDefaults) {
		t.Fatalf("defaults: %s", proj.Watchdog)
	}
	exec("INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", proj.ID, dev)

	addTask := func(n int, column string) (id string) {
		t.Helper()
		one(&id, `INSERT INTO tasks (project_id, number, status_id, position, title)
			SELECT $1, $2::int, id, 'w' || $2::text || 'V', 'x' FROM board_statuses WHERE project_id = $1 AND name = $3 RETURNING id::text`, proj.ID, n, column)
		return id
	}
	var tok string
	one(&tok, "INSERT INTO agent_tokens (project_id, user_id, name, hash) VALUES ($1, $2, 'laptop', sha256($3::text::bytea)) RETURNING id::text", proj.ID, dev, "watchdog "+dev)
	coding, review, qa := addTask(1, "In progress"), addTask(2, "Review"), addTask(3, "On staging")
	exec(`INSERT INTO task_claims (task_id, project_id, token_id, status_id, from_status, role, lease_until)
		SELECT id, project_id, $2::uuid, status_id, status_id, 'code', now() + interval '30 days' FROM tasks WHERE id = $1`, coding, tok)

	watch := func(after time.Duration) {
		t.Helper()
		if err := s.watchProject(ctx, proj.ID, proj.Watchdog, time.Now().Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	flags := func(task string) (out string) {
		t.Helper()
		one(&out, "SELECT COALESCE(string_agg(kind, ' ' ORDER BY kind), '') FROM task_flags WHERE task_id = $1", task)
		return out
	}
	notified := func(task, user string) (n int) {
		t.Helper()
		one(&n, "SELECT count(*) FROM notifications WHERE task_id = $1 AND recipient_id = $2 AND kind = 'task.flag'", task, user)
		return n
	}

	watch(3 * time.Hour)
	if flags(coding) != "" {
		t.Fatalf("flagged too early: %q", flags(coding))
	}
	watch(5 * time.Hour)
	watch(6 * time.Hour)
	if flags(coding) != "no_pr" || notified(coding, dev) != 1 || notified(coding, owner) != 0 {
		t.Fatalf("no PR: flags %q, notified dev %d owner %d", flags(coding), notified(coding, dev), notified(coding, owner))
	}
	var board struct {
		Flags map[string][]struct{ Kind string }
	}
	if rec := do(dev, "GET", "/projects/"+proj.ID.String()+"/board", ""); json.Unmarshal(rec.Body.Bytes(), &board) != nil || len(board.Flags[coding]) != 1 {
		t.Errorf("board flags: %+v", board.Flags)
	}

	// a PR appears
	inst := time.Now().UnixNano()
	exec("INSERT INTO github_installations (id, account_login, account_type) VALUES ($1, 'acme', 'User')", inst)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id = $1", inst)
	exec("INSERT INTO installation_repos (installation_id, repo_id, full_name, private) VALUES ($1, $1, 'acme/app', false)", inst)
	exec("INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $2)", proj.ID, inst)
	exec(`INSERT INTO task_pull_requests (task_id, project_id, github_repo_id, number, title, url, state, updated_at)
		VALUES ($1, $2, $3, 1, 'pr', 'https://github.com/acme/app/pull/1', 'open', now())`, coding, proj.ID, inst)
	watch(7 * time.Hour)
	if flags(coding) != "" || notified(coding, dev) != 1 {
		t.Errorf("after the PR: flags %q, notified %d", flags(coding), notified(coding, dev))
	}

	// nobody on these two: the owner hears about them
	watch(4 * 24 * time.Hour)
	if flags(review) != "waiting_review" || flags(qa) != "waiting_qa" || notified(review, owner) != 1 || notified(qa, owner) != 1 {
		t.Errorf("waiting: %q %q, notified %d %d", flags(review), flags(qa), notified(review, owner), notified(qa, owner))
	}
	// a move restarts the column's clock
	exec("UPDATE task_column_since SET since = now() - interval '10 days' WHERE task_id = $1", review)
	exec("UPDATE tasks SET status_id = (SELECT id FROM board_statuses WHERE project_id = $1 AND name = 'Merged') WHERE id = $2", proj.ID, review)
	watch(0)
	if flags(review) != "" || flags(qa) != "" {
		t.Errorf("after the move: %q %q", flags(review), flags(qa))
	}

	// settings: owner only, validated
	path := "/projects/" + proj.ID.String() + "/watchdog"
	good := `{"no_pr_hours":8,"feedback_rounds":2,"waiting_review_days":1,"waiting_qa_days":5,"disabled":["no_pr"]}`
	if rec := do(dev, "PUT", path, good); rec.Code != 404 {
		t.Errorf("member: %d", rec.Code)
	}
	if rec := do(owner, "PUT", path, `{"no_pr_hours":0}`); rec.Code != 400 {
		t.Errorf("invalid: %d", rec.Code)
	}
	if rec := do(owner, "PUT", path, good); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"disabled": ["no_pr"]`) && !strings.Contains(rec.Body.String(), `"disabled":["no_pr"]`) {
		t.Errorf("save: %d %s", rec.Code, rec.Body)
	}
}
