package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// GitHubProfile is what login needs from GitHub's /user and /user/emails.
type GitHubProfile struct {
	ID        string // numeric GitHub id, as text
	Login     string
	Name      string
	Email     pgtype.Text
	AvatarURL pgtype.Text
}

// Beginner is satisfied by *pgxpool.Pool and pgx.Tx (nested → savepoint).
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// UpsertGitHubUser finds the user by GitHub id or creates them, refreshes
// profile + login from GitHub, and ensures a settings row. One transaction.
func UpsertGitHubUser(ctx context.Context, db Beginner, p GitHubProfile) (User, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return User{}, err
	}
	defer tx.Rollback(ctx)
	q := New(tx)

	var u User
	id, err := q.GetUserIDByIdentity(ctx, GetUserIDByIdentityParams{Provider: "github", ProviderUserID: p.ID})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// ponytail: concurrent first logins for one GitHub id → one hits the identity PK and fails; user retries.
		if u, err = q.CreateUser(ctx, CreateUserParams{Email: p.Email, Name: p.Name, AvatarUrl: p.AvatarURL}); err != nil {
			return User{}, err
		}
		if err = q.CreateIdentity(ctx, CreateIdentityParams{Provider: "github", ProviderUserID: p.ID, UserID: u.ID, Login: p.Login}); err != nil {
			return User{}, err
		}
	case err != nil:
		return User{}, err
	default:
		if u, err = q.UpdateUserProfile(ctx, UpdateUserProfileParams{ID: id, Email: p.Email, Name: p.Name, AvatarUrl: p.AvatarURL}); err != nil {
			return User{}, err
		}
		if err = q.UpdateIdentityLogin(ctx, UpdateIdentityLoginParams{Provider: "github", ProviderUserID: p.ID, Login: p.Login}); err != nil {
			return User{}, err
		}
	}
	if err = q.CreateUserSettings(ctx, u.ID); err != nil {
		return User{}, err
	}
	return u, tx.Commit(ctx)
}
