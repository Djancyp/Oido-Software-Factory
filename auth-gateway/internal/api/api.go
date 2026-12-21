// Package api is the gateway's HTTP surface. Paths here are as the gateway
// sees them; Traefik serves them publicly under /api.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/oauth2"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/events"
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
	App       *GitHubApp        // nil → installs, webhook, /me/installations not served
	Events    *events.Publisher // nil → issues/label webhooks dropped (sync off)

	bg sync.WaitGroup // background installation syncs (webhook); tests Wait on it
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /auth/github", s.githubLogin)
	mux.HandleFunc("GET /auth/github/callback", s.githubCallback)
	mux.HandleFunc("POST /auth/logout", s.logout)
	mux.Handle("GET /me", s.requireSession(s.me))
	mux.Handle("GET /me/settings", s.requireSession(s.settings))
	mux.Handle("PATCH /me/settings", s.requireSession(s.updateSettings))
	// Traefik forwardAuth target for other services: 2xx + X-User-Id and
	// X-Login-Age (seconds since login), else 401. Traefik always calls it with
	// GET, so services must do their own CSRF check and decide themselves which
	// routes need a recent login (ADR-005).
	mux.Handle("GET /auth/verify", s.requireSession(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-User-Id", userID(r.Context()).String())
		w.Header().Set("X-Login-Age", strconv.FormatInt(loginAge(r.Context()), 10))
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

type loginAtKey struct{}

// loginAge is the seconds since the session's login. A session without a
// recorded login time has the zero time, so its age is centuries: always stale.
func loginAge(ctx context.Context) int64 {
	at := ctx.Value(loginAtKey{}).(time.Time)
	return max(0, int64(time.Since(at)/time.Second))
}

func (s *Server) requireSession(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		sess, refreshed, err := s.Sessions.Get(r.Context(), c.Value)
		if errors.Is(err, session.ErrNotFound) {
			clearCookie(w, sessionCookie)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		} else if err != nil {
			s.fail(w, r, err)
			return
		}
		var id pgtype.UUID
		if err := id.Scan(sess.UserID); err != nil {
			s.fail(w, r, err)
			return
		}
		if refreshed {
			setCookie(w, sessionCookie, c.Value, session.TTL)
		}
		ctx := context.WithValue(r.Context(), ctxKey{}, id)
		next(w, r.WithContext(context.WithValue(ctx, loginAtKey{}, sess.LoginAt)))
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

// Theme slugs are owned by the storefront; the gateway only checks their shape
// (the DB CHECK mirrors this).
var themeRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	st, err := s.Q.GetUserSettings(r.Context(), userID(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, map[string]any{"theme": st.Theme})
}

func (s *Server) updateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Theme *string `json:"theme"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	arg := store.UpdateUserSettingsParams{UserID: userID(r.Context())}
	if body.Theme != nil {
		if !themeRe.MatchString(*body.Theme) {
			http.Error(w, "invalid theme", http.StatusBadRequest)
			return
		}
		arg.Theme = pgtype.Text{String: *body.Theme, Valid: true}
	}
	st, err := s.Q.UpdateUserSettings(r.Context(), arg)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, map[string]any{"theme": st.Theme})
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
