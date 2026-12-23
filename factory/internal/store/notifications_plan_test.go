package store

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ListNotifications pages by id, so it must read straight off
// notifications_recipient_recent / _unread (recipient_id, id DESC, migration
// 000035) with no Sort node. Runs against the real dev Postgres:
// DATABASE_URL=... go test ./internal/store -run TestListNotificationsPlan
func TestListNotificationsPlan(t *testing.T) {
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

	var user pgtype.UUID
	if err := user.Scan("00000000-0000-0000-0000-000000000000"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		unreadOnly bool
		beforeID   pgtype.Int8
		index      string
	}{
		{"all first page", false, pgtype.Int8{}, "notifications_recipient_recent"},
		{"all next page", false, pgtype.Int8{Int64: 1 << 40, Valid: true}, "notifications_recipient_recent"},
		{"unread first page", true, pgtype.Int8{}, "notifications_recipient_unread"},
		{"unread next page", true, pgtype.Int8{Int64: 1 << 40, Valid: true}, "notifications_recipient_unread"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			// The table may be tiny or never analyzed (fresh CI database); take
			// seq and bitmap scans off so the planner shows the ordered index
			// path it would use at real sizes.
			for _, set := range []string{"SET LOCAL enable_seqscan = off", "SET LOCAL enable_bitmapscan = off"} {
				if _, err := tx.Exec(ctx, set); err != nil {
					t.Fatal(err)
				}
			}
			var raw []byte
			err = tx.QueryRow(ctx, "EXPLAIN (FORMAT JSON) "+listNotifications,
				user, pgtype.UUID{}, pgtype.UUID{}, tc.unreadOnly, tc.beforeID, int32(50),
			).Scan(&raw)
			if err != nil {
				t.Fatal(err)
			}
			var plans []struct {
				Plan planNode `json:"Plan"`
			}
			if err := json.Unmarshal(raw, &plans); err != nil || len(plans) != 1 {
				t.Fatalf("parse plan: %v %s", err, raw)
			}
			var sorted, usedIndex bool
			plans[0].Plan.walk(func(n *planNode) {
				if n.NodeType == "Sort" || n.NodeType == "Incremental Sort" {
					sorted = true
				}
				if n.RelationName == "notifications" && n.IndexName == tc.index {
					usedIndex = true
				}
			})
			if sorted || !usedIndex {
				t.Fatalf("want %s index scan with no Sort, got plan %s", tc.index, raw)
			}
		})
	}
}

type planNode struct {
	NodeType     string     `json:"Node Type"`
	RelationName string     `json:"Relation Name"`
	IndexName    string     `json:"Index Name"`
	Plans        []planNode `json:"Plans"`
}

func (n *planNode) walk(f func(*planNode)) {
	f(n)
	for i := range n.Plans {
		n.Plans[i].walk(f)
	}
}
