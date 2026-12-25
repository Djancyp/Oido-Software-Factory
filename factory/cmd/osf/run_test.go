package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	// fake claude: refine → a spec; OSF-3 → gives up; OSF-4 → always fails;
	// OSF-1 fails its first run then commits a file and succeeds
	os.WriteFile(filepath.Join(bin, "claude"), []byte(`#!/bin/sh
p=$(cat)
env > "$FAKE_CLAUDE_STATE.env"
say() { printf '{"type":"result","is_error":false,"result":%s,"total_cost_usd":0.42,"duration_ms":360000,"num_turns":14,"usage":{"input_tokens":120000,"output_tokens":8000,"cache_read_input_tokens":95000}}\n' "$1"; }
case "$p" in
*"You are REFINING"*) say '"Here: {\"summary\":\"spec\",\"blast_radius\":\"low\"}"' ;;
*OSF-3*) say '"{\"release\":\"needs_info\",\"note\":\"which page?\"}"' ;;
*OSF-4*) echo "agent failed" >&2; exit 1 ;;
*) if [ ! -e "$FAKE_CLAUDE_STATE" ]; then : > "$FAKE_CLAUDE_STATE"; echo "first attempt failed" >&2; exit 1; fi
   echo '{"type":"system","subtype":"init","model":"claude-sonnet-5-5","apiKeySource":"ANTHROPIC_API_KEY"}'
   echo x > work.txt && git add work.txt && git commit -qm "OSF-1 work" && echo y > left.txt && say '"{\"summary\":\"did it\",\"checks\":[\"go test: pass\"]}"' ;;
esac
`), 0o755)
	os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/sh
