package notify

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func uuid(t *testing.T, s string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := id.Scan(s); err != nil {
		t.Fatal(err)
	}
	return id
}

// An unlisted action has no fan-out and must not touch the database: the
// queries have no connection, so any query would panic.
func TestResolveUnlistedAction(t *testing.T) {
	var project, task pgtype.UUID
	user := uuid(t, "00000000-0000-0000-0000-000000000001")
	for _, action := range []string{"task.move", "agent.claim", ""} {
		ids, err := Resolve(context.Background(), store.New(nil), project, task, action, nil, audit.User(user))
		if err != nil || ids != nil {
			t.Fatalf("Resolve(%q) = %v, %v; want nil, nil", action, ids, err)
		}
	}
}

// Recipient resolution and actor exclusion, against the dev Postgres:
// DATABASE_URL=... go test ./internal/notify -run TestResolve
func TestResolve(t *testing.T) {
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
	one := func(dst any, sql string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, sql, args...).Scan(dst); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	var alice, bob, carol string
	one(&alice, "INSERT INTO users (name) VALUES ('alice') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)
	one(&bob, "INSERT INTO users (name) VALUES ('bob') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", bob)
	one(&carol, "INSERT INTO users (name) VALUES ('carol') RETURNING id::text")
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", carol)

	q := store.New(pool)
	key := fmt.Sprintf("N%d", time.Now().UnixNano()%100000)
	p, err := q.CreateProject(ctx, store.CreateProjectParams{OwnerID: uuid(t, alice), Name: "Notify", Key: key})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM projects WHERE id = $1", p.ID)
	exec("INSERT INTO project_members (project_id, user_id) VALUES ($1, $2), ($1, $3)", p.ID, bob, carol)

	var taskID string
	one(&taskID, `INSERT INTO tasks (project_id, number, status_id, position, title, priority, actionable)
		SELECT $1, 1, id, 'a1', 'Notify me', 'high', true FROM board_statuses WHERE project_id = $1 ORDER BY position LIMIT 1 RETURNING id::text`, p.ID)
	exec("UPDATE projects SET next_task_number = 2 WHERE id = $1", p.ID)
	// bob is both assignee and watcher: he must appear once.
	exec("INSERT INTO task_assignees (project_id, task_id, user_id) VALUES ($1, $2, $3), ($1, $2, $4)", p.ID, taskID, alice, bob)
	exec("INSERT INTO task_watchers (project_id, task_id, user_id) VALUES ($1, $2, $3), ($1, $2, $4)", p.ID, taskID, bob, carol)

	var token string
	one(&token, "INSERT INTO agent_tokens (project_id, user_id, name, hash) VALUES ($1, $2, 'bobs-agent', $3) RETURNING id::text", p.ID, bob, []byte(bob))

	project, task := p.ID, uuid(t, taskID)
	check := func(name, action string, actor audit.Actor, want ...string) {
		t.Helper()
		got, err := Resolve(ctx, q, project, task, action, nil, actor)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		wantSet := map[pgtype.UUID]bool{}
		for _, w := range want {
			wantSet[uuid(t, w)] = true
		}
		seen := map[pgtype.UUID]bool{}
		for _, id := range got {
			if seen[id] {
				t.Fatalf("%s: duplicate recipient %v in %v", name, id, got)
			}
			seen[id] = true
			if !wantSet[id] {
				t.Fatalf("%s: unexpected recipient %v in %v", name, id, got)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("%s: got %d recipients %v, want %d", name, len(got), got, len(want))
		}
	}

	check("user actor excluded", "task.approve", audit.User(uuid(t, alice)), bob, carol)
	check("user actor who is assignee and watcher excluded", "task.approve", audit.User(uuid(t, bob)), alice, carol)
	check("agent actor excludes token owner", "agent.release", audit.Agent(uuid(t, token)), alice, carol)
	check("github actor excludes nobody, deduped", "pr.feedback", audit.GitHub, alice, bob, carol)
}
