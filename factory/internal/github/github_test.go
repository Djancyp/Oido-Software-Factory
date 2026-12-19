package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fake gateway + GitHub in one server
type fake struct {
	mints   atomic.Int32
	expires time.Time
	revoke  atomic.Bool // next GitHub call answers 401 once
	lastTok atomic.Value
	patched atomic.Value
}

func (f *fake) server(t *testing.T) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if strings.HasPrefix(path, "/internal/") {
			if r.Header.Get("Authorization") != "Bearer sekret" {
				http.Error(w, "unauthorized", 401)
				return
			}
			if path == "/internal/installations/9/token" {
				http.NotFound(w, r)
				return
			}
			var scope struct {
				RepositoryIDs []int64           `json:"repository_ids"`
				Permissions   map[string]string `json:"permissions"`
			}
			json.NewDecoder(r.Body).Decode(&scope)
			if len(scope.RepositoryIDs) != 1 || scope.Permissions["issues"] != "write" {
				t.Errorf("token scope: %+v", scope)
			}
			n := f.mints.Add(1)
			fmt.Fprintf(w, `{"token":"tok-%d","expires_at":%q}`, n, f.expires.Format(time.RFC3339))
			return
		}
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		f.lastTok.Store(tok)
		if f.revoke.CompareAndSwap(true, false) {
			http.Error(w, `{"message":"Bad credentials"}`, 401)
			return
		}
		switch {
		case r.Method == "GET" && path == "/repositories/7/issues":
			page := r.URL.Query().Get("page")
			if page == "" {
				if r.URL.Query().Get("since") != "2026-01-02T03:04:05Z" || r.URL.Query().Get("state") != "all" {
					t.Errorf("list query: %s", r.URL.RawQuery)
				}
				w.Header().Set("Link", fmt.Sprintf(`<%s/repositories/7/issues?page=2>; rel="next", <%s/x>; rel="last"`, srv.URL, srv.URL))
				fmt.Fprint(w, `[{"number":1,"title":"a","state":"open","labels":[{"name":"bug","color":"d73a4a"}]},{"number":2,"title":"pr","pull_request":{}}]`)
				return
			}
			fmt.Fprint(w, `[{"number":3,"title":"c","state":"closed","body":null}]`)
		case r.Method == "PATCH" && path == "/repositories/7/issues/1":
			b, _ := io.ReadAll(r.Body)
			f.patched.Store(string(b))
			fmt.Fprint(w, `{"number":1,"title":"new","state":"closed","updated_at":"2026-01-02T00:00:00Z"}`)
		case r.Method == "POST" && path == "/repositories/7/labels":
			http.Error(w, `{"message":"Validation Failed"}`, 422) // already exists
		case path == "/repositories/7/issues/404":
			http.Error(w, `{"message":"Not Found"}`, 404)
		case path == "/repositories/7/issues/429":
			w.Header().Set("Retry-After", "30")
			http.Error(w, `{"message":"secondary rate limit"}`, 403)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.String(), 500)
		}
	}))
	return srv
}

func TestClient(t *testing.T) {
	f := &fake{expires: time.Now().Add(time.Hour)}
	srv := f.server(t)
	defer srv.Close()
	now := time.Now()
	tokens := &Tokens{GatewayURL: srv.URL, Secret: "sekret", HTTP: srv.Client(), Now: func() time.Time { return now }}
	c := &Client{API: srv.URL, HTTP: srv.Client(), Tokens: tokens}
	ctx := context.Background()
	repo := Repo{InstallationID: 5, ID: 7}

	// list: paginates, drops PRs, passes since
	issues, err := c.ListIssues(ctx, repo, "all", time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600*2)).Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) != 2 || issues[0].Number != 1 || issues[1].Number != 3 || issues[0].Labels[0].Name != "bug" || issues[1].Body != nil {
		t.Fatalf("issues: %+v", issues)
	}
	if f.mints.Load() != 1 {
		t.Fatalf("token minted %d times for 2 pages, want 1 (cached)", f.mints.Load())
	}

	// patch sends only set fields; empty label set is sent as []
	title, state, none := "new", "closed", []string{}
	is, err := c.UpdateIssue(ctx, repo, 1, IssuePatch{Title: &title, State: &state, Labels: &none})
	if err != nil || is.State != "closed" {
		t.Fatalf("update: %+v %v", is, err)
	}
	if got := f.patched.Load(); got != `{"title":"new","state":"closed","labels":[]}` {
		t.Fatalf("patch body: %s", got)
	}

	if err := c.EnsureLabel(ctx, repo, Label{Name: "bug", Color: "d73a4a"}); err != nil {
		t.Fatalf("existing label should be fine: %v", err)
	}
	if _, err := c.GetIssue(ctx, repo, 404); Status(err) != 404 || !strings.Contains(err.Error(), "Not Found") {
		t.Fatalf("404: %v", err)
	}
	var apiErr *APIError
	if _, err := c.GetIssue(ctx, repo, 429); err == nil || !asAPI(err, &apiErr) || apiErr.RetryAfter != 30*time.Second {
		t.Fatalf("rate limit: %v", err)
	}

	// 401 from GitHub → token dropped, re-minted, request retried once
	f.revoke.Store(true)
	if _, err := c.UpdateIssue(ctx, repo, 1, IssuePatch{Title: &title}); err != nil {
		t.Fatalf("retry after 401: %v", err)
	}
	if f.mints.Load() != 2 || f.lastTok.Load() != "tok-2" {
		t.Fatalf("after 401: mints=%d tok=%v", f.mints.Load(), f.lastTok.Load())
	}

	// token near expiry → re-minted
	now = f.expires.Add(-4 * time.Minute)
	if _, err := c.GetIssue(ctx, repo, 404); Status(err) != 404 {
		t.Fatal(err)
	}
	if f.mints.Load() != 3 {
		t.Fatalf("expiring token not refreshed: mints=%d", f.mints.Load())
	}

	// suspended installation / bad secret
	if _, err := c.GetIssue(ctx, Repo{InstallationID: 9, ID: 7}, 1); err != ErrNoInstallation {
		t.Fatalf("suspended: %v", err)
	}
	bad := &Client{API: srv.URL, HTTP: srv.Client(), Tokens: &Tokens{GatewayURL: srv.URL, Secret: "nope", HTTP: srv.Client()}}
	if _, err := bad.GetIssue(ctx, repo, 1); Status(err) != 401 {
		t.Fatalf("bad secret: %v", err)
	}
}

func asAPI(err error, target **APIError) bool {
	e, ok := err.(*APIError)
	*target = e
	return ok
}