[ "$2" = create ] && echo https://github.com/a/b/pull/9 && exit 0
exit 1
`), 0o755)
	notified := fakeNotifySend(t, bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_CLAUDE_STATE", filepath.Join(tmp, "state"))
	for _, k := range []string{"OSF_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY"} {
		t.Setenv(k, "secret")
	}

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
	queue := []string{"code:OSF-1", "refine:OSF-2", "code:OSF-3", "code:OSF-4"}
	done := map[string]map[string]any{}
	released := map[string]string{}
	releasedUsage := map[string][]any{}
	releasedRun := map[string]map[string]any{}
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
			json.NewEncoder(w).Encode(map[string]any{"role": role, "heartbeat_secs": 30, "claim_id": 77,
				"branch": strings.ToLower(key) + "-x", "task": map[string]string{"id": key, "key": key, "title": "t " + key}})
		case len(parts) == 5 && parts[4] == "heartbeat":
			if r.URL.Query().Get("claim") != "77" {
				t.Errorf("heartbeat without the claim id: %s", r.URL)
			}
			w.Write([]byte("{}"))
		case len(parts) == 5 && parts[4] == "complete":
			if r.URL.Query().Get("claim") != "77" {
				t.Errorf("complete without the claim id: %s", r.URL)
			}
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			done[parts[3]] = b
			w.WriteHeader(204)
		case len(parts) == 5 && parts[4] == "release":
			if r.URL.Query().Get("claim") != "77" {
				t.Errorf("release without the claim id: %s", r.URL)
			}
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			released[parts[3]] = fmt.Sprint(b["reason"], ": ", b["note"])
			releasedUsage[parts[3]], _ = b["usage"].([]any)
			releasedRun[parts[3]], _ = b["run"].(map[string]any)
			w.WriteHeader(204)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newClient(config{URL: srv.URL, Token: "osf_x"})
	o := runOpts{slots: 2, poll: time.Second, timeout: time.Minute, retries: 1, max: 4, model: map[string]string{}, env: []string{"FAKE_CLAUDE_STATE", "FAKE_DIR"}}
	if err := runDaemon(ctx, c, o); err != nil {
		t.Fatal(err)
	}

	if env, _ := os.ReadFile(filepath.Join(tmp, "state.env")); !strings.Contains(string(env), "PATH=") ||
		strings.Contains(string(env), "secret") {
		t.Fatalf("agent env leaks the daemon's secrets: %s", env)
	}
	code := done["OSF-1"]
	if code["pr_url"] != "https://github.com/a/b/pull/9" || code["summary"] != "did it" || code["branch"] != "osf-1-x" ||
		fmt.Sprint(code["touched"]) != "[left.txt work.txt]" || fmt.Sprint(code["checks"]) != "[go test: pass]" || len(code["commits"].([]any)) != 2 {
		t.Fatalf("code hand-back: %+v", code)
	}
	// usage per attempt: the crash is not metered, the API-key run costs $
	if u, _ := json.Marshal(code["usage"]); !strings.Contains(string(u), `{"agent":"claude","attempt":1,"cache_read_tokens":0,"cache_write_tokens":0,"duration_ms":`) ||
		!strings.Contains(string(u), `"kind":"not_metered"`) ||
		!strings.Contains(string(u), `{"agent":"claude","attempt":2,"cache_read_tokens":95000,"cache_write_tokens":0,"cost_usd":0.42,"duration_ms":360000,"input_tokens":120000,"kind":"cost","model":"claude-sonnet-5-5","num_turns":14,"output_tokens":8000}`) {
		t.Fatalf("code usage: %s", u)
	}
	if u, _ := json.Marshal(done["OSF-2"]["usage"]); !strings.Contains(string(u), `"kind":"tokens"`) || strings.Contains(string(u), "cost_usd") {
		t.Fatalf("subscription usage must have no $: %s", u)
	}
	if u := releasedUsage["OSF-4"]; len(u) != 2 || u[1].(map[string]any)["kind"] != "not_metered" {
		t.Fatalf("release usage: %v", u)
	}
	// the whole run: attempts, outcome, and $ only when a price is known
	if r, _ := code["run"].(map[string]any); r["attempts"] != 2.0 || r["outcome"] != "done" || r["cost_usd"] != 0.42 ||
		r["model"] != "claude-sonnet-5-5" || r["started_at"] == nil || r["duration_ms"] == nil {
		t.Fatalf("code run report: %v", r)
	}
	if r, _ := done["OSF-2"]["run"].(map[string]any); r["attempts"] != 1.0 || r["cost_usd"] != nil {
		t.Fatalf("refine run report: %v", r)
	}
	if releasedRun["OSF-3"]["outcome"] != "needs_info" || releasedRun["OSF-4"]["outcome"] != "failed" || releasedRun["OSF-4"]["attempts"] != 2.0 {
		t.Fatalf("release run reports: %v", releasedRun)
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
	if _, ok := released["OSF-1"]; ok {
		t.Fatalf("retried ticket was released: %v", released)
	}
	if _, err := os.Stat(".osf/wt/OSF-3"); err != nil {
		t.Fatal("given-up worktree not kept")
	}
	if r := released["OSF-4"]; r != "failed: agent: claude: exit status 1" {
		t.Fatalf("bounded retry release: %q", r)
	}
	if _, err := os.Stat(".osf/wt/OSF-4"); err != nil {
		t.Fatal("failed worktree not kept")
	}
	b, _ := os.ReadFile(".osf/logs/OSF-1.log")
	if !strings.Contains(string(b), `"type":"result"`) ||
		!strings.Contains(string(b), "retrying, attempt 2 of 2; previous error: agent: claude: exit status 1") ||
		!strings.Contains(string(b), "usage: $0.42, 120k in / 8k out (95k cached), 14 turns, 6m0s") {
		t.Fatalf("retry log: %s", b)
	}
	if b, _ := os.ReadFile(".osf/logs/OSF-3.log"); strings.Contains(string(b), "retrying") {
		t.Fatalf("explicit release retried: %s", b)
	}
	if b, _ := os.ReadFile(".osf/logs/OSF-4.log"); strings.Count(string(b), "retrying") != 1 {
		t.Fatalf("bounded retries: %s", b)
	}
	got := notified()
	slices.Sort(got)
	if want := []string{
		"--app-name=osf -- OSF-1 done https://github.com/a/b/pull/9",
		"--app-name=osf -- OSF-2 done spec",
		"--app-name=osf -- OSF-3 needs_info which page?",
		"--app-name=osf -- OSF-4 failed agent: claude: exit status 1",
	}; !slices.Equal(got, want) {
		t.Fatalf("notifications: %q", got)
	}
}

// A daemon whose claim is gone (the factory answers 410 to the heartbeat sent
// just before the push) pushes nothing, opens no PR, releases nothing and
// keeps its worktree.
func TestRunDaemonFence(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	os.Mkdir(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "claude"), []byte(`#!/bin/sh
cat >/dev/null
echo x > work.txt && git add work.txt && git commit -qm "OSF-1 work"
printf '{"type":"result","is_error":false,"result":"{\\"summary\\":\\"did it\\"}"}\n'
`), 0o755)
	os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\ntouch \"$FAKE_GH_CALLED\"\necho https://github.com/a/b/pull/9\n"), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_GH_CALLED", filepath.Join(tmp, "gh-called"))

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
	var calls []string
	queue := []string{"OSF-1"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.URL.Path == "/agent/claim":
			if len(queue) == 0 {
				w.WriteHeader(204)
				return
			}
			key := queue[0]
			queue = queue[1:]
			json.NewEncoder(w).Encode(map[string]any{"role": "code", "heartbeat_secs": 30, "claim_id": 5,
				"branch": "osf-1-x", "task": map[string]string{"id": key, "key": key, "title": "t"}})
		case strings.HasSuffix(r.URL.Path, "/heartbeat"):
			if r.URL.Query().Get("claim") != "5" {
				t.Errorf("heartbeat without the claim id: %s", r.URL)
			}
			http.Error(w, "you no longer hold this task", http.StatusGone)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	o := runOpts{slots: 1, poll: time.Second, timeout: time.Minute, max: 1, noNotify: true, model: map[string]string{}}
	if err := runDaemon(ctx, newClient(config{URL: srv.URL, Token: "osf_x"}), o); err != nil {
		t.Fatal(err)
	}
	if _, err := git(ctx, "-C", origin, "rev-parse", "--verify", "refs/heads/osf-1-x"); err == nil {
		t.Fatal("a stale claim pushed its branch")
	}
	if _, err := os.Stat(filepath.Join(tmp, "gh-called")); err == nil {
		t.Fatal("a stale claim opened a PR")
	}
	for _, c := range calls {
		if strings.HasSuffix(c, "/complete") || strings.HasSuffix(c, "/release") {
			t.Fatalf("a stale claim handed back: %v", calls)
		}
	}
	if _, err := os.Stat(".osf/wt/OSF-1"); err != nil {
		t.Fatal("worktree not kept")
	}
}

// fakeNotifySend puts a notify-send in bin that records its arguments; the
// returned func lists the calls so far.
func fakeNotifySend(t *testing.T, bin string) func() []string {
	t.Helper()
	calls := filepath.Join(t.TempDir(), "notify.log")
	t.Setenv("NOTIFY_LOG", calls)
	os.WriteFile(filepath.Join(bin, "notify-send"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$NOTIFY_LOG\"\n"), 0o755)
	return func() []string {
		b, _ := os.ReadFile(calls)
		if len(b) == 0 {
			return nil
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n")
	}
}

// While .osf/paused exists the daemon neither fetches nor claims, but a held
// ticket still hands back; removing it resumes well before --poll; Ctrl-C
// while paused stops the daemon and releases what it holds.
func TestRunDaemonPause(t *testing.T) {
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	defer func(d time.Duration) { pausePoll = d }(pausePoll)
	pausePoll = 20 * time.Millisecond

	tmp := t.TempDir()
	bin, repo := filepath.Join(tmp, "bin"), filepath.Join(tmp, "repo")
	os.Mkdir(bin, 0o755)
	t.Setenv("FAKE_DIR", tmp)
	// OSF-1's agent finishes once the test says so, any other never does
	os.WriteFile(filepath.Join(bin, "claude"), []byte(`#!/bin/sh
case "$(cat)" in
*OSF-1*) while [ ! -e "$FAKE_DIR/finish" ]; do sleep 0.02; done
	echo '{"type":"result","is_error":false,"result":"{\"summary\":\"spec\"}"}' ;;
