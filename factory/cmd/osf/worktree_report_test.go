package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readWorktree on a temp repo: clean, dirty, ahead (and behind) of the PR
// base, detached; and the heartbeat carries it.
func TestReadWorktree(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	ctx := context.Background()
	tmp := t.TempDir()
	run := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin, repo := filepath.Join(tmp, "origin.git"), filepath.Join(tmp, "repo")
	run(tmp, "init", "-q", "--bare", "-b", "main", origin)
	run(tmp, "clone", "-q", origin, repo)
	run(repo, "checkout", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a"), 0o644)
	run(repo, "add", ".")
	run(repo, "commit", "-qm", "init")
	run(repo, "push", "-q", "-u", "origin", "main")
	wt := filepath.Join(repo, ".osf/wt/OSF-1")
	run(repo, "worktree", "add", "-q", "-b", "osf-1-x", wt, "origin/main")

	get := func(base string) worktreeReport {
		t.Helper()
		r, err := readWorktree(ctx, wt, base)
		if err != nil {
			t.Fatal(err)
		}
		return *r
	}

	// clean
	r := get("origin/main")
	if r.Path != wt || r.Branch != "osf-1-x" || r.Dirty || r.Ahead != 0 || r.Behind != 0 || r.HeadSHA != run(wt, "rev-parse", "HEAD") {
		t.Fatalf("clean: %+v", r)
	}
	if _, err := time.Parse(time.RFC3339, r.UpdatedAt); err != nil {
		t.Fatalf("updated_at %q: %v", r.UpdatedAt, err)
	}

	// dirty: an edit, then only an untracked file
	os.WriteFile(filepath.Join(wt, "a.txt"), []byte("edited"), 0o644)
	if r = get("origin/main"); !r.Dirty {
		t.Fatalf("edited file not dirty: %+v", r)
	}
	run(wt, "checkout", "--", "a.txt")
	os.WriteFile(filepath.Join(wt, "new.txt"), []byte("n"), 0o644)
	if r = get("origin/main"); !r.Dirty {
		t.Fatalf("untracked file not dirty: %+v", r)
	}

	// ahead: two local commits; behind: one on origin/main meanwhile
	run(wt, "add", ".")
	run(wt, "commit", "-qm", "one")
	run(wt, "commit", "-q", "--allow-empty", "-m", "two")
	run(repo, "commit", "-q", "--allow-empty", "-m", "upstream")
	run(repo, "push", "-q", "origin", "main")
	run(repo, "fetch", "-q", "origin")
	if r = get("origin/main"); r.Dirty || r.Ahead != 2 || r.Behind != 1 {
		t.Fatalf("ahead 2 behind 1: %+v", r)
	}
	// no base: ahead of every remote branch
	if r = get(""); r.Ahead != 2 || r.Behind != 0 {
		t.Fatalf("no base: %+v", r)
	}

	// detached: no branch
	run(wt, "checkout", "-q", "--detach")
	if r = get("origin/main"); r.Branch != "" || r.Ahead != 2 {
		t.Fatalf("detached: %+v", r)
	}

	// not a worktree: an error, not a report
	if _, err := readWorktree(ctx, filepath.Join(tmp, "nope"), ""); err == nil {
		t.Fatal("missing worktree reported")
	}

	// the heartbeat sends it as worktree, the plain one sends no body
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		s, _ := json.Marshal(b)
		bodies = append(bodies, string(s))
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	c := newClient(config{URL: srv.URL, Token: "osf_x"})
	var cl claim
	cl.Task.ID, cl.ClaimID = "t1", 1
	rep := get("origin/main")
	if err := c.heartbeat(ctx, cl, "", &rep); err != nil {
		t.Fatal(err)
	}
	if err := c.heartbeat(ctx, cl, "", nil); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || !strings.Contains(bodies[0], `"worktree":{"ahead":2,"behind":1,"branch":"","dirty":false,`) || bodies[1] != "null" {
		t.Fatalf("heartbeat bodies: %q", bodies)
	}
}

func TestClipPath(t *testing.T) {
	if p := "/home/x/.osf/wt/OSF-1"; clipPath(p) != p {
		t.Fatal("short path changed")
	}
	long := "/" + strings.Repeat("d", 600) + "/.osf/wt/OSF-1"
	got := []rune(clipPath(long))
	if len(got) != maxReportPath || got[0] != '…' || !strings.HasSuffix(string(got), "/.osf/wt/OSF-1") {
		t.Fatalf("clipped to %d runes: %q…", len(got), string(got[:20]))
	}
}
