package store_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

// Runs against a migrated DB: DATABASE_URL=... go test ./internal/store
func TestUserRoundTrip(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) // leave no rows behind

	q := store.New(tx)
	created, err := q.CreateUser(ctx, store.CreateUserParams{Email: "t@example.com", PasswordHash: "x"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := q.GetUserByEmail(ctx, "t@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != created.ID {
		t.Fatalf("id mismatch: %v != %v", got.ID, created.ID)
	}
}