*) exec sleep 60 ;;
esac
`), 0o755)
	os.WriteFile(filepath.Join(bin, "git"), []byte(`#!/bin/sh
[ "$1" = fetch ] && echo fetch >> "$FAKE_DIR/fetches" && exit 0
exec "`+realGit+`" "$@"
`), 0o755)
	notified := fakeNotifySend(t, bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "base"},
	} {
		if _, err := git(ctx, args...); err != nil {
			t.Fatal(err)
		}
	}
	os.Mkdir(filepath.Join(repo, "sub"), 0o755)
	t.Chdir(filepath.Join(repo, "sub")) // the flag goes to the repo root all the same
	flag := filepath.Join(repo, ".osf", "paused")
	pause := func(cmd string, want bool) {
		t.Helper()
		for range 2 { // idempotent
			if err := run(ctx, cmd, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(flag); (err == nil) != want {
				t.Fatalf("after osf %s: %v", cmd, err)
			}
		}
	}

	var mu sync.Mutex
	claims := 0
	done, released := map[string]bool{}, map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		parts := strings.Split(r.URL.Path, "/")
		switch {
		case r.URL.Path == "/agent/claim":
			claims++
			key := fmt.Sprintf("OSF-%d", claims)
			json.NewEncoder(w).Encode(map[string]any{"role": "refine", "heartbeat_secs": 30,
				"task": map[string]string{"id": key, "key": key, "title": "t"}})
		case parts[len(parts)-1] == "complete":
			done[parts[3]] = true
			w.WriteHeader(204)
		case parts[len(parts)-1] == "release":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			u, _ := json.Marshal(b["usage"])
			released[parts[3]] = fmt.Sprint(b["reason"], ": ", b["note"], " ", string(u))
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			hit := ok()
			mu.Unlock()
			if hit {
				return
			}
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	quiet := func(wantClaims int) { // several pause ticks: no claim, no fetch
		t.Helper()
		time.Sleep(15 * pausePoll)
		mu.Lock()
		defer mu.Unlock()
		b, _ := os.ReadFile(filepath.Join(tmp, "fetches"))
		if n := strings.Count(string(b), "fetch"); claims != wantClaims || n != wantClaims {
			t.Fatalf("while paused: %d claims, %d fetches, want %d of each", claims, n, wantClaims)
		}
	}

	pause("pause", true)
	stopped := make(chan error, 1)
	go func() {
		stopped <- runDaemon(ctx, newClient(config{URL: srv.URL, Token: "osf_x"}),
			runOpts{slots: 1, poll: time.Hour, timeout: time.Minute, noNotify: true, model: map[string]string{}, env: []string{"FAKE_DIR"}})
	}()
	quiet(0)

	pause("resume", false)
	waitFor("the first claim", func() bool { return claims == 1 })

	pause("pause", true)
	os.WriteFile(filepath.Join(tmp, "finish"), nil, 0o644)
	waitFor("the held ticket's hand-back", func() bool { return done["OSF-1"] })
	quiet(1)

	pause("resume", false)
	waitFor("the second claim", func() bool { return claims == 2 })
	pause("pause", true)
	cancel() // Ctrl-C
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("daemon didn't stop while paused")
	}
	if r := released["OSF-2"]; !(strings.HasPrefix(r, "failed: osf run was stopped [{") && strings.Contains(r, `"attempt":1,`) && strings.Contains(r, `"kind":"not_metered"`)) &&
		!strings.HasPrefix(r, "failed: osf run couldn't make a worktree") {
		t.Fatalf("released: %v", released)
	}
	if _, err := os.Stat(flag); err != nil {
		t.Fatal("the flag must outlive the daemon")
	}
	if n := notified(); n != nil {
		t.Fatalf("--no-notify, but got %q", n)
	}
}

func TestNotify(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	notify(runOpts{}, "OSF-1", "done", "x") // no notify-send: nothing to do, no crash

	calls := fakeNotifySend(t, bin)
	for _, reason := range []string{"failed", "blocked"} {
		notify(runOpts{}, "OSF-1", reason, `a <b> & \n`)
	}
	notify(runOpts{}, "OSF-2", "failed", "")
	if want := []string{
		`--app-name=osf -- OSF-1 failed a &lt;b&gt; &amp; \\n`,
		`--app-name=osf -- OSF-1 blocked a &lt;b&gt; &amp; \\n`,
		`--app-name=osf -- OSF-2 failed`,
	}; !slices.Equal(calls(), want) {
		t.Fatalf("notifications: %q", calls())
	}
	os.WriteFile(filepath.Join(bin, "notify-send"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
	notify(runOpts{}, "OSF-1", "done", "x") // only logged
}

func TestResultJSON(t *testing.T) {
	if r, err := resultJSON("Done.\n```json\n{\"summary\": \"x {y}\"}\n```"); err != nil || r["summary"] != "x {y}" {
		t.Fatal(r, err)
	}
	if _, err := resultJSON("no json here"); err == nil {
		t.Fatal("want error")
	}
}

