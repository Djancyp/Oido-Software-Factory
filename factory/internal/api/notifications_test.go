package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Notification persistence and API scoping against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestNotifications
func TestNotifications(t *testing.T) {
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

	var alice, bob string
	for _, u := range []*string{&alice, &bob} {
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('notification-test') RETURNING id::text").Scan(u); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", *u)
	}

	srv := &Server{Q: store.New(pool), DB: pool}
	h := srv.Routes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if user != "" {
			req.Header.Set("X-User-Id", user)
		}
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	must := func(rec *httptest.ResponseRecorder, code int, what string, out ...any) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %q, want %d", what, rec.Code, rec.Body.String(), code)
		}
		if len(out) > 0 && rec.Body.Len() > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), out[0]); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
	}

	var p, bp struct{ ID string }
	must(do(alice, "POST", "/projects", `{"name":"Notification Project"}`), 201, "create project", &p)
	must(do(bob, "POST", "/projects", `{"name":"Notification Other"}`), 201, "create other project", &bp)
	proj := "/projects/" + p.ID

	var b struct {
		Statuses []struct{ ID string }
	}
	must(do(alice, "GET", proj+"/board", ""), 200, "board", &b)
	var task struct{ ID string }
	must(do(alice, "POST", proj+"/tasks", `{"title":"Notified task","status_id":"`+b.Statuses[0].ID+`"}`), 201, "task", &task)

	var p1, p2, foreign store.Notification
	var pid, tid, bpid pgtype.UUID
	if pid.Scan(p.ID) != nil || tid.Scan(task.ID) != nil || bpid.Scan(bp.ID) != nil {
		t.Fatal("scan test ids")
	}
	var aid, bid pgtype.UUID
	if aid.Scan(alice) != nil || bid.Scan(bob) != nil {
		t.Fatal("scan test users")
	}
	q := store.New(pool)
	p1, err = q.CreateNotification(ctx, store.CreateNotificationParams{
		RecipientID: aid,
		ProjectID:   pid,
		TaskID:      tid,
		Kind:        "task.assigned",
		Payload:     json.RawMessage(`{"title":"Notified task"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	p2, err = q.CreateNotification(ctx, store.CreateNotificationParams{
		RecipientID: aid,
		ProjectID:   pid,
		Kind:        "project.member",
		Payload:     json.RawMessage(`{"name":"Notification Project"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err = q.CreateNotification(ctx, store.CreateNotificationParams{
		RecipientID: bid,
		ProjectID:   bpid,
		Kind:        "project.member",
		Payload:     json.RawMessage(`{"name":"Notification Other"}`),
	})
	if err != nil {
		t.Fatal(err)
	}

	must(do("", "GET", "/notifications", ""), 401, "auth required")
	var listed []store.Notification
	must(do(alice, "GET", "/notifications", ""), 200, "list", &listed)
	if len(listed) != 2 {
		t.Fatalf("alice notifications: got %d, want 2", len(listed))
	}
	var bobListed []store.Notification
	must(do(bob, "GET", "/notifications", ""), 200, "bob list", &bobListed)
	if len(bobListed) != 1 || bobListed[0].ID != foreign.ID {
		t.Fatalf("bob notifications: %+v", bobListed)
	}

	if rec := do(alice, "GET", "/notifications?before=1", ""); rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("empty list: got %d %q, want 200 []", rec.Code, rec.Body.String())
	}

	var count struct {
		Count int64 `json:"count"`
	}
	must(do(alice, "GET", "/notifications/unread-count", ""), 200, "count", &count)
	if count.Count != 2 {
		t.Fatalf("unread count: %+v", count)
	}
	must(do(alice, "GET", "/notifications/unread-count?project="+bp.ID, ""), 404, "foreign count")
	must(do(alice, "GET", "/notifications?task_id="+task.ID, ""), 400, "task without project")

	must(do(alice, "POST", "/notifications/"+strconvInt64(p1.ID)+"/read", ""), 204, "mark one")
	must(do(alice, "POST", "/notifications/"+strconvInt64(p1.ID)+"/read", ""), 204, "mark one again")
	must(do(bob, "POST", "/notifications/"+strconvInt64(p1.ID)+"/read", ""), 404, "cross-user mark")
	must(do(alice, "POST", "/notifications/"+strconvInt64(foreign.ID)+"/read", ""), 404, "foreign mark")

	// Scope comes from the query only: a body (alone or alongside the query) is
	// refused and nothing is marked.
	must(do(alice, "POST", "/notifications/read-all", `{"project_id":"`+p.ID+`"}`), 400, "body scope refused")
	must(do(alice, "POST", "/notifications/read-all?project_id="+bp.ID, `{"project_id":"`+p.ID+`"}`), 400, "query and body refused")
	must(do(alice, "GET", "/notifications/unread-count?project_id="+p.ID, ""), 200, "count after refused", &count)
	if count.Count != 1 {
		t.Fatalf("unread count after refused mark: %+v", count)
	}
	must(do(alice, "POST", "/notifications/read-all?project_id=not-a-uuid", ""), 400, "bad query scope")

	must(do(alice, "POST", "/notifications/read-all?project_id="+p.ID, ""), 204, "mark project all")
	must(do(alice, "GET", "/notifications/unread-count?project_id="+p.ID, ""), 200, "count after read", &count)
	if count.Count != 0 {
		t.Fatalf("unread count after mark: %+v", count)
	}
	must(do(alice, "POST", "/notifications/read-all?project_id="+bp.ID, ""), 404, "foreign mark-all")

	storeRows, err := q.ListNotifications(ctx, store.ListNotificationsParams{
		RecipientID: aid,
		ProjectID:   pid,
		TaskID:      tid,
		UnreadOnly:  true,
		Lim:         100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(storeRows) != 0 {
		t.Fatalf("store unread rows after mark: %d", len(storeRows))
	}
	storeCount, err := q.CountUnreadNotifications(ctx, store.CountUnreadNotificationsParams{
		RecipientID: aid,
		ProjectID:   pid,
		TaskID:      tid,
	})
	if err != nil || storeCount != 0 {
		t.Fatalf("store count: %d %v", storeCount, err)
	}
	_ = p2

	// A removed member sees none of that project's notifications: the
	// composite FK to project_members cascades the rows away, so the queries
	// need no membership check of their own.
	if _, err := pool.Exec(ctx, "INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", p.ID, bob); err != nil {
		t.Fatal(err)
	}
	removed, err := q.CreateNotification(ctx, store.CreateNotificationParams{
		RecipientID: bid,
		ProjectID:   pid,
		Kind:        "project.member",
		Payload:     json.RawMessage(`{"name":"Notification Project"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	must(do(bob, "GET", "/notifications", ""), 200, "bob list as member", &bobListed)
	if len(bobListed) != 2 {
		t.Fatalf("bob notifications as member: got %d, want 2", len(bobListed))
	}
	if _, err := pool.Exec(ctx, "DELETE FROM project_members WHERE project_id = $1 AND user_id = $2", p.ID, bob); err != nil {
		t.Fatal(err)
	}
	must(do(bob, "GET", "/notifications", ""), 200, "bob list after removal", &bobListed)
	if len(bobListed) != 1 || bobListed[0].ID != foreign.ID {
		t.Fatalf("bob notifications after removal: %+v", bobListed)
	}
	bobCount, err := q.CountUnreadNotifications(ctx, store.CountUnreadNotificationsParams{RecipientID: bid})
	if err != nil || bobCount != 1 {
		t.Fatalf("bob unread count after removal: %d %v", bobCount, err)
	}
	if _, err := q.MarkNotificationRead(ctx, store.MarkNotificationReadParams{ID: removed.ID, RecipientID: bid}); err == nil {
		t.Fatal("removed member marked a cascaded notification read")
	}
}

// TestMarkNotificationsReadScopeFromQueryOnly needs no database: every case is
// refused before the handler touches the store.
func TestMarkNotificationsReadScopeFromQueryOnly(t *testing.T) {
	h := (&Server{}).Routes()
	const user = "00000000-0000-0000-0000-000000000001"
	const pid = "00000000-0000-0000-0000-0000000000aa"
	for _, c := range []struct{ name, path, body string }{
		{"body only", "/notifications/read-all", `{"project_id":"` + pid + `"}`},
		{"query and body", "/notifications/read-all?project_id=" + pid, `{"project_id":"` + pid + `"}`},
		{"empty json body", "/notifications/read-all", `{}`},
		{"bad query uuid", "/notifications/read-all?project_id=nope", ""},
		{"task without project", "/notifications/read-all?task_id=" + pid, ""},
	} {
		req := httptest.NewRequest("POST", c.path, strings.NewReader(c.body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Errorf("%s: got %d %q, want 400", c.name, rec.Code, rec.Body.String())
		}
	}
}

// Edge cases of the notifications API: membership scoping, cursor paging,
// parameter validation and the member-removal cascade.
// DATABASE_URL=... go test ./internal/api -run TestNotificationsEdgeCases
func TestNotificationsEdgeCases(t *testing.T) {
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

	n := time.Now().UnixNano()
	ids := map[string]string{} // name → user id; each has a GitHub identity
	for _, u := range []string{"owner", "member", "stranger"} {
		var id string
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ($1) RETURNING id::text", "notification-"+u).Scan(&id); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", id)
		if _, err := pool.Exec(ctx, "INSERT INTO identities (provider, provider_user_id, user_id, login) VALUES ('github', $1, $2, $3)",
			fmt.Sprint("notif", n, u), id, fmt.Sprintf("notif-%s-%d", u, n)); err != nil {
			t.Fatal(err)
		}
		ids[u] = id
	}
	owner, member, stranger := ids["owner"], ids["member"], ids["stranger"]

	srv := &Server{Q: store.New(pool), DB: pool}
	h := srv.Routes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("X-Login-Age", "0")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	must := func(rec *httptest.ResponseRecorder, code int, what string, out ...any) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %q, want %d", what, rec.Code, rec.Body.String(), code)
		}
		if len(out) > 0 && rec.Body.Len() > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), out[0]); err != nil {
				t.Fatalf("%s: %v", what, err)
			}
		}
	}
	uuid := func(s string) pgtype.UUID {
		t.Helper()
		var u pgtype.UUID
		if err := u.Scan(s); err != nil {
			t.Fatal(err)
		}
		return u
	}
	q := store.New(pool)
	create := func(recipient, project, task string) store.Notification {
		t.Helper()
		p := store.CreateNotificationParams{
			RecipientID: uuid(recipient),
			ProjectID:   uuid(project),
			Kind:        "test.edge",
			Payload:     json.RawMessage(`{}`),
		}
		if task != "" {
			p.TaskID = uuid(task)
		}
		nt, err := q.CreateNotification(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		return nt
	}
	unread := func(user, scope string) int64 {
		t.Helper()
		var c struct {
			Count int64 `json:"count"`
		}
		must(do(user, "GET", "/notifications/unread-count"+scope, ""), 200, "unread count "+scope, &c)
		return c.Count
	}

	var p, mp struct{ ID string }
	must(do(owner, "POST", "/projects", `{"name":"Notification Edge"}`), 201, "create project", &p)
	must(do(member, "POST", "/projects", `{"name":"Member Own"}`), 201, "create member project", &mp)
	proj := "/projects/" + p.ID
	must(do(owner, "POST", proj+"/members", fmt.Sprintf(`{"login":"notif-member-%d"}`, n)), 201, "add member")
	var b struct {
		Statuses []struct{ ID string }
	}
	must(do(owner, "GET", proj+"/board", ""), 200, "board", &b)
	var task struct{ ID string }
	must(do(owner, "POST", proj+"/tasks", `{"title":"Edge task","status_id":"`+b.Statuses[0].ID+`"}`), 201, "task", &task)

	var mine []store.Notification
	for i := 0; i < 7; i++ {
		tk := ""
		if i%2 == 0 {
			tk = task.ID
		}
		mine = append(mine, create(owner, p.ID, tk))
	}
	memberNote := create(member, p.ID, task.ID)

	t.Run("non-member project_id is 404", func(t *testing.T) {
		must(do(stranger, "GET", "/notifications?project_id="+p.ID, ""), 404, "list")
		must(do(stranger, "GET", "/notifications?project="+p.ID, ""), 404, "list (project alias)")
		must(do(stranger, "GET", "/notifications?project_id="+p.ID+"&task_id="+task.ID, ""), 404, "list task scope")
		must(do(stranger, "GET", "/notifications/unread-count?project_id="+p.ID, ""), 404, "count")
		must(do(stranger, "POST", "/notifications/read-all", `{"project_id":"`+p.ID+`"}`), 404, "read-all body")
		must(do(stranger, "POST", "/notifications/read-all?project_id="+p.ID, ""), 404, "read-all query")
		must(do(stranger, "POST", "/notifications/"+strconvInt64(mine[0].ID)+"/read?project_id="+p.ID, ""), 404, "mark one scoped")
		// An unknown project is indistinguishable from a foreign one.
		must(do(owner, "GET", "/notifications?project_id=00000000-0000-0000-0000-000000000000", ""), 404, "unknown project")
		if got := unread(owner, "?project_id="+p.ID); got < int64(len(mine)) {
			t.Fatalf("stranger's read-all touched owner's rows: unread %d", got)
		}
	})

	t.Run("task_id without project_id is 400", func(t *testing.T) {
		must(do(owner, "GET", "/notifications?task_id="+task.ID, ""), 400, "list")
		must(do(owner, "GET", "/notifications/unread-count?task_id="+task.ID, ""), 400, "count")
		must(do(owner, "POST", "/notifications/read-all?task_id="+task.ID, ""), 400, "read-all query")
		must(do(owner, "POST", "/notifications/read-all", `{"task_id":"`+task.ID+`"}`), 400, "read-all body")
		must(do(owner, "POST", "/notifications/"+strconvInt64(mine[0].ID)+"/read?task_id="+task.ID, ""), 400, "mark one")
		var scoped []store.Notification
		must(do(owner, "GET", "/notifications?project_id="+p.ID+"&task_id="+task.ID, ""), 200, "list task scope", &scoped)
		if len(scoped) != 4 {
			t.Fatalf("task-scoped list: got %d, want 4", len(scoped))
		}
	})

	t.Run("limit bounds", func(t *testing.T) {
		for _, l := range []string{"0", "101", "-1", "abc", "1.5"} {
			must(do(owner, "GET", "/notifications?limit="+l, ""), 400, "limit="+l)
		}
		var one, full []store.Notification
		must(do(owner, "GET", "/notifications?limit=1", ""), 200, "limit=1", &one)
		if len(one) != 1 {
			t.Fatalf("limit=1: got %d rows", len(one))
		}
		must(do(owner, "GET", "/notifications?limit=100", ""), 200, "limit=100", &full)
		if len(full) < len(mine) {
			t.Fatalf("limit=100: got %d rows, want >= %d", len(full), len(mine))
		}
		for _, bad := range []string{"0", "-5", "x"} {
			must(do(owner, "GET", "/notifications?before="+bad, ""), 400, "before="+bad)
		}
	})

	t.Run("before cursor paging", func(t *testing.T) {
		scope := "project_id=" + p.ID
		var all []store.Notification
		must(do(owner, "GET", "/notifications?"+scope, ""), 200, "full list", &all)
		if len(all) < len(mine) {
			t.Fatalf("full list: got %d, want >= %d", len(all), len(mine))
		}
		for i := 1; i < len(all); i++ {
			if all[i].ID >= all[i-1].ID {
				t.Fatalf("full list not newest-first: %d then %d", all[i-1].ID, all[i].ID)
			}
		}
		var paged []int64
		seen := map[int64]bool{}
		path := "/notifications?" + scope + "&limit=2"
		for pages := 0; ; pages++ {
			if pages > len(all) {
				t.Fatal("paging did not terminate")
			}
			var page []store.Notification
			must(do(owner, "GET", path, ""), 200, "page", &page)
			if len(page) > 2 {
				t.Fatalf("page over limit: %d", len(page))
			}
			if len(page) == 0 {
				break
			}
			for _, nt := range page {
				if seen[nt.ID] {
					t.Fatalf("duplicate %d across pages", nt.ID)
				}
				seen[nt.ID] = true
				paged = append(paged, nt.ID)
			}
			path = "/notifications?" + scope + "&limit=2&before=" + strconvInt64(page[len(page)-1].ID)
		}
		if len(paged) != len(all) {
			t.Fatalf("paged %d rows, full list has %d (gap)", len(paged), len(all))
		}
		for i := range all {
			if paged[i] != all[i].ID {
				t.Fatalf("page order differs at %d: %d vs %d", i, paged[i], all[i].ID)
			}
		}
		// Cursor composes with other filters.
		var tail []store.Notification
		must(do(owner, "GET", "/notifications?"+scope+"&task_id="+task.ID+"&before="+strconvInt64(mine[4].ID), ""), 200, "task + before", &tail)
		if len(tail) != 2 || tail[0].ID != mine[2].ID || tail[1].ID != mine[0].ID {
			t.Fatalf("task + before: %+v", tail)
		}
	})

	t.Run("marking another user's notification is 404", func(t *testing.T) {
		before := unread(member, "?project_id="+p.ID)
		if before < 1 {
			t.Fatalf("member unread before: %d", before)
		}
		id := strconvInt64(memberNote.ID)
		must(do(owner, "POST", "/notifications/"+id+"/read", ""), 404, "owner marks member's")
		must(do(owner, "PUT", "/notifications/"+id+"/read", ""), 404, "owner marks member's (PUT)")
		must(do(owner, "POST", "/notifications/"+id+"/read?project_id="+p.ID, ""), 404, "owner marks member's scoped")
		must(do(stranger, "POST", "/notifications/"+id+"/read", ""), 404, "stranger marks member's")
		must(do(owner, "POST", "/notifications/999999999999/read", ""), 404, "unknown id")
		must(do(owner, "POST", "/notifications/abc/read", ""), 404, "bad id")
		if got := unread(member, "?project_id="+p.ID); got != before {
			t.Fatalf("member unread changed: %d → %d", before, got)
		}
		// Owner's mark-all in the shared project leaves the member's rows alone.
		must(do(owner, "POST", "/notifications/read-all", `{"project_id":"`+p.ID+`"}`), 204, "owner read-all")
		if got := unread(member, "?project_id="+p.ID); got != before {
			t.Fatalf("owner read-all changed member unread: %d → %d", before, got)
		}
		must(do(member, "POST", "/notifications/"+id+"/read", ""), 204, "member marks own")
	})

	t.Run("removing a member cascades their notifications", func(t *testing.T) {
		create(member, p.ID, "")
		own := create(member, mp.ID, "")
		rows := func(user, project string) int {
			t.Helper()
			var c int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM notifications WHERE recipient_id = $1 AND project_id = $2", user, project).Scan(&c); err != nil {
				t.Fatal(err)
			}
			return c
		}
		if rows(member, p.ID) < 2 {
			t.Fatal("member should have notifications in the project before removal")
		}
		ownerRows := rows(owner, p.ID)
		must(do(owner, "DELETE", proj+"/members/"+member, ""), 204, "remove member")
		if c := rows(member, p.ID); c != 0 {
			t.Fatalf("member notifications after removal: %d, want 0", c)
		}
		if c := rows(owner, p.ID); c != ownerRows {
			t.Fatalf("owner notifications changed by removal: %d → %d", ownerRows, c)
		}
		if c := rows(member, mp.ID); c != 1 {
			t.Fatalf("member's other-project notifications: %d, want 1", c)
		}
		must(do(member, "GET", "/notifications?project_id="+p.ID, ""), 404, "former member lists project")
		must(do(member, "POST", "/notifications/"+strconvInt64(memberNote.ID)+"/read", ""), 404, "former member marks removed row")
		var left []store.Notification
		must(do(member, "GET", "/notifications", ""), 200, "former member list", &left)
		for _, nt := range left {
			if nt.ProjectID == uuid(p.ID) {
				t.Fatalf("removed project's notification still listed: %+v", nt)
			}
		}
		if len(left) == 0 || left[0].ID != own.ID {
			t.Fatalf("member's own-project notification missing: %+v", left)
		}
	})
}

func strconvInt64(n int64) string {
	return fmt.Sprintf("%d", n)
}
