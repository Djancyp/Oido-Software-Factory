package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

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
		{"query and body", "/notifications/read?project_id=" + pid, `{"project_id":"` + pid + `"}`},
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

func strconvInt64(n int64) string {
	return fmt.Sprintf("%d", n)
}