func TestOpencodeConfig(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, ".claude"), 0o755)
	os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(`{
		"permissions": {"allow": [
			"Bash(go -C factory test:*)",
			"Bash(npm --prefix storefront ci)",
			"Read(*)"
		]}
	}`), 0o644)
	type cfg struct {
		Policies    []ocRule `json:"policies"`
		Permissions []ocRule `json:"permissions"`
		Agents      map[string]struct {
			Mode string `json:"mode"`
		} `json:"agents"`
	}
	has := func(rs []ocRule, a, r, e string) bool {
		return slices.ContainsFunc(rs, func(x ocRule) bool { return x.Action == a && x.Resource == r && x.Effect == e })
	}
	codeBytes, err := opencodeConfig("code", dir)
	if err != nil {
		t.Fatal(err)
	}
	var code cfg
	if err := json.Unmarshal(codeBytes, &code); err != nil {
		t.Fatal(err)
	}
	if code.Permissions[0] != (ocRule{"*", "*", "deny"}) ||
		!has(code.Permissions, "edit", "*", "allow") ||
		!has(code.Permissions, "shell", "git add *", "allow") ||
		!has(code.Permissions, "shell", "go -C factory test *", "allow") ||
		!has(code.Permissions, "shell", "npm --prefix storefront ci", "allow") {
		t.Fatalf("code permissions: %+v", code.Permissions)
	}
	for _, r := range [][3]string{
		{"mcp.use", "*", "deny"}, {"plugin.use", "*", "deny"}, {"skill.use", "*", "deny"},
		{"tool.use", "*", "deny"}, {"tool.use", "shell:go -C factory test *", "allow"},
		{"tool.use", "edit:*", "allow"},
	} {
		if !has(code.Policies, r[0], r[1], r[2]) {
			t.Fatalf("policies missing %v: %+v", r, code.Policies)
		}
	}
	if code.Agents["osf-code"].Mode != "primary" {
		t.Fatalf("agents: %+v", code.Agents)
	}

	refineBytes, err := opencodeConfig("refine", dir)
	if err != nil {
		t.Fatal(err)
	}
	var refine cfg
	if err := json.Unmarshal(refineBytes, &refine); err != nil {
		t.Fatal(err)
	}
	if has(refine.Permissions, "edit", "*", "allow") || has(refine.Permissions, "shell", "git add *", "allow") {
		t.Fatalf("refine must be read-only: %+v", refine.Permissions)
	}
	if refine.Agents["osf-refine"].Mode != "primary" {
		t.Fatalf("agents: %+v", refine.Agents)
	}
}

