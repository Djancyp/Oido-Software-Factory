// Package api is the gateway's HTTP surface. Paths here are as the gateway
// sees them; Traefik serves them publicly under /api.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/oauth2"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/session"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

const sessionCookie = "sid"

type Server struct {
	DB        store.Beginner
	Q         *store.Queries
	Sessions  *session.Store
	OAuth     *oauth2.Config // GitHub App client id/secret, callback URL
	GitHubAPI string         // https://api.github.com
	HTTP      *http.Client
	App       *GitHubApp // nil → installs, webhook, /me/installations not served
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/github", s.githubLogin)
	mux.HandleFunc("GET /auth/github/callback", s.githubCallback)
	mux.HandleFunc("POST /auth/logout", s.logout)
	mux.Handle("GET /me", s.requireSession(s.me))
	// Traefik forwardAuth target for other services: 2xx + X-User-Id, else 401.
	// Traefik always calls it with GET, so services must do their own CSRF check.
	mux.Handle("GET /auth/verify", s.requireSession(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-User-Id", userID(r.Context()).String())
		w.WriteHeader(http.StatusNoContent)
	}))
	if s.App != nil {
		mux.Handle("GET /github/install", s.requireSession(s.githubInstall))
		mux.HandleFunc("GET /github/setup", s.githubSetup)
		mux.HandleFunc("POST /github/webhook", s.githubWebhook) // HMAC-checked; no cookies
		mux.Handle("GET /me/installations", s.requireSession(s.myInstallations))
	}
	// SameSite=Lax already keeps the cookie off cross-site POSTs; this also
	// rejects cross-origin browser writes outright.
	return http.NewCrossOriginProtection().Handler(mux)
}

type ctxKey struct{}

func userID(ctx context.Context) pgtype.UUID { return ctx.Value(ctxKey{}).(pgtype.UUID) }

func (s *Server) requireSession(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		uid, refreshed, err := s.Sessions.Get(r.Context(), c.Value)
		if errors.Is(err, session.ErrNotFound) {
			clearCookie(w, sessionCookie)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		} else if err != nil {
			s.fail(w, r, err)
			return
		}
		var id pgtype.UUID
		if err := id.Scan(uid); err != nil {
			s.fail(w, r, err)
			return
		}
		if refreshed {
			setCookie(w, sessionCookie, c.Value, session.TTL)
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	me, err := s.Q.GetMe(r.Context(), userID(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, map[string]any{
		"id": me.ID, "name": me.Name, "email": me.Email,
		"avatar_url": me.AvatarUrl, "github_login": me.GithubLogin,
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if err := s.Sessions.Delete(r.Context(), c.Value); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	clearCookie(w, sessionCookie)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "path", r.URL.Path, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func setCookie(w http.ResponseWriter, name, value string, maxAge time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}

func clearCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
}
