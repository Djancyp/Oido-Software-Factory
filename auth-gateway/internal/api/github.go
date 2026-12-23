package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/oauth2"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/session"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

const stateCookie = "oauth_state" // "state|pkce verifier|next"

func (s *Server) githubLogin(w http.ResponseWriter, r *http.Request) {
	state, verifier := rand.Text(), oauth2.GenerateVerifier()
	setCookie(w, stateCookie, state+"|"+verifier+"|"+url.QueryEscape(safeNext(r.URL.Query().Get("next"))), 10*time.Minute)
	http.Redirect(w, r, s.OAuth.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

func (s *Server) githubCallback(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(stateCookie)
	clearCookie(w, stateCookie)
	parts := strings.SplitN(cookieValue(c, err), "|", 3)
	if len(parts) != 3 || subtle.ConstantTimeCompare([]byte(parts[0]), []byte(r.URL.Query().Get("state"))) != 1 {
		http.Error(w, "login expired or invalid, try again", http.StatusBadRequest)
		return
	}
	verifier := parts[1]
	next, err := url.QueryUnescape(parts[2])
	if err != nil {
		next = "/"
	}
	next = safeNext(next)
	if r.URL.Query().Get("error") != "" { // user cancelled on GitHub
		// next went through safeNext: same-origin paths only, no //host or /\host.
		// nosemgrep: go.lang.security.injection.open-redirect.open-redirect
		http.Redirect(w, r, next, http.StatusFound)
		return
	}

	ctx := context.WithValue(r.Context(), oauth2.HTTPClient, s.HTTP)
	tok, err := s.OAuth.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		slog.Warn("github code exchange failed", "err", err)
		http.Error(w, "GitHub login failed, try again", http.StatusBadGateway)
		return
	}
	// The user token is used only here, never stored (ADR-005).
	p, err := s.githubProfile(r.Context(), tok.AccessToken)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := store.UpsertGitHubUser(r.Context(), s.DB, p)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if s.App != nil {
		// Login still succeeds on sync failure: old rows stay, next login retries.
		if err := s.syncUser(r.Context(), u.ID, tok.AccessToken); err != nil {
			slog.Warn("github installation sync failed", "user", u.ID.String(), "err", err)
		}
	}
	sid, err := s.Sessions.Create(r.Context(), u.ID.String())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	setCookie(w, sessionCookie, sid, session.TTL)
	// next went through safeNext: same-origin paths only, no //host or /\host.
	// nosemgrep: go.lang.security.injection.open-redirect.open-redirect
	http.Redirect(w, r, next, http.StatusFound)
}

func (s *Server) githubProfile(ctx context.Context, token string) (store.GitHubProfile, error) {
	var u struct {
		ID        int64   `json:"id"`
		Login     string  `json:"login"`
		Name      *string `json:"name"`
		AvatarURL string  `json:"avatar_url"`
	}
	if err := s.githubGet(ctx, token, "/user", &u); err != nil {
		return store.GitHubProfile{}, err
	}
	if u.ID == 0 || u.Login == "" {
		return store.GitHubProfile{}, fmt.Errorf("github /user: missing id/login")
	}
	p := store.GitHubProfile{
		ID: strconv.FormatInt(u.ID, 10), Login: u.Login, Name: u.Login,
		AvatarURL: pgtype.Text{String: u.AvatarURL, Valid: u.AvatarURL != ""},
	}
	if u.Name != nil && *u.Name != "" {
		p.Name = *u.Name
	}
	// Needs the App's "Email addresses" permission; without it, no email.
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if s.githubGet(ctx, token, "/user/emails", &emails) == nil {
		for _, e := range emails {
			if e.Primary && e.Verified {
				p.Email = pgtype.Text{String: e.Email, Valid: true}
			}
		}
	}
	return p, nil
}

func (s *Server) githubGet(ctx context.Context, token, path string, v any) error {
	return s.githubDo(ctx, http.MethodGet, token, path, nil, v)
}

// githubDo calls the GitHub REST API with a bearer token (user token, App
// JWT or installation token), sending in as JSON unless nil, and decodes a
// 2xx JSON response into out.
func (s *Server) githubDo(ctx context.Context, method, token, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.GitHubAPI+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	res, err := s.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("github %s %s: %s", method, path, res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// safeNext allows only same-site relative paths, so login can't be used as
// an open redirect ("//evil.com", "/\evil.com", tab/newline tricks).
func safeNext(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, `\`) {
		return "/"
	}
	for _, c := range next {
		if c < 0x20 || c == 0x7f {
			return "/"
		}
	}
	return next
}

func cookieValue(c *http.Cookie, err error) string {
	if err != nil {
		return ""
	}
	return c.Value
}