func TestRunOpencode(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	os.Mkdir(bin, 0o755)
	work := filepath.Join(tmp, "work")
	os.MkdirAll(filepath.Join(work, ".claude"), 0o755)
	os.WriteFile(filepath.Join(work, ".claude", "settings.json"),
		[]byte(`{"permissions":{"allow":["Bash(go -C factory test:*)"]}}`), 0o644)
	t.Setenv("FAKE_DIR", tmp)
	os.WriteFile(filepath.Join(bin, "opencode"), []byte(`#!/bin/sh
printf '%s\n' "$@" > "$FAKE_DIR/args"
env | grep '^OPENCODE_' | sort > "$FAKE_DIR/env"
cp "$OPENCODE_CONFIG" "$FAKE_DIR/config.json"
cat > "$FAKE_DIR/prompt"
printf '%s\n' \
  '{"type":"step_start"}' \
  '{"type":"text","part":{"type":"text","text":"working {not json}"}}' \
  '{"type":"step_start"}' \
  '{"type":"text","part":{"type":"text","text":"Done: {\"summary\":\"did it\",\"checks\":[\"go test: pass\"]}"}}' \
  '{"type":"step_finish","part":{"reason":"tool-calls","tokens":{"input":100,"output":20,"cache":{"read":50,"write":5}}}}' \
  '{"type":"step_finish","part":{"reason":"stop","tokens":{"input":200,"output":30,"cache":{"read":60,"write":0}}}}'
`), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	var log strings.Builder
	res, u, err := runOpencode(context.Background(), work, "code", "bruna/oidostudio", "PROMPT", agentRun{env: []string{"FAKE_DIR"}}, &log)
	if err != nil {
		t.Fatal(err)
	}
	if res["summary"] != "did it" {
		t.Fatalf("result: %+v", res)
	}
	if u.Kind != "tokens" || u.CostUSD != nil || u.InputTokens != 300 || u.OutputTokens != 50 || u.CacheReadTokens != 110 || u.CacheWriteTokens != 5 || u.NumTurns != 2 {
		t.Fatalf("usage: %+v", u)
	}
	args, _ := os.ReadFile(filepath.Join(tmp, "args"))
	if got := strings.Fields(string(args)); !slices.Equal(got, []string{
		"--standalone", "run", "--format", "json", "--archived", "--agent", "osf-code", "--model", "bruna/oidostudio",
	}) {
		t.Fatalf("args: %q", got)
	}
	if p, _ := os.ReadFile(filepath.Join(tmp, "prompt")); string(p) != "PROMPT" {
		t.Fatalf("prompt: %q", p)
	}
	env, _ := os.ReadFile(filepath.Join(tmp, "env"))
	if !strings.Contains(string(env), "OPENCODE_CONFIG_PROJECT_DISABLE=1\n") ||
		!strings.Contains(string(env), "OPENCODE_CONFIG=/") {
		t.Fatalf("env: %s", env)
	}
	cfg, _ := os.ReadFile(filepath.Join(tmp, "config.json"))
	if !strings.Contains(string(cfg), `"resource":"go -C factory test *"`) {
		t.Fatalf("config: %s", cfg)
	}
	if !strings.Contains(log.String(), `"type":"step_start"`) {
		t.Fatalf("log: %s", log.String())
	}
}

func TestRunOpencodeError(t *testing.T) {
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "opencode"), []byte(`#!/bin/sh
cat >/dev/null
echo '{"type":"error","error":{"message":"Model unavailable: nope/nope"}}'
exit 1
`), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if _, _, err := runOpencode(context.Background(), t.TempDir(), "refine", "nope/nope", "PROMPT", agentRun{}, &strings.Builder{}); err == nil ||
		!strings.Contains(err.Error(), "opencode: Model unavailable: nope/nope") {
		t.Fatalf("err: %v", err)
	}
}

