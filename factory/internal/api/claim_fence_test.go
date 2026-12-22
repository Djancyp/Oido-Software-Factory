package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/files"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// A claim carries a fencing id: after the lease expires and the same token
// reclaims the task, the old run's calls get 410 and the new run's succeed.
func TestClaimFencing(t *testing.T) {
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
	var alice string
	pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(&alice)
	defer pool.Exec(ctx, "DELETE FROM users WHERE id = $1", alice)
	srv := &Server{Q: store.New(pool), DB: pool}
	owner, agentAPI := srv.Routes(), srv.AgentRoutes()
	do := func(method, path, body string, out any) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("X-User-Id", alice)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		rec := httptest.NewRecorder()
		owner.ServeHTTP(rec, req)
		if out != nil && rec.Code < 300 {
			json.Unmarshal(rec.Body.Bytes(), out)
		}
		return rec.Code
	}
	var proj, ready, task, tok struct{ ID, Token string }
	if do("POST", "/projects", `{"name":"Fence"}`, &proj) != 201 {
		t.Fatal("project")
	}
	defer do("DELETE", "/projects/"+proj.ID, "", nil)
	P := "/projects/" + proj.ID
	do("POST", P+"/statuses", `{"name":"Ready","category":"todo"}`, &ready)
	do("PATCH", P+"/statuses/"+ready.ID, `{"agent_role":"code"}`, nil)
	do("POST", P+"/tasks", fmt.Sprintf(`{"title":"t","status_id":%q,"priority":"normal"}`, ready.ID), &task)
	do("PATCH", P+"/tasks/"+task.ID, `{"actionable":true}`, nil)
	do("POST", P+"/agent-tokens", `{"name":"daemon"}`, &tok)

	ag := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+tok.Token)
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
		return rec.Code
	}
	type claimed struct {
		ClaimID int64 `json:"claim_id"`
	}
	claim := func() int64 {
		req := httptest.NewRequest("POST", "/agent/claim", nil)
		req.Header.Set("Authorization", "Bearer "+tok.Token)
		rec := httptest.NewRecorder()
		agentAPI.ServeHTTP(rec, req)
		var c claimed
		json.Unmarshal(rec.Body.Bytes(), &c)
		if rec.Code != 200 || c.ClaimID == 0 {
			t.Fatalf("claim: %d %s", rec.Code, rec.Body.String())
		}
		return c.ClaimID
	}
	A := claim()
	pool.Exec(ctx, "UPDATE task_claims SET lease_until = now() - interval '1 minute' WHERE task_id = $1", task.ID)
	if err := srv.ReapOnce(ctx); err != nil {
		t.Fatal(err)
	}
	B := claim()
	if B == A {
		t.Fatalf("claim ids repeat: %d", A)
	}
	srv.Files = &files.Store{} // the fence answers before any file is read; dropped again before the project is deleted
	defer func() { srv.Files = nil }()
	C := "/agent/claims/" + task.ID
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/heartbeat", ""},
		{"POST", "/comments", `{"body":"hi"}`},
		{"GET", "/attachments/content?path=a.txt", ""},
		{"POST", "/release", `{"reason":"blocked","note":"x"}`},
		{"POST", "/complete", `{"summary":"done"}`},
	} {
		sep := "?"
		if strings.Contains(c.path, "?") {
			sep = "&"
		}
		if code := ag(c.method, C+c.path+sep+"claim="+fmt.Sprint(A), c.body); code != 410 {
			t.Errorf("%s with the old claim: %d, want 410", c.path, code)
		}
	}
	if code := ag("POST", C+"/heartbeat?claim=abc", ""); code != 400 {
		t.Errorf("claim=abc: %d", code)
	}
	cur := fmt.Sprint(B)
	if code := ag("POST", C+"/heartbeat?claim="+cur, ""); code != 200 {
		t.Errorf("heartbeat with the current claim: %d", code)
	}
	if code := ag("POST", C+"/comments?claim="+cur, `{"body":"hi"}`); code >= 300 {
		t.Errorf("comment with the current claim: %d", code)
	}
	if code := ag("GET", C+"/attachments/content?claim="+cur+"&path=a.txt", ""); code != 404 { // past the fence: no such file
		t.Errorf("attachment with the current claim: %d", code)
	}
	if code := ag("POST", C+"/heartbeat", ""); code != 200 { // legacy: no claim param, no check
		t.Errorf("heartbeat without claim: %d", code)
	}
	if code := ag("POST", C+"/complete?claim="+cur, `{"summary":"done","branch":"b"}`); code >= 300 {
		t.Errorf("complete with the current claim: %d", code)
	}
}
