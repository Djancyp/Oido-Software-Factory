package api

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/session"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

// Installation sync + webhook against a fake GitHub and the real dev Postgres
// (gateway and factory migrations applied): DATABASE_URL=... go test ./internal/api
func TestInstallationSync(t *testing.T) {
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
	key, _ := rsa.GenerateKey(rand.Reader, 2048)

	n := time.Now().UnixNano()
	instA, instB := n, n+1 // A active, B suspended
	repo1, repo2, repo3 := n+10, n+11, n+12
	var mu sync.Mutex
	reposA := []ghRepo{{ID: repo1, FullName: "acme/one", Private: true, Stars: 42}, {ID: repo2, FullName: "acme/two"}}
	userInstalls := []int64{instA, instB}

	inst := func(id int64) map[string]any {
		m := map[string]any{"id": id, "account": map[string]any{"login": fmt.Sprint("acct", id), "type": "Organization"}, "suspended_at": nil}
		if id == instB {
			m["suspended_at"] = "2026-01-01T00:00:00Z"
		}
		return m
	}
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		appJWT := func() bool { // RS256 by the App key, iss = App id
			p := strings.Split(auth, ".")
			if len(p) != 3 {
				return false
			}
			sig, _ := base64.RawURLEncoding.DecodeString(p[2])
			sum := sha256.Sum256([]byte(p[0] + "." + p[1]))
			claims, _ := base64.RawURLEncoding.DecodeString(p[1])
			return rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, sum[:], sig) == nil && strings.Contains(string(claims), `"iss":"42"`)
		}
		switch {
		case r.URL.Path == "/user/installations" && auth == "user-tok":
			var out []map[string]any
			for _, id := range userInstalls {
				out = append(out, inst(id))
			}
			json.NewEncoder(w).Encode(map[string]any{"installations": out})
		case r.Method == "POST" && r.URL.Path == fmt.Sprintf("/app/installations/%d/access_tokens", instA) && appJWT():
			w.WriteHeader(http.StatusCreated)
			json.NewEncoder(w).Encode(map[string]any{"token": "inst-tok"})
		case r.URL.Path == fmt.Sprintf("/app/installations/%d", instA) && appJWT():
			json.NewEncoder(w).Encode(inst(instA))
		case strings.HasSuffix(r.URL.Path, "/languages") && auth == "inst-tok":
			json.NewEncoder(w).Encode(map[string]int{"Go": 900, "Shell": 100})
		case r.URL.Path == "/installation/repositories" && auth == "inst-tok":
			json.NewEncoder(w).Encode(map[string]any{"repositories": reposA})
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.String(), http.StatusNotFound)
		}
	}))
	defer gh.Close()

	s := &Server{DB: pool, Q: store.New(pool), Sessions: session.New(rdb), GitHubAPI: gh.URL, HTTP: gh.Client(),
		App: &GitHubApp{ID: "42", Slug: "oido", Key: key, WebhookSecret: []byte("whsec")}}
	h := s.Routes()

	var uid pgtype.UUID
	if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", uid)
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id IN ($1, $2)", instA, instB)

	repoNames := func() string {
		rows, _ := pool.Query(ctx, "SELECT string_agg(full_name, ',' ORDER BY full_name) FROM installation_repos WHERE installation_id = $1", instA)
		var s pgtype.Text
		for rows.Next() {
			rows.Scan(&s)
		}
		return s.String
	}

	// 1. login-time sync: both installations linked, A's repos stored, B suspended.
	if err := s.syncUser(ctx, uid, "user-tok"); err != nil {
		t.Fatal(err)
	}
	if got := repoNames(); got != "acme/one,acme/two" {
		t.Fatalf("repos after sync: %q", got)
	}
	req := httptest.NewRequest("GET", "/me/installations", nil)
	sid, err := s.Sessions.Create(ctx, uid.String())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Sessions.Delete(ctx, sid)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sid})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if body := rec.Body.String(); rec.Code != 200 || !strings.Contains(body, `"full_name":"acme/one"`) || !strings.Contains(body, `"suspended":true`) {
		t.Fatalf("/me/installations: %d %s", rec.Code, body)
	}

	// 2. factory allocates repo1 (raw insert; factory tables share the DB).
	var proj string
	if err := pool.QueryRow(ctx, "INSERT INTO projects (owner_id, name, key) VALUES ($1, 'p', 'PP') RETURNING id::text", uid).Scan(&proj); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO project_repos (project_id, installation_id, github_repo_id) VALUES ($1, $2, $3)", proj, instA, repo1); err != nil {
		t.Fatal(err)
	}
	allocated := func() (n int) {
		pool.QueryRow(ctx, "SELECT count(*) FROM project_repos WHERE project_id = $1", proj).Scan(&n)
		return
	}

	// 3. webhook: bad signature rejected; repos changed on GitHub → synced,
	//    repo2 dropped, repo1 renamed — its allocation must survive.
	mu.Lock()
	reposA = []ghRepo{{ID: repo1, FullName: "acme/one-renamed", Private: true, Stars: 43}, {ID: repo3, FullName: "acme/three"}}
	mu.Unlock()
	hook := func(event, body, secret string) int {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		req := httptest.NewRequest("POST", "/github/webhook", strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	body := fmt.Sprintf(`{"action":"added","installation":{"id":%d}}`, instA)
	if code := hook("installation_repositories", body, "wrong"); code != http.StatusUnauthorized {
		t.Fatalf("forged webhook: %d", code)
	}
	if code := hook("installation_repositories", body, "whsec"); code != http.StatusNoContent {
		t.Fatalf("webhook: %d", code)
	}
	s.bg.Wait() // the sync runs after the 204
	if got := repoNames(); got != "acme/one-renamed,acme/three" {
		t.Fatalf("repos after webhook: %q", got)
	}
	if allocated() != 1 {
		t.Fatal("allocation of still-granted repo was lost on sync")
	}
	var stars int
	var langs string
	pool.QueryRow(ctx, "SELECT stargazers_count, languages::text FROM installation_repos WHERE repo_id = $1", repo1).Scan(&stars, &langs)
	if stars != 43 || langs != `{"Go": 900, "Shell": 100}` {
		t.Fatalf("repo stats not refreshed: stars=%d languages=%s", stars, langs)
	}

	// 4. user loses access to B on GitHub → unlinked on next sync.
	mu.Lock()
	userInstalls = []int64{instA}
	mu.Unlock()
	if err := s.syncUser(ctx, uid, "user-tok"); err != nil {
		t.Fatal(err)
	}
	var links int
	pool.QueryRow(ctx, "SELECT count(*) FROM user_installations WHERE user_id = $1", uid).Scan(&links)
	if links != 1 {
		t.Fatalf("user_installations after access loss: %d", links)
	}

	// 5. uninstall → installation, repos and allocations gone.
	if code := hook("installation", fmt.Sprintf(`{"action":"deleted","installation":{"id":%d}}`, instA), "whsec"); code != http.StatusNoContent {
		t.Fatalf("delete webhook: %d", code)
	}
	if repoNames() != "" || allocated() != 0 {
		t.Fatal("uninstall left repos or allocations behind")
	}
}