// One daemon, several checkouts: each claim asks only for the mapped repos;
// an issue task of the --repo checkout's repo runs, pushes and opens its PR
// there, a board task in the daemon's own; a --repo whose repo the factory
// doesn't know, or that isn't a checkout, is reported and left out.
func TestRunDaemonMultiRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "bin")
	os.Mkdir(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "claude"), []byte(`#!/bin/sh
cat >/dev/null
echo x > work.txt && git add work.txt && git commit -qm work
printf '{"type":"result","is_error":false,"result":"{\\"summary\\":\\"did it\\"}"}\n'
`), 0o755)
	t.Setenv("GH_LOG", filepath.Join(tmp, "gh.log"))
	os.WriteFile(filepath.Join(bin, "gh"), []byte(`#!/bin/sh
[ "$2" = create ] && pwd >> "$GH_LOG" && echo https://github.com/o/r/pull/1 && exit 0
exit 1
`), 0o755)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx := context.Background()
	checkout := func(name, repo string) (string, string) { // a clone of a fake GitHub origin .../owner/name.git
		origin, dir := filepath.Join(tmp, "gh", repo+".git"), filepath.Join(tmp, name)
		for _, args := range [][]string{
			{"init", "-q", "--bare", "-b", "main", origin},
			{"init", "-q", "-b", "main", dir},
			{"-C", dir, "config", "user.email", "t@t"}, {"-C", dir, "config", "user.name", "t"},
			{"-C", dir, "commit", "-q", "--allow-empty", "-m", "base"},
			{"-C", dir, "remote", "add", "origin", origin},
			{"-C", dir, "push", "-q", "origin", "main"},
		} {
			if _, err := git(ctx, args...); err != nil {
				t.Fatal(err)
			}
		}
		return dir, origin
	}
	primary, originA := checkout("repo", "a/x")
	other, originB := checkout("other", "b/y")
	stranger, _ := checkout("stranger", "c/z")
	t.Chdir(primary)

	var mu sync.Mutex
	var asked []string
	queue := []map[string]any{
		{"id": "OSF-1", "key": "OSF-1", "title": "board"},
		{"id": "OSF-2", "key": "OSF-2", "title": "issue", "issue": map[string]any{"repo": "B/y", "number": 7}},
	}
	done := map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		parts := strings.Split(r.URL.Path, "/")
		switch {
		case r.URL.Path == "/agent/claim":
			repos := r.URL.Query().Get("repos")
			asked = append(asked, repos)
			if strings.Contains(repos, "c/z") {
				http.Error(w, "repos: c/z is not a repo of this project", 400)
				return
			}
			if len(queue) == 0 {
				w.WriteHeader(204)
				return
			}
			task := queue[0]
			queue = queue[1:]
			json.NewEncoder(w).Encode(map[string]any{"role": "code", "heartbeat_secs": 30,
				"branch": strings.ToLower(task["key"].(string)) + "-x", "task": task})
		case r.URL.Path == "/agent/claims": // startup worktree cleanup
			w.Write([]byte(`{"claims":[]}`))
		case r.URL.Path == "/agent/worktrees": // and its orphan report
			w.Write([]byte(`{"worktrees":[]}`))
		case len(parts) == 5 && parts[4] == "heartbeat":
			w.Write([]byte("{}"))
		case len(parts) == 5 && parts[4] == "complete":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			done[parts[3]] = b
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer srv.Close()

	c := newClient(config{URL: srv.URL, Token: "osf_x"})
	rel, _ := filepath.Rel(primary, other)
	o := runOpts{slots: 1, poll: time.Second, timeout: time.Minute, max: 2, noNotify: true, model: map[string]string{},
		repos: []string{rel, stranger, filepath.Join(tmp, "bin")}}
	if err := runDaemon(ctx, c, o); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a/x,b/y,c/z", "a/x,b/y", "a/x,b/y"}; !slices.Equal(asked, want) {
		t.Fatalf("claims asked for %q, want %q", asked, want)
	}
	if len(done) != 2 {
		t.Fatalf("hand-backs: %+v", done)
	}
	for _, p := range []struct{ origin, branch string }{{originA, "osf-1-x"}, {originB, "osf-2-x"}} {
		if _, err := git(ctx, "-C", p.origin, "rev-parse", "--verify", "refs/heads/"+p.branch); err != nil {
			t.Fatalf("%s not pushed to %s", p.branch, p.origin)
		}
	}
	b, _ := os.ReadFile(filepath.Join(tmp, "gh.log"))
	if got := strings.Fields(string(b)); !slices.Equal(got, []string{filepath.Join(primary, ".osf/wt/OSF-1"), filepath.Join(other, ".osf/wt/OSF-2")}) {
		t.Fatalf("PRs opened from %q", got)
	}
	if _, err := os.Stat(filepath.Join(primary, ".osf/logs/OSF-2.log")); err != nil {
		t.Fatal("logs not in the primary checkout")
	}
}

// readClaude: usage from the init and result events; a subscription login
// (apiKeySource none) reports tokens and no $; no result is "".
func TestReadClaudeUsage(t *testing.T) {
	stream := func(src string) string {
		return `{"type":"system","subtype":"init","model":"claude-opus-5-5","apiKeySource":"` + src + `"}
not json
{"type":"result","is_error":false,"result":"{}","total_cost_usd":1.5,"duration_ms":2000,"num_turns":3,"usage":{"input_tokens":10,"output_tokens":20,"cache_read_input_tokens":30,"cache_creation_input_tokens":40}}
`
	}
	_, _, u := readClaude(strings.NewReader(stream("ANTHROPIC_API_KEY")), io.Discard)
	if u.Kind != "cost" || *u.CostUSD != 1.5 || u.Model != "claude-opus-5-5" || u.InputTokens != 10 || u.OutputTokens != 20 ||
		u.CacheReadTokens != 30 || u.CacheWriteTokens != 40 || u.DurationMS != 2000 || u.NumTurns != 3 {
		t.Fatalf("api key: %+v", u)
	}
	if _, _, u := readClaude(strings.NewReader(stream("none")), io.Discard); u.Kind != "tokens" || u.CostUSD != nil || u.OutputTokens != 20 {
		t.Fatalf("subscription: %+v", u)
	}
	if _, _, u := readClaude(strings.NewReader(`{"type":"system","subtype":"init"}`+"\n"), io.Discard); u.Kind != "" {
		t.Fatalf("no result: %+v", u)
	}
	if s := (runUsage{Kind: "not_metered", DurationMS: 90_000}).String(); s != "not metered, 1m30s" {
		t.Fatalf("String: %q", s)
	}
}

