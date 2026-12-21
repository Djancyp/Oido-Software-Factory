package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// osf run end to end against a fake factory: a code ticket gets a worktree,
// the (fake) agent commits, the runner pushes, opens the PR and completes;
// a refine ticket hands back the agent's spec; a ticket the agent gives up
// on is released and its worktree kept.
func TestRunDaemon(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	os.Mkdir(bin, 0o755)
	// fake claude: refine → a spec; OSF-3 → gives up; else commit a file
	os.WriteFile(filepath.Join(bin, "claude"), []byte(`#!/bin/sh
p=$(cat)
say() { printf '{"type":"result","is_error":false,"result":%s}\n' "$1"; }
case "$p" in
*"You are REFINING"*) say '"Here: {\"summary\":\"spec\",\"blast_radius\":\"low\"}"' ;;
*OSF-3*) say '"{\"release\":\"needs_info\",\"note\":\"which page?\"}"' ;;
*) echo x > work.txt && git add work.txt && git commit -qm "OSF-1 work" && echo y > left.txt && say '"{\"summary\":\"did it\",\"checks\":[\"go test: pass\"]}"' ;;
esac
`), 0o755)
	os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/sh
[ "$2" = create ] && echo https://github.com/a/b/pull/9 && exit 0
exit 1
`), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx := context.Background()
	origin, repo := filepath.Join(tmp, "origin.git"), filepath.Join(tmp, "repo")
	for _, args := range [][]string{
		{"init", "-q", "--bare", "-b", "main", origin},
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "config", "user.email", "t@t"}, {"-C", repo, "config", "user.name", "t"},
		{"-C", repo, "commit", "-q", "--allow-empty", "-m", "base"},
		{"-C", repo, "remote", "add", "origin", origin},
		{"-C", repo, "push", "-q", "origin", "main"},
	} {
		if _, err := git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(repo)

	var mu sync.Mutex
	queue := []string{"code:OSF-1", "refine:OSF-2", "code:OSF-3"}
	done := map[string]map[string]any{}
	released := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		parts := strings.Split(r.URL.Path, "/") // /agent/claims/{id}/{op}
		switch {
		case r.URL.Path == "/agent/claim":
			if r.URL.Query().Get("role") != "any" {
				t.Errorf("role %q", r.URL.Query().Get("role"))
			}
			if len(queue) == 0 {
				w.WriteHeader(204)
				return
			}
			role, key, _ := strings.Cut(queue[0], ":")
			queue = queue[1:]
			json.NewEncoder(w).Encode(map[string]any{"role": role, "heartbeat_secs": 30,
				"branch": strings.ToLower(key) + "-x", "task": map[string]string{"id": key, "key": key, "title": "t " + key}})
		case len(parts) == 5 && parts[4] == "heartbeat":
			w.Write([]byte("{}"))
		case len(parts) == 5 && parts[4] == "complete":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			done[parts[3]] = b
			w.WriteHeader(204)
		case len(parts) == 5 && parts[4] == "release":
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			released[parts[3]] = b["reason"] + ": " + b["note"]
			w.WriteHeader(204)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newClient(config{URL: srv.URL, Token: "osf_x"})
	o := runOpts{slots: 2, poll: time.Second, timeout: time.Minute, max: 3, model: map[string]string{}}
	if err := runDaemon(ctx, c, o); err != nil {
		t.Fatal(err)
	}

	code := done["OSF-1"]
	if code["pr_url"] != "https://github.com/a/b/pull/9" || code["summary"] != "did it" || code["branch"] != "osf-1-x" ||
		fmt.Sprint(code["touched"]) != "[left.txt work.txt]" || fmt.Sprint(code["checks"]) != "[go test: pass]" || len(code["commits"].([]any)) != 2 {
		t.Fatalf("code hand-back: %+v", code)
	}
	if _, err := git(ctx, "-C", origin, "rev-parse", "--verify", "refs/heads/osf-1-x"); err != nil {
		t.Fatal("branch not pushed")
	}
	if _, err := os.Stat(".osf/wt/OSF-1"); !os.IsNotExist(err) {
		t.Fatal("done worktree not removed")
	}
	if r := done["OSF-2"]; r["summary"] != "spec" || r["blast_radius"] != "low" {
		t.Fatalf("refine hand-back: %+v", r)
	}
	if released["OSF-3"] != "needs_info: which page?" {
		t.Fatalf("released: %v", released)
	}
	if _, err := os.Stat(".osf/wt/OSF-3"); err != nil {
		t.Fatal("given-up worktree not kept")
	}
	if b, _ := os.ReadFile(".osf/logs/OSF-1.log"); !strings.Contains(string(b), `"type":"result"`) {
		t.Fatalf("log: %s", b)
	}
}

func TestResultJSON(t *testing.T) {
	if r, err := resultJSON("Done.\n```json\n{\"summary\": \"x {y}\"}\n```"); err != nil || r["summary"] != "x {y}" {
		t.Fatal(r, err)
	}
	if _, err := resultJSON("no json here"); err == nil {
		t.Fatal("want error")
	}
}
