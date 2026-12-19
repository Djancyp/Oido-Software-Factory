package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/session"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

func TestSafeNext(t *testing.T) {
	for in, want := range map[string]string{
		"": "/", "/": "/", "/repos?x=1": "/repos?x=1",
		"//evil.com": "/", "/\\evil.com": "/", "https://evil.com": "/",
		"/\t/evil.com": "/", "evil": "/",
	} {
		if got := safeNext(in); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}
}

// Full login → /me → logout against a fake GitHub and the real dev Postgres + Redis:
// DATABASE_URL=... REDIS_URL=... go test ./internal/api
func TestGitHubLoginFlow(t *testing.T) {
	dbURL, redisURL := os.Getenv("DATABASE_URL"), os.Getenv("REDIS_URL")
	if dbURL == "" || redisURL == "" {
		t.Skip("DATABASE_URL / REDIS_URL not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ropt, _ := redis.ParseURL(redisURL)
	rdb := redis.NewClient(ropt)
	defer rdb.Close()

	ghID := time.Now().UnixNano() // unique per run
	var challenge string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/login/oauth/access_token":
			r.ParseForm()
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if r.Form.Get("code") != "good-code" || base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
				http.Error(w, "bad code or PKCE", http.StatusBadRequest)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"access_token": "gho_x", "token_type": "bearer"})
		case "/user":
			json.NewEncoder(w).Encode(map[string]any{"id": ghID, "login": "octo", "name": nil, "avatar_url": "https://a/x.png"})
		case "/user/emails":
			json.NewEncoder(w).Encode([]map[string]any{
				{"email": "old@x.io", "primary": false, "verified": true},
				{"email": "me@x.io", "primary": true, "verified": true},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer gh.Close()

	s := &Server{
		DB: pool, Q: store.New(pool), Sessions: session.New(rdb), GitHubAPI: gh.URL, HTTP: gh.Client(),
		OAuth: &oauth2.Config{ClientID: "id", ClientSecret: "secret",
			Endpoint:    oauth2.Endpoint{AuthURL: gh.URL + "/login/oauth/authorize", TokenURL: gh.URL + "/login/oauth/access_token"},
			RedirectURL: "https://oido.localhost/api/auth/github/callback"},
	}
	h := s.Routes()
	do := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	cookie := func(rec *httptest.ResponseRecorder, name string) *http.Cookie {
		for _, c := range rec.Result().Cookies() {
			if c.Name == name {
				return c
			}
		}
		t.Fatalf("no %s cookie", name)
		return nil
	}

	// 1. start login
	rec := do(httptest.NewRequest("GET", "/auth/github?next=/repos", nil))
	loc, _ := url.Parse(rec.Header().Get("Location"))
	challenge = loc.Query().Get("code_challenge")
	if rec.Code != http.StatusFound || challenge == "" || loc.Query().Get("code_challenge_method") != "S256" {
		t.Fatalf("login redirect: %d %s", rec.Code, loc)
	}
	state, stateC := loc.Query().Get("state"), cookie(rec, stateCookie)

	// 2. callback with forged state is rejected
	req := httptest.NewRequest("GET", "/auth/github/callback?code=good-code&state=forged", nil)
	req.AddCookie(stateC)
	if rec := do(req); rec.Code != http.StatusBadRequest {
		t.Fatalf("forged state: %d", rec.Code)
	}

	// 3. real callback → session, redirect to next
	req = httptest.NewRequest("GET", "/auth/github/callback?code=good-code&state="+state, nil)
	req.AddCookie(stateC)
	rec = do(req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/repos" {
		t.Fatalf("callback: %d %q %s", rec.Code, rec.Header().Get("Location"), rec.Body)
	}
	sid := cookie(rec, sessionCookie)
	if !sid.HttpOnly || !sid.Secure || sid.SameSite != http.SameSiteLaxMode {
		t.Fatalf("weak session cookie: %+v", sid)
	}

	// 4. /me
	req = httptest.NewRequest("GET", "/me", nil)
	req.AddCookie(sid)
	rec = do(req)
	var me map[string]any
	json.Unmarshal(rec.Body.Bytes(), &me)
	if rec.Code != 200 || me["github_login"] != "octo" || me["name"] != "octo" || me["email"] != "me@x.io" {
		t.Fatalf("/me: %d %s", rec.Code, rec.Body)
	}
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", me["id"])

	// 4b. settings: default theme, bad slug rejected, update persists
	settings := func(method, body string) (int, string) {
		req := httptest.NewRequest(method, "/me/settings", strings.NewReader(body))
		req.AddCookie(sid)
		rec := do(req)
		var st struct{ Theme string }
		json.Unmarshal(rec.Body.Bytes(), &st)
		return rec.Code, st.Theme
	}
	if code, theme := settings("GET", ""); code != 200 || theme != "system" {
		t.Fatalf("GET /me/settings: %d %q", code, theme)
	}
	if code, _ := settings("PATCH", `{"theme":"Bad Theme"}`); code != http.StatusBadRequest {
		t.Fatalf("PATCH bad theme: %d", code)
	}
	if code, theme := settings("PATCH", `{"theme":"tokyo-night"}`); code != 200 || theme != "tokyo-night" {
		t.Fatalf("PATCH theme: %d %q", code, theme)
	}
	if _, theme := settings("GET", ""); theme != "tokyo-night" {
		t.Fatalf("theme not persisted: %q", theme)
	}

	// 5. cross-site logout blocked, same-origin logout works
	req = httptest.NewRequest("POST", "/auth/logout", nil)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(sid)
	if rec := do(req); rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site logout: %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "/auth/logout", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.AddCookie(sid)
	if rec := do(req); rec.Code != http.StatusNoContent {
		t.Fatalf("logout: %d", rec.Code)
	}

	// 6. session gone
	req = httptest.NewRequest("GET", "/me", nil)
	req.AddCookie(sid)
	if rec := do(req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("/me after logout: %d", rec.Code)
	}
}