// A finished PR must not be lost to the factory's caps on summary and checks.
func TestClip(t *testing.T) {
	if got := clip("abc", 3); got != "abc" {
		t.Fatalf("clip short: %q", got)
	}
	if got := clip(strings.Repeat("é", 250), 200); len([]rune(got)) != 200 || !strings.HasSuffix(got, "…") {
		t.Fatalf("clip long: %d runes", len([]rune(got)))
	}
}

func TestAgentEnv(t *testing.T) {
	for k, v := range map[string]string{
		"OSF_TOKEN": "s", "GH_TOKEN": "s", "GITHUB_TOKEN": "s", "AWS_SECRET_ACCESS_KEY": "s", "DATABASE_URL": "s",
		"PATH": "/bin", "HOME": "/h", "LANG": "C", "LC_ALL": "C", "ANTHROPIC_API_KEY": "a", "OPENAI_API_KEY": "o",
		"OPENCODE_FOO": "f", "OPENCODE_CONFIG": "inherited", "GOOGLE_CLOUD_PROJECT": "p", "MY_VAR": "m",
	} {
		t.Setenv(k, v)
	}
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "")
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "")
	has := func(env []string, name string) bool {
		return slices.ContainsFunc(env, func(s string) bool { return strings.HasPrefix(s, name+"=") })
	}
	check := func(env []string, want, not []string) {
		t.Helper()
		for _, n := range want {
			if !has(env, n) {
				t.Errorf("missing %s", n)
			}
		}
		for _, n := range not {
			if has(env, n) {
				t.Errorf("leaked %s", n)
			}
		}
	}
	secrets := []string{"OSF_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "AWS_SECRET_ACCESS_KEY", "DATABASE_URL", "MY_VAR"}
	check(agentEnv("claude", nil), []string{"PATH", "HOME", "LANG", "LC_ALL", "ANTHROPIC_API_KEY"},
		append([]string{"OPENAI_API_KEY", "OPENCODE_FOO", "GOOGLE_CLOUD_PROJECT"}, secrets...))
	check(agentEnv("opencode", nil, "OPENCODE_CONFIG=set"), []string{"PATH", "OPENAI_API_KEY", "OPENCODE_FOO", "ANTHROPIC_API_KEY"}, secrets)
	if env := agentEnv("opencode", nil, "OPENCODE_CONFIG=set"); !slices.Contains(env, "OPENCODE_CONFIG=set") || slices.Contains(env, "OPENCODE_CONFIG=inherited") {
		t.Errorf("kv must override: %v", env)
	}
	// --env passes by name, but never the denied ones
	check(agentEnv("claude", []string{"DATABASE_URL", "OSF_TOKEN", "GH_TOKEN"}), []string{"DATABASE_URL"}, []string{"OSF_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"})
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "1")
	check(agentEnv("claude", nil), []string{"AWS_SECRET_ACCESS_KEY"}, []string{"GOOGLE_CLOUD_PROJECT"})
	t.Setenv("CLAUDE_CODE_USE_VERTEX", "1")
	check(agentEnv("claude", nil), []string{"GOOGLE_CLOUD_PROJECT"}, []string{"OSF_TOKEN", "GH_TOKEN"})
}

