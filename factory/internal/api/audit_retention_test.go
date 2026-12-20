package api

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Retention drops whole old months; deleting an account removes the person's
// name from the trail (audit.md step 6).
func TestAuditRetentionAndForget(t *testing.T) {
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

	// --- retention: a 2001 month goes, this month stays
	exec("CREATE TABLE IF NOT EXISTS audit_events_2001_01 PARTITION OF audit_events FOR VALUES FROM ('2001-01-01 00:00Z') TO ('2001-02-01 00:00Z')")
	exec(`INSERT INTO audit_events (project_id, actor_kind, actor_name, action, created_at)
		VALUES (gen_random_uuid(), 'system', 'Factory', 'test.old', '2001-01-15')`)
	if _, err := pool.Exec(ctx, "SELECT audit_drop_partitions(0)"); err == nil {
		t.Fatal("keep 0 months allowed")
	}
	rows, _ := pool.Query(ctx, "SELECT audit_drop_partitions(13)")
	var dropped []string
	for rows.Next() {
		var d string
		rows.Scan(&d)
		dropped = append(dropped, d)
	}
	if !slices.Contains(dropped, "audit_events_2001_01") {
		t.Fatalf("dropped %v", dropped)
	}
	var current int
	pool.QueryRow(ctx, `SELECT count(*) FROM pg_class WHERE relname = 'audit_events_' || to_char(now() AT TIME ZONE 'UTC', 'YYYY_MM')`).Scan(&current)
	if current != 1 {
		t.Fatal("this month's partition was dropped")
	}

	// --- forget: bob's name, login and machine leave the trail when he's deleted
	var alice, bob, pid, tok string
	pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('alice') RETURNING id::text").Scan(&alice)
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)
	pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('Bob Realname') RETURNING id::text").Scan(&bob)
	pool.QueryRow(ctx, "INSERT INTO projects (owner_id, name, key) VALUES ($1, 'forget', 'FGT') RETURNING id::text", alice).Scan(&pid)
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", pid)
	exec("INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", pid, bob)
	pool.QueryRow(ctx, "INSERT INTO agent_tokens (project_id, user_id, name, hash) VALUES ($1, $2, 'bobs-laptop', 'x') RETURNING id::text", pid, bob).Scan(&tok)
	rec := func(kind, actor, action, detail string) {
		exec(`INSERT INTO audit_events (project_id, actor_kind, actor_id, actor_user, actor_name, action, detail)
			VALUES ($1, $2::audit_actor, $3, $4, CASE $2::text WHEN 'agent' THEN 'bobs-laptop · Bob Realname' ELSE 'Bob Realname' END, $5, $6)`,
			pid, kind, actor, bob, action, detail)
	}
	exec(`INSERT INTO audit_events (project_id, actor_kind, actor_id, actor_user, actor_name, action, detail)
		VALUES ($1, 'user', $2, $2, 'alice', 'member.add', jsonb_build_object('user_id', $3::text, 'login', 'bobreal'))`, pid, alice, bob)
	rec("user", bob, "task.create", `{"title":"x"}`)
	rec("agent", tok, "agent.claim", `{"client":{"runtime":"claude-code","host":"bobs-macbook"}}`)
	exec("DELETE FROM users WHERE id = $1", bob)

	var leaks int
	pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE project_id = $1
		AND (actor_name LIKE '%Bob%' OR detail::text LIKE '%bobreal%' OR detail::text LIKE '%bobs-macbook%')`, pid).Scan(&leaks)
	var names string
	pool.QueryRow(ctx, `SELECT string_agg(actor_name, ',' ORDER BY id) FROM audit_events WHERE project_id = $1 AND actor_user = $2`, pid, bob).Scan(&names)
	var runtime string
	pool.QueryRow(ctx, `SELECT detail->'client'->>'runtime' FROM audit_events WHERE project_id = $1 AND action = 'agent.claim'`, pid).Scan(&runtime)
	if leaks != 0 || names != "a deleted user,an agent of a deleted user" || runtime != "claude-code" {
		t.Fatalf("after delete: leaks %d, names %q, runtime %q", leaks, names, runtime)
	}
	// still append-only afterwards
	if _, err := pool.Exec(ctx, "UPDATE audit_events SET actor_name = 'x' WHERE project_id = $1", pid); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("maintenance left on: %v", err)
	}
}
