package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/events"
	"github.com/Djancyp/Oido-Software-Factory/auth-gateway/internal/store"
)

// Internal token endpoint against a fake GitHub and the dev Postgres:
// DATABASE_URL=... go test ./internal/api -run TestInternalToken
func TestInternalToken(t *testing.T) {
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
	key, _ := rsa.GenerateKey(rand.Reader, 2048)

	n := time.Now().UnixNano()
	active, suspended := n, n+1
	defer pool.Exec(ctx, "DELETE FROM github_installations WHERE id IN ($1, $2)", active, suspended)
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (id, account_login, account_type, suspended_at)
		VALUES ($1, 'a', 'User', NULL), ($2, 'b', 'User', now())`, active, suspended); err != nil {
		t.Fatal(err)
	}

	var gotBody string
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		if r.Method == "POST" && r.URL.Path == fmt.Sprintf("/app/installations/%d/access_tokens", active) {
			if strings.Contains(gotBody, "999") {
				http.Error(w, "repo not in installation", http.StatusUnprocessableEntity)
				return
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"token":"ghs_x","expires_at":"2030-01-01T00:00:00Z","permissions":{"issues":"write"}}`)
			return
		}
		http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
	}))
	defer gh.Close()

	s := &Server{Q: store.New(pool), GitHubAPI: gh.URL, HTTP: gh.Client(),
		App: &GitHubApp{ID: "42", Slug: "oido", Key: key, WebhookSecret: []byte("whsec")}}
	secret := []byte(strings.Repeat("s", 32))
	h := s.InternalRoutes(secret)
	call := func(auth string, id int64, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", fmt.Sprintf("/internal/installations/%d/token", id), strings.NewReader(body))
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	for _, auth := range []string{"", "wrong", strings.Repeat("s", 31)} {
		if rec := call(auth, active, ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("auth %q: %d", auth, rec.Code)
		}
	}
	if rec := call(string(secret), suspended, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("suspended installation: %d", rec.Code)
	}
	if rec := call(string(secret), 1, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown installation: %d", rec.Code)
	}
	rec := call(string(secret), active, "")
	var tok struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	json.Unmarshal(rec.Body.Bytes(), &tok)
	if rec.Code != 200 || tok.Token != "ghs_x" || tok.ExpiresAt.Year() != 2030 || gotBody != "" {
		t.Fatalf("unscoped token: %d %s (github got body %q)", rec.Code, rec.Body, gotBody)
	}
	rec = call(string(secret), active, `{"repository_ids":[7],"permissions":{"issues":"write"}}`)
	if rec.Code != 200 || gotBody != `{"repository_ids":[7],"permissions":{"issues":"write"}}` {
		t.Fatalf("scoped token: %d, github got %q", rec.Code, gotBody)
	}
	if rec := call(string(secret), active, `{"repos":[7]}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", rec.Code)
	}
	if rec := call(string(secret), active, `{"repository_ids":[999]}`); rec.Code != http.StatusBadGateway {
		t.Fatalf("github refusal: %d", rec.Code)
	}
}

// Webhook → RabbitMQ against the dev broker:
// AMQP_URL=amqp://user:pass@localhost:5672/ go test ./internal/api -run TestWebhookPublishes
func TestWebhookPublishes(t *testing.T) {
	url := os.Getenv("AMQP_URL")
	if url == "" {
		t.Skip("AMQP_URL not set")
	}
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	pub := &events.Publisher{URL: url}
	defer pub.Close()
	s := &Server{Events: pub, App: &GitHubApp{ID: "42", Slug: "oido", Key: key, WebhookSecret: []byte("whsec")}}
	h := s.Routes()

	installation := time.Now().UnixNano()
	hook := func(event, delivery, body string) int {
		mac := hmac.New(sha256.New, []byte("whsec"))
		mac.Write([]byte(body))
		req := httptest.NewRequest("POST", "/github/webhook", strings.NewReader(body))
		req.Header.Set("X-GitHub-Event", event)
		req.Header.Set("X-GitHub-Delivery", delivery)
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	body := fmt.Sprintf(`{"action":"opened","installation":{"id":%d},"issue":{"number":1}}`, installation)
	routing := "issues.opened" // test queue binds to this key only

	conn, err := amqp.Dial(url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ch, _ := conn.Channel()
	if err := ch.ExchangeDeclare(events.Exchange, "topic", true, false, false, false, nil); err != nil {
		t.Fatal(err)
	}

	// No queue bound yet: must not be acked to GitHub (lost otherwise).
	// The factory binds "issues.*" in dev, and * matches any one word, so an
	// unknown action alone still routes. A dotted action gives the key
	// "issues.zz.<n>", which no binding matches.
	lonely := fmt.Sprintf(`{"action":"zz.%d","installation":{"id":%d}}`, installation, installation)
	if code := hook("issues", "d-0", lonely); code != http.StatusServiceUnavailable {
		t.Fatalf("unroutable event: %d, want 503", code)
	}

	q, err := ch.QueueDeclare("", false, true, true, false, nil) // exclusive, auto-delete
	if err != nil {
		t.Fatal(err)
	}
	if err := ch.QueueBind(q.Name, routing, events.Exchange, false, nil); err != nil {
		t.Fatal(err)
	}
	if code := hook("issues", "d-1", body); code != http.StatusNoContent {
		t.Fatalf("issues webhook: %d", code)
	}
	if code := hook("issues", "", body); code != http.StatusServiceUnavailable {
		t.Fatalf("missing delivery id: %d", code)
	}
	if code := hook("pull_request", "d-2", body); code != http.StatusNoContent {
		t.Fatalf("ignored event: %d", code)
	}
	// deploy signals (OSF-128) take the same path
	if err := ch.QueueBind(q.Name, "deployment_status.created", events.Exchange, false, nil); err != nil {
		t.Fatal(err)
	}
	deployBody := fmt.Sprintf(`{"action":"created","installation":{"id":%d},"deployment":{"id":1,"sha":"abc","environment":"production"},"deployment_status":{"state":"success"}}`, installation)
	if code := hook("deployment_status", "d-4", deployBody); code != http.StatusNoContent {
		t.Fatalf("deployment_status webhook: %d", code)
	}

	// exclusive queue: only this test reads it
	msgs, _ := ch.Consume(q.Name, "", true, true, false, false, nil)
	select {
	case m := <-msgs:
		if m.MessageId != "d-1" || m.RoutingKey != routing || string(m.Body) != body ||
			m.DeliveryMode != amqp.Persistent || m.Headers["installation_id"] != installation {
			t.Fatalf("message: id=%q key=%q mode=%d headers=%v body=%s", m.MessageId, m.RoutingKey, m.DeliveryMode, m.Headers, m.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no message published")
	}
	select {
	case m := <-msgs:
		if m.MessageId != "d-4" || m.RoutingKey != "deployment_status.created" || string(m.Body) != deployBody {
			t.Fatalf("deployment message: id=%q key=%q body=%s", m.MessageId, m.RoutingKey, m.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("deployment_status not published")
	}
	select {
	case m := <-msgs:
		t.Fatalf("unexpected extra message %s", m.MessageId)
	case <-time.After(200 * time.Millisecond):
	}

	// Broker connection dropped → next publish redials.
	pub.Close()
	if code := hook("issues", "d-3", body); code != http.StatusNoContent {
		t.Fatalf("publish after reconnect: %d", code)
	}
}