// Leftover worktrees at start: clean and pushed ones go, work is kept, held
// keys and non-worktrees are left alone, a deleted directory is pruned.
func TestCleanWorktrees(t *testing.T) {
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
		return string(out)
	}
	origin, repo := filepath.Join(tmp, "origin.git"), filepath.Join(tmp, "repo")
	run(tmp, "init", "-q", "--bare", "-b", "main", origin)
	run(tmp, "clone", "-q", origin, repo)
	run(repo, "checkout", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("a"), 0o644)
	run(repo, "add", ".")
	run(repo, "commit", "-qm", "init")
	run(repo, "push", "-q", "-u", "origin", "main")
	os.MkdirAll(filepath.Join(repo, ".osf/wt"), 0o755)
	os.WriteFile(filepath.Join(repo, ".osf/.gitignore"), []byte("*\n"), 0o644)
	wt := func(key string) string {
		p := filepath.Join(repo, ".osf/wt", key)
		run(repo, "worktree", "add", "-q", "-b", "br-"+key, p, "main")
		return p
	}
	exists := func(key string) bool { _, err := os.Stat(filepath.Join(repo, ".osf/wt", key)); return err == nil }
	setup := func() {
		wt("CLEAN")
		wt("HELD")
		os.WriteFile(filepath.Join(wt("DIRTY"), "a.txt"), []byte("edited"), 0o644)
		ahead := wt("AHEAD")
		os.WriteFile(filepath.Join(ahead, "b.txt"), []byte("b"), 0o644)
		run(ahead, "add", ".")
		run(ahead, "commit", "-qm", "local only")
		os.MkdirAll(filepath.Join(repo, ".osf/wt/PLAIN"), 0o755)
		gone := wt("GONE")
		os.RemoveAll(gone) // deleted by hand: git still lists it
	}
	setup()

	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	// the factory can't be asked: nothing is removed
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) }))
	defer bad.Close()
	cleanWorktrees(ctx, newClient(config{URL: bad.URL, Token: "osf_x"}), []string{repo})
	for _, k := range []string{"CLEAN", "HELD", "DIRTY", "AHEAD", "PLAIN"} {
		if !exists(k) {
			t.Fatalf("%s removed although the claims were unknown", k)
		}
	}
	if !strings.Contains(logs.String(), "worktree cleanup skipped") {
		t.Fatalf("log: %s", logs.String())
	}

	reported := map[string]orphanWorktree{} // POST /agent/worktrees
	var dropped []string                    // DELETE /agent/worktrees/{key}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/agent/claims" && r.Method == "GET":
			fmt.Fprint(w, `{"claims":[{"task_id":"x","key":"HELD","lease_until":"2099-01-01T00:00:00Z"}]}`)
		case r.URL.Path == "/agent/worktrees" && r.Method == "POST":
			var o orphanWorktree
			json.NewDecoder(r.Body).Decode(&o)
			reported[o.Key] = o
			w.WriteHeader(204)
		case r.URL.Path == "/agent/worktrees" && r.Method == "GET":
			// an earlier report of a worktree deleted by hand, and one of another machine
			json.NewEncoder(w).Encode(map[string]any{"worktrees": []orphanWorktree{
				{Key: "BYHAND", Path: filepath.Join(repo, ".osf/wt/BYHAND")}, {Key: "ELSEWHERE", Path: "/other/repo/.osf/wt/ELSEWHERE"}}})
		case strings.HasPrefix(r.URL.Path, "/agent/worktrees/") && r.Method == "DELETE":
			dropped = append(dropped, strings.TrimPrefix(r.URL.Path, "/agent/worktrees/"))
			w.WriteHeader(204)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	logs.Reset()
	cleanWorktrees(ctx, newClient(config{URL: srv.URL, Token: "osf_x"}), []string{repo})
	// kept worktrees are reported once each as orphaned; removed and gone ones are dropped
	if d, a := reported["DIRTY"], reported["AHEAD"]; len(reported) != 2 ||
		!d.Dirty || d.Ahead != 0 || d.Branch != "br-DIRTY" || d.Path != filepath.Join(repo, ".osf/wt/DIRTY") || d.Reason != "unpushed work, kept" ||
		a.Dirty || a.Ahead != 1 || a.Branch != "br-AHEAD" {
		t.Errorf("orphans reported: %+v", reported)
	}
	if slices.Sort(dropped); !slices.Equal(dropped, []string{"BYHAND", "CLEAN"}) {
		t.Errorf("orphans dropped: %v, want BYHAND and CLEAN", dropped)
	}
	if exists("CLEAN") || !strings.Contains(logs.String(), "CLEAN: removed leftover worktree") {
		t.Errorf("clean leftover kept; log: %s", logs.String())
	}
	if strings.Contains(run(repo, "worktree", "list"), "/CLEAN") {
		t.Error("CLEAN still in git's worktree list")
	}
	for _, k := range []string{"DIRTY", "AHEAD"} {
		if !exists(k) || !strings.Contains(logs.String(), k+": unpushed work, kept: ") {
			t.Errorf("%s must be kept and logged; log: %s", k, logs.String())
		}
	}
	if !exists("HELD") {
		t.Error("a held key's worktree was removed")
	}
	if !exists("PLAIN") || !strings.Contains(logs.String(), "PLAIN: not a git worktree, kept") {
		t.Errorf("a non-git directory must be kept; log: %s", logs.String())
	}
	// the stale entry for GONE was pruned: the key's worktree can be made again
	run(repo, "worktree", "add", "-q", "-b", "br-GONE2", filepath.Join(repo, ".osf/wt/GONE"), "main")
}

// Every refine prompt carries the blast-radius rubric and the directory-prefix
// rule (OSF-94): auto-merge judges both, so the refiner must know what they mean.
func TestRefineRulesInPrompts(t *testing.T) {
	var cl claim
	cl.Role, cl.Task.Key = "refine", "OSF-1"
	texts := map[string]string{"osf run": runPrompt(cl, ""), "brief": brief(cl)}
	for _, tl := range tools {
		if tl.Name == "complete" || tl.Name == "refine_bulk" {
			texts["mcp "+tl.Name] = tl.Description
		}
	}
	if len(texts) != 4 {
		t.Fatalf("prompts found: %v", slices.Collect(maps.Keys(texts)))
	}
	for name, s := range texts {
		for _, want := range []string{"low = UI/components", "medium = an additive migration", "high = a destructive migration", "directory prefixes"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s prompt lacks %q", name, want)
			}
		}
	}
	cl.Role = "code"
	if strings.Contains(runPrompt(cl, ""), "directory prefixes") {
		t.Error("code prompt carries the refine rules")
	}
}
