package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Members against the real dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestMembersFlow
func TestMembersFlow(t *testing.T) {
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
	n := time.Now().UnixNano()
	ids := map[string]string{} // name → user id; each has a GitHub identity
	for _, u := range []string{"owner", "dev", "stranger"} {
		var id string
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ($1) RETURNING id::text", u).Scan(&id); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", id)
		if _, err := pool.Exec(ctx, "INSERT INTO identities (provider, provider_user_id, user_id, login) VALUES ('github', $1, $2, $3)",
			fmt.Sprint(n, u), id, fmt.Sprintf("%s-%d", u, n)); err != nil {
			t.Fatal(err)
		}
		ids[u] = id
	}
	owner, dev, stranger := ids["owner"], ids["dev"], ids["stranger"]
	srv := &Server{Q: store.New(pool), DB: pool}
	h, agentAPI := srv.Routes(), srv.AgentRoutes()
	do := func(user, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", user)
		req.Header.Set("X-Login-Age", "0")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	must := func(rec *httptest.ResponseRecorder, code int, what string, out ...any) {
		t.Helper()
		if rec.Code != code {
			t.Fatalf("%s: got %d %q, want %d", what, rec.Code, rec.Body.String(), code)
		}
		if len(out) > 0 {
			json.Unmarshal(rec.Body.Bytes(), out[0])
		}
	}

	var p struct{ ID string }
	must(do(owner, "POST", "/projects", `{"name":"Team"}`), 201, "create", &p)
	proj := "/projects/" + p.ID
	var ms []struct {
		ID    string
		Owner bool
	}
	must(do(owner, "GET", proj+"/members", ""), 200, "owner lists", &ms)
	if len(ms) != 1 || ms[0].ID != owner || !ms[0].Owner {
		t.Fatalf("owner is the first member: %+v", ms)
	}

	must(do(dev, "GET", proj+"/board", ""), 404, "non-member board")
	must(do(dev, "POST", proj+"/members", fmt.Sprintf(`{"login":"dev-%d"}`, n)), 404, "non-owner adds")
	must(do(owner, "POST", proj+"/members", `{"login":"nobody-here"}`), 422, "unknown login")
	must(do(owner, "POST", proj+"/members", fmt.Sprintf(`{"login":"@DEV-%d"}`, n)), 201, "add by login, any case")
	must(do(owner, "POST", proj+"/members", fmt.Sprintf(`{"login":"dev-%d"}`, n)), 201, "add again (idempotent)")

	// A member works the board and sees the project in their list...
	must(do(dev, "GET", proj+"/board", ""), 200, "member board")
	var lst []struct{ ID string }
	must(do(dev, "GET", "/projects", ""), 200, "member list", &lst)
	if len(lst) != 1 || lst[0].ID != p.ID {
		t.Fatalf("member's projects: %+v", lst)
	}
	var b struct {
		Statuses []struct{ ID string }
	}
	must(do(dev, "GET", proj+"/board", ""), 200, "board", &b)
	must(do(dev, "POST", proj+"/tasks", fmt.Sprintf(`{"title":"x","status_id":%q}`, b.Statuses[0].ID)), 201, "member creates task")
	// ...but not the settings.
	must(do(dev, "PATCH", proj, `{"name":"Mine"}`), 404, "member renames")
	must(do(dev, "DELETE", proj, ""), 404, "member deletes")
	must(do(dev, "PUT", proj+"/repos/1", ""), 404, "member allocates repo")
	must(do(dev, "POST", proj+"/members", fmt.Sprintf(`{"login":"stranger-%d"}`, n)), 404, "member adds")
	must(do(stranger, "GET", proj+"/members", ""), 404, "stranger lists")

	// Tokens are per member: dev mints one, the owner sees whose it is.
	var tok struct{ ID, Token string }
	must(do(dev, "POST", proj+"/agent-tokens", `{"name":"dev-laptop"}`), 201, "member token", &tok)
	var toks []struct {
		Name     string
		UserName string `json:"user_name"`
		Mine     bool
	}
	must(do(owner, "GET", proj+"/agent-tokens", ""), 200, "owner lists tokens", &toks)
	if len(toks) != 1 || toks[0].UserName != "dev" || toks[0].Mine {
		t.Fatalf("tokens as owner: %+v", toks)
	}
	claim := func(code int, what string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/agent/claim", nil)
		req.Header.Set("Authorization", "Bearer "+tok.Token)
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
		must(rec, code, what)
	}
	claim(204, "member's token works (nothing ready)")

	// Owner can't be removed; removing dev revokes their token.
	must(do(owner, "DELETE", proj+"/members/"+owner, ""), 404, "remove owner")
	must(do(owner, "DELETE", proj+"/members/"+dev, ""), 204, "remove member")
	claim(401, "removed member's token")
	must(do(dev, "GET", proj+"/board", ""), 404, "removed member board")

	// A member can leave on their own.
	must(do(owner, "POST", proj+"/members", fmt.Sprintf(`{"login":"stranger-%d"}`, n)), 201, "add stranger")
	must(do(stranger, "DELETE", proj+"/members/"+stranger, ""), 204, "leave")
	must(do(stranger, "GET", proj+"/board", ""), 404, "after leaving")
	must(do(owner, "DELETE", proj, ""), 204, "cleanup")
}
