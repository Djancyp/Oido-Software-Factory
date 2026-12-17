package store_test

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

// Runs against a migrated DB: DATABASE_URL=... go test ./internal/store
func TestGitHubLoginAndSettings(t *testing.T) {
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

	p := store.GitHubProfile{ID: "424242", Login: "octo", Name: "Octo"}
	first, err := store.UpsertGitHubUser(ctx, tx, p)
	if err != nil {
		t.Fatal(err)
	}

	// second login: same user, profile + login refreshed
	p.Login, p.Name = "octo-renamed", "Octo Cat"
	p.Email = pgtype.Text{String: "o@example.com", Valid: true}
	second, err := store.UpsertGitHubUser(ctx, tx, p)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != first.ID {
		t.Fatalf("second login made new user: %v != %v", second.ID, first.ID)
	}

	q := store.New(tx)
	me, err := q.GetMe(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if me.GithubLogin != "octo-renamed" || me.Name != "Octo Cat" || me.Email.String != "o@example.com" {
		t.Fatalf("profile not refreshed: %+v", me)
	}

	s, err := q.GetUserSettings(ctx, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.Theme != "system" {
		t.Fatalf("default theme = %q", s.Theme)
	}
	s, err = q.UpdateUserSettings(ctx, store.UpdateUserSettingsParams{UserID: first.ID, Theme: pgtype.Text{String: "dark", Valid: true}})
	if err != nil || s.Theme != "dark" {
		t.Fatalf("update theme: %v %q", err, s.Theme)
	}
	s, err = q.UpdateUserSettings(ctx, store.UpdateUserSettingsParams{UserID: first.ID}) // NULL keeps value
	if err != nil || s.Theme != "dark" {
		t.Fatalf("partial update clobbered theme: %v %q", err, s.Theme)
	}
}
