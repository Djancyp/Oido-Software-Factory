package api

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func TestBoardEvents(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	var alice, bob, pid string
	for _, u := range []*string{&alice, &bob} {
		if err := pool.QueryRow(ctx, "INSERT INTO users (name) VALUES ('t') RETURNING id::text").Scan(u); err != nil {
			t.Fatal(err)
		}
		defer pool.Exec(context.Background(), "DELETE FROM users WHERE id = $1", *u)
	}
	if err := pool.QueryRow(ctx, "INSERT INTO projects (owner_id, name, key) VALUES ($1, 'live', 'LIV') RETURNING id::text", alice).Scan(&pid); err != nil {
		t.Fatal(err)
	}

	defer func(d time.Duration) { streamPing = d }(streamPing)
	streamPing = 50 * time.Millisecond // pings also re-check membership
	s := &Server{Q: store.New(pool), DB: pool}
	go s.Listen(ctx, pool)
	srv := httptest.NewServer(s.Routes())
	defer srv.Close()
	open := func(user string) *http.Response {
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/projects/"+pid+"/events", nil)
		req.Header.Set("X-User-Id", user)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}

	if res := open(bob); res.StatusCode != http.StatusNotFound {
		t.Fatalf("other user's board stream: %d", res.StatusCode)
	}
	res := open(alice)
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", res.StatusCode, res.Header.Get("Content-Type"))
	}
	events := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(res.Body)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "event: ") {
				events <- sc.Text()
			}
		}
	}()
	// a write after subscribing → a change event (retry: the LISTEN may still be starting)
	deadline := time.After(5 * time.Second)
	for i, got := 0, false; !got; i++ {
		if _, err := pool.Exec(ctx, "INSERT INTO tags (project_id, name, color) VALUES ($1, $2, '#808080')", pid, fmt.Sprintf("t%d", i)); err != nil {
			t.Fatal(err)
		}
		select {
		case e := <-events:
			if e != "event: change" {
				t.Fatalf("event %q", e)
			}
			got = true
		case <-time.After(300 * time.Millisecond):
		case <-deadline:
			t.Fatal("no change event after a board write")
		}
	}
	// an audit row → an activity event (board writes may still send change events)
	if _, err := pool.Exec(ctx, `INSERT INTO audit_events (project_id, actor_kind, actor_name, action) VALUES ($1, 'system', 'Factory', 'test.ping')`, pid); err != nil {
		t.Fatal(err)
	}
	for got := false; !got; {
		select {
		case e := <-events:
			got = e == "event: activity"
		case <-time.After(5 * time.Second):
			t.Fatal("no activity event after an audit write")
		}
	}

	// a member's stream ends at the next ping once they are removed
	if _, err := pool.Exec(ctx, "INSERT INTO project_members (project_id, user_id) VALUES ($1, $2)", pid, bob); err != nil {
		t.Fatal(err)
	}
	bobRes := open(bob)
	defer bobRes.Body.Close()
	if bobRes.StatusCode != 200 {
		t.Fatalf("member stream: %d", bobRes.StatusCode)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM project_members WHERE project_id = $1 AND user_id = $2", pid, bob); err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.Discard, bobRes.Body)
		closed <- err
	}()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("stream ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("removed member's stream still open")
	}
}
