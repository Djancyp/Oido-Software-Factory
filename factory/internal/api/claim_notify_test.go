package api

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Migration 000034: a heartbeat (lease-only update) sends no board event;
// claim, note and release still do.
func TestClaimNotifySkipsLease(t *testing.T) {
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

	var user, pid, sid, task, tok string
	one(&user, "INSERT INTO users (name) VALUES ('t') RETURNING id::text")
	defer pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", user)
	one(&pid, "INSERT INTO projects (owner_id, name, key) VALUES ($1, 'cn', 'CNT') RETURNING id::text", user)
	one(&sid, "INSERT INTO board_statuses (project_id, name, color, category, position) VALUES ($1, 'Doing', '#808080', 'active', 'a1V') RETURNING id::text", pid)
	one(&task, "INSERT INTO tasks (project_id, number, status_id, position, title) VALUES ($1, 1, $2, 'a1V', 't') RETURNING id::text", pid, sid)
	one(&tok, "INSERT INTO agent_tokens (project_id, user_id, name, hash) VALUES ($1, $2, 'a', $3) RETURNING id::text", pid, user, []byte(pid))

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "LISTEN board"); err != nil {
		t.Fatal(err)
	}
	notified := func() bool {
		t.Helper()
		got := false
		for {
			wctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			n, err := conn.Conn().WaitForNotification(wctx)
			cancel()
			if err != nil {
				return got
			}
			if n.Payload == pid {
				got = true
			}
		}
	}

	exec(`INSERT INTO task_claims (task_id, project_id, token_id, status_id, from_status, role, lease_until)
		VALUES ($1, $2, $3, $4, $4, 'code', now() + interval '1 minute')`, task, pid, tok, sid)
	if !notified() {
		t.Fatal("claim: no board event")
	}
	exec("UPDATE task_claims SET lease_until = now() + interval '5 minutes' WHERE task_id = $1", task)
	if notified() {
		t.Fatal("heartbeat (lease only): board event sent")
	}
	exec("UPDATE task_claims SET lease_until = now() + interval '6 minutes', note = 'running tests', note_at = now() WHERE task_id = $1", task)
	if !notified() {
		t.Fatal("note: no board event")
	}
	exec("DELETE FROM task_claims WHERE task_id = $1", task)
	if !notified() {
		t.Fatal("release: no board event")
	}
}
