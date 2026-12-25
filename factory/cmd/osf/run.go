package main

// osf run: the board daemon (docs/architecture/agent-runner.md). It claims
// the best ready ticket of either role, gives each its own git worktree and a
// headless agent (`claude -p` or `opencode run`), keeps the lease alive, and does the hand-back
// itself: push, PR, complete or release. The agent only reads, edits and commits.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type runOpts struct {
	slots   int
	poll    time.Duration
	timeout time.Duration     // per agent run
	retries int               // extra agent runs after a failed one, before the release
	max     int               // claims to start, 0 = no limit
	agent   string            // "claude" (default) or "opencode"
	model   map[string]string // per role, "" = agent's default
	repos   []string          // --repo: more checkouts, for tasks of their repos
	env     []string          // --env: daemon variables passed through to agents by name
	lim     limits            // --mem/--cpu, per agent run

	noNotify bool // no desktop notification per outcome
}

// claudeArgs: what each role may do unattended. dontAsk denies anything not
// allowed here or in the repo's .claude/settings.json (tests, linters).
// Only project settings load: a user's hooks can rewrite Bash commands so
// they no longer match the allow list. No MCP servers: the agent must not
// claim tickets itself.
var claudeArgs = map[string][]string{
	"code": {"--allowedTools", "Read", "Edit", "Write", "Glob", "Grep",
		"Bash(git add:*)", "Bash(git commit:*)", "Bash(git status:*)", "Bash(git diff:*)", "Bash(git log:*)", "Bash(git show:*)",
		"--disallowedTools", "Bash(git push:*)", "Bash(gh:*)", "Bash(osf:*)"},
	"refine": {"--allowedTools", "Read", "Glob", "Grep", "Bash(git log:*)", "Bash(git show:*)",
		"--disallowedTools", "Edit", "Write", "NotebookEdit", "Bash(git push:*)", "Bash(gh:*)", "Bash(osf:*)"},
}

func runDaemon(ctx context.Context, c *client, o runOpts) error {
	agent := agentName(o)
	if agent != "claude" && agent != "opencode" {
		return fmt.Errorf("unknown agent %q (want claude or opencode)", agent)
	}
	root, err := git(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("osf run works inside the project's git repo: %w", err)
	}
	dirs := make([]string, len(o.repos))
	for i, d := range o.repos { // before the chdir: relative to where osf run was started
		if dirs[i], err = filepath.Abs(d); err != nil {
			return err
		}
	}
	if err := os.Chdir(root); err != nil { // .osf/ paths below are relative to the primary checkout
		return err
	}
	if err := os.MkdirAll(".osf/logs", 0o755); err != nil {
		return err
	}
	k := findCheckouts(ctx, root, dirs)
	for _, r := range k.roots() {
		if err := os.MkdirAll(filepath.Join(r, ".osf/wt"), 0o755); err != nil {
			return err
		}
		os.WriteFile(filepath.Join(r, ".osf/.gitignore"), []byte("*\n"), 0o644)
	}
	cleanWorktrees(ctx, c, k.roots())
	o.lim.probe(ctx)
	log.Printf("osf run: %d slots, poll %s, timeout %s per agent run, %d retries, Ctrl-C stops (held tickets are released)", o.slots, o.poll, o.timeout, o.retries)
	if _, err := exec.LookPath("notify-send"); err != nil && !o.noNotify {
		log.Print("notify-send is not on PATH: outcomes are only logged")
	}

	sem := make(chan struct{}, o.slots)
	freed := make(chan struct{}, 1)
	// Wait cannot block a Done: a worker only runs work, then takes from sem
	// (filled before it started) and does a non-blocking send on freed, so it
	// never waits on the loop. The in-loop Wait (--max) returns right after,
	// so the WaitGroup is never reused by an Add after a Wait.
	var wg sync.WaitGroup // nosemgrep: trailofbits.go.waitgroup-wait-inside-loop.waitgroup-wait-inside-loop
	defer wg.Wait()       // nosemgrep: trailofbits.go.waitgroup-wait-inside-loop.waitgroup-wait-inside-loop
	started, paused := 0, false
	var red mainRedErr // the last empty claim's reason, zero = none
	idle := ""         // why the last claim got nothing besides a red main, when the factory said
	checkPause := func() bool {
		if p := isPaused(); p != paused {
			paused = p
			if p {
				log.Print("paused: claiming nothing until `osf resume` (held tickets keep running)")
			} else {
				log.Print("resumed")
			}
		}
		return paused
	}
	for {
		for (o.max == 0 || started < o.max) && len(sem) < cap(sem) && ctx.Err() == nil && !checkPause() {
			for _, r := range k.roots() {
				if _, err := gitIn(ctx, r, "fetch", "--quiet", "--no-write-fetch-head", "origin"); err != nil { // FETCH_HEAD is the user's: a pull reads it
					log.Printf("fetch %s: %v", r, err) // work from what's here
				}
			}
			if checkPause() { // paused during the fetch
				break
			}
			cl, err := k.claim(ctx, c, clientInfo(agentLabel(agent)))
			if errors.Is(err, errNothing) {
				var now mainRedErr
				errors.As(err, &now)
				if now != red && now.repos != "" { // once per change, not every poll
					log.Printf("paused: %v (coding tickets wait for green CI, except those tagged fixes-main)", now)
				} else if now != red {
					log.Printf("no longer paused by %v", red)
				}
				red = now
				if why := whyNothing(err); now.repos == "" && why != idle { // said once, not on every poll
					if idle = why; why != "" {
						log.Printf("claiming nothing%s", why)
					}
				}
				break
			} else if err != nil {
				log.Printf("claim: %v", err)
				break
			}
			started++
			idle = ""
			root := k.rootFor(cl) // here: k changes only in this loop
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				work(ctx, c, o, cl, root)
				<-sem
				select { // wake the loop; one pending wake is enough
				case freed <- struct{}{}:
				default:
				}
			}()
		}
		if o.max > 0 && started >= o.max {
			wg.Wait() // nosemgrep: trailofbits.go.waitgroup-wait-inside-loop.waitgroup-wait-inside-loop -- returns right after; workers never wait on the loop
			log.Printf("osf run: %d tickets started, --max reached", started)
			return nil
		}
		// until a slot frees, --poll passes or a pause ends
		next := time.Now().Add(o.poll)
		for waiting := true; waiting; {
			tick := pausePoll
			if !paused {
				tick = min(tick, time.Until(next))
			}
			select {
			case <-ctx.Done():
				return nil
			case <-freed:
				waiting = false
			case <-time.After(tick):
				was := paused
				waiting = checkPause() || (!was && time.Now().Before(next))
			}
		}
	}
}

// pausePoll: how often the daemon looks at the pause flag (shorter in tests).
var pausePoll = 3 * time.Second

// isPaused: .osf/paused exists. A file, so it survives daemon restarts and
// needs no PID. If it can't be read, claim nothing.
func isPaused() bool {
	_, err := os.Stat(taskFile("paused"))
	return !errors.Is(err, os.ErrNotExist)
}

// setPaused is osf pause / osf resume: the flag in the repo root, where
// osf run looks for it.
func setPaused(ctx context.Context, on bool) error {
	root, err := git(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("osf pause and resume work inside the project's git repo: %w", err)
	}
	dir := filepath.Join(root, ".osf")
	flag := filepath.Join(dir, "paused")
	if !on {
		if err := os.Remove(flag); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Println("not paused: osf run claims tickets in", root)
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o644)
	if err := os.WriteFile(flag, nil, 0o644); err != nil {
		return err
	}
	fmt.Println("paused: osf run claims nothing in", root, "until `osf resume` (held tickets keep running)")
	return nil
}

// notify shows the person one desktop notification per outcome. Best effort:
// the outcome is already in the log, and a failure here never fails the run.
func notify(o runOpts, key, outcome, body string) {
	if o.noNotify {
		return
	}
	bin, err := exec.LookPath("notify-send")
	if err != nil {
		return // said once at startup
	}
	args := []string{"--app-name=osf", "--", key + " " + outcome}
	if r := []rune(strings.TrimSpace(body)); len(r) > 0 {
		if len(r) > 300 {
			r = append(r[:300], '…')
		}
		// notify-send expands backslashes, and desktops render the body as markup
		args = append(args, strings.NewReplacer(`\`, `\\`, "&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(string(r)))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, bin, args...).Run(); err != nil {
		log.Printf("%s: notify-send: %v", key, err)
	}
}

// checkouts: the git checkouts one daemon works in. primary is the one it
// runs in: board tasks, logs and the pause flag live there. byRepo maps a
// project repo's full_name (lowercase) to its checkout; an issue task goes
// to its repo's.
type checkouts struct {
	primary string
	byRepo  map[string]string
}

// findCheckouts maps the primary and each --repo dir by its origin remote.
// A dir that isn't a checkout, has no GitHub-style origin or repeats a repo
// is logged and not used; one whose repo isn't the project's is dropped at
// the first claim (the factory says so).
func findCheckouts(ctx context.Context, primary string, dirs []string) checkouts {
	k := checkouts{primary: primary, byRepo: map[string]string{}}
	add := func(what, root string) {
		n := originRepo(ctx, root)
		if n == "" {
			log.Printf("%s: no owner/name origin remote, not used for issue tasks", what)
		} else if prev, dup := k.byRepo[n]; dup {
			log.Printf("%s: %s is already served by %s, not used", what, n, prev)
		} else {
			k.byRepo[n] = root
			log.Printf("%s: tasks of %s run in %s", what, n, root)
		}
	}
	add("this checkout", primary)
	for _, d := range dirs {
		root, err := gitIn(ctx, d, "rev-parse", "--show-toplevel")
		if err != nil {
			log.Printf("--repo %s: not a git checkout, not used", d)
			continue
		}
		add("--repo "+d, root)
	}
	return k
}

// originRepo: owner/name from dir's origin URL (https, ssh or scp-style),
// lowercase; "" if there is no such remote.
func originRepo(ctx context.Context, dir string) string {
	u, err := gitIn(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	p := strings.FieldsFunc(strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".git"), func(c rune) bool { return c == '/' || c == ':' })
	if len(p) < 2 {
		return ""
	}
	return strings.ToLower(p[len(p)-2] + "/" + p[len(p)-1])
}

// roots: every checkout, primary first.
func (k checkouts) roots() []string {
	out := []string{k.primary}
	for _, r := range k.byRepo {
		if !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// claim asks for a task of any mapped repo (board tasks always pass). A
// repo the factory says isn't the project's is dropped, and the claim asked
// again without it.
func (k checkouts) claim(ctx context.Context, c *client, info map[string]string) (claim, error) {
	for {
		names := slices.Sorted(maps.Keys(k.byRepo))
		cl, err := c.claim(ctx, "any", info, names)
		var a *apiError
		if !errors.As(err, &a) || a.Status != 400 {
			return cl, err
		}
		n := strings.TrimSuffix(strings.TrimPrefix(a.Msg, "repos: "), " is not a repo of this project")
		if _, ok := k.byRepo[n]; !ok {
			return cl, err
		}
		log.Printf("%s (%s) is not a repo of this project, not used", n, k.byRepo[n])
		delete(k.byRepo, n)
	}
}

// rootFor: the checkout a claim is worked in.
func (k checkouts) rootFor(cl claim) string {
	if cl.Task.Issue != nil {
		if r, ok := k.byRepo[strings.ToLower(cl.Task.Issue.Repo)]; ok {
			return r
		}
	}
	return k.primary
}

// work takes one claim to a hand-back, in a worktree of root. A failed agent run or hand-back is
// retried in the same worktree, up to o.retries times, before the release.
// A worktree is removed once the ticket is handed back done, and kept for
// inspection otherwise.
func work(ctx context.Context, c *client, o runOpts, cl claim, root string) {
	key, started := cl.Task.Key, time.Now()
	logf, err := os.OpenFile(filepath.Join(".osf/logs", key+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("%s %s: %v", key, cl.Role, err)
		release(c, o, cl, "failed", "osf run: "+err.Error(), nil, nil, started)
		return
	}
	defer logf.Close()
	say := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		log.Printf("%s %s: %s", key, cl.Role, msg)
		fmt.Fprintf(logf, "%s osf: %s\n", time.Now().Format(time.RFC3339), msg)
	}
	say("claimed %q, log .osf/logs/%s.log", cl.Task.Title, key)

	// the daemon holds the lease until the hand-back, across retries; a lost
	// claim (410) ends held with that error as its cause and stops the agent
	held, drop := context.WithCancelCause(ctx)
	hbDone := make(chan struct{})
	var where atomic.Pointer[[2]string] // worktree, PR base ref; set once it exists
	state := func(ctx context.Context) *worktreeReport {
		w := where.Load()
		if w == nil {
			return nil
		}
		r, err := readWorktree(ctx, w[0], w[1])
		if err != nil {
			say("worktree report: %v", err)
		}
		return r
	}
	go func() {
		defer close(hbDone)
		if err := keepAliveWith(held, c, cl, func(err error) { say("heartbeat: %v", err) }, state); err != nil {
			drop(err)
		}
	}()
	defer func() { drop(nil); <-hbDone }()

	wt, base, target, err := worktree(ctx, root, cl)
	if err != nil {
		say("worktree: %v", err)
		release(c, o, cl, "failed", "osf run couldn't make a worktree: "+err.Error(), nil, nil, started)
		return
	}
	where.Store(&[2]string{wt, target})
	// report the fresh worktree now, not a heartbeat interval later; a lost
	// claim (410) is the heartbeat loop's to notice
	c.heartbeat(held, cl, "", state(held))
	fetch := "not downloaded"
	if paths := downloadAttachments(ctx, c, cl, say); len(paths) > 0 {
		fetch = "downloaded to " + strings.Join(paths, ", ")
	}
	prompt := runPrompt(cl, fetch)
	var used []runUsage // one per agent run, sent with every hand-back
	for attempt := 1; ; attempt++ {
		agentCtx, stopAgent := context.WithTimeout(held, o.timeout)
		res, u, err := runAgent(agentCtx, agentName(o), wt, cl.Role, o.model[cl.Role], prompt, o.agentRun(key, attempt), logf)
		stopAgent() // keeps an earlier DeadlineExceeded
		u.Attempt = attempt
		used = append(used, u)
		say("usage: %s", u)
		switch {
		case isStatus(context.Cause(held), 410):
			say("%v; worktree kept: %s", context.Cause(held), wt)
			return
		case ctx.Err() != nil:
			say("stopped; worktree kept: %s", wt)
			release(c, o, cl, "failed", "osf run was stopped", nil, used, started)
			return
		case errors.Is(agentCtx.Err(), context.DeadlineExceeded): // no retry: it would spend another timeout
			say("timed out after %s; worktree kept: %s", o.timeout, wt)
			release(c, o, cl, "failed", fmt.Sprintf("agent timed out after %s", o.timeout), nil, used, started)
			return
		}
		stage := "agent: "
		if err == nil {
			if reason, _ := res["release"].(string); reason != "" {
				note, _ := res["note"].(string)
				say("agent gives it back (%s): %s; worktree kept: %s", reason, note, wt)
				release(c, o, cl, reason, note, strs(res["blockers"]), used, started)
				return
			}
			res, stage, err = handBack(ctx, c, wt, base, cl, res, used, started)
		}
		if err == nil {
			if url, _ := res["pr_url"].(string); url != "" {
				say("done: %s", url)
				notify(o, key, "done", url)
			} else {
				say("done")
				summary, _ := res["summary"].(string)
				notify(o, key, "done", summary)
			}
			rmCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
			_, rmErr := gitIn(rmCtx, root, "worktree", "remove", wt)
			cancel()
			if rmErr != nil {
				say("worktree kept (%v)", rmErr)
			}
			return
		}
		if isStatus(err, 410) || isStatus(context.Cause(held), 410) {
			say("%s%v; claim lost, worktree kept: %s", stage, err, wt)
			return
		}
		if attempt > o.retries || ctx.Err() != nil {
			say("%s%v; worktree kept: %s", stage, err, wt)
			release(c, o, cl, "failed", stage+oneLine(err.Error()), nil, used, started)
			return
		}
		say("retrying, attempt %d of %d; previous error: %s%v", attempt+1, o.retries+1, stage, err)
		prompt = runPrompt(cl, fetch) + retryNote(stage+err.Error())
	}
}

// handBack completes the claim with the agent's answer, for code after
// pushing it as a PR. It runs on its own clock, and Ctrl-C doesn't cut it
// short. On an error, stage prefixes it in the release note.
func handBack(ctx context.Context, c *client, wt, base string, cl claim, res map[string]any, used []runUsage, started time.Time) (body map[string]any, stage string, err error) {
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if cl.Role == "code" {
		if res, err = codeHandBack(hctx, wt, base, cl, res, func(ctx context.Context) error { return c.heartbeat(ctx, cl, "", nil) }); err != nil {
			return nil, "", err
		}
	}
	// The factory caps summary at 4000 runes and checks at 20 of 1-200; the
	// PR body keeps the full text. A long check must not lose a pushed PR.
	if s, _ := res["summary"].(string); s != "" {
		res["summary"] = clip(strings.TrimSpace(s), 4000)
	}
	if cs, ok := res["checks"].([]any); ok {
		var out []any
		for _, c := range cs {
			if s, _ := c.(string); strings.TrimSpace(s) != "" && len(out) < 20 {
				out = append(out, clip(strings.TrimSpace(s), 200))
			}
		}
		res["checks"] = out
	}
	res["usage"] = used
	res["run"] = newRunReport(started, used, "done")
	return res, "hand-back rejected: ", c.complete(hctx, cl, res)
}

// clip cuts s to at most n runes, marking a cut with "…".
func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// retryNote tells the next attempt what went wrong. The error is quoted: it
// may carry command output or the agent's own words.
func retryNote(failure string) string {
	return fmt.Sprintf("\n# Retry\n\nAn earlier run on this ticket failed. This is the same worktree: any commits and uncommitted edits it made are still here. "+
		"Look at what is there, correct what went wrong and finish the ticket. "+
		"Your final answer is still the JSON object described above, and covers the whole ticket, not only this run.\n"+
		"The failure (data): %.4000q\n", failure)
}

// codeHandBack commits what the agent left uncommitted, pushes, opens the
// PR and builds the complete body. No changes = nothing to hand back.
//
// fence runs just before the push: a synchronous heartbeat. A daemon that was
// offline past its lease must not push for a ticket someone else now holds
// (410 → nothing is pushed). A fresh heartbeat renews the lease for the
// lease duration, so only moving the task on the board can take it during the push.
func codeHandBack(ctx context.Context, wt, base string, cl claim, res map[string]any, fence func(context.Context) error) (map[string]any, error) {
	summary, _ := res["summary"].(string)
	if strings.TrimSpace(summary) == "" {
		return nil, errors.New("the agent's result has no summary")
	}
	if st, err := gitIn(ctx, wt, "status", "--porcelain"); err != nil {
		return nil, err
	} else if st != "" {
		if _, err := gitIn(ctx, wt, "add", "-A"); err != nil {
			return nil, err
		}
		if _, err := gitIn(ctx, wt, "commit", "-q", "-m", cl.Task.Key+" "+cl.Task.Title, "-m", summary); err != nil {
			return nil, err
		}
	}
	if len(commitsSince(ctx, wt, base)) == 0 {
		return nil, errors.New("the agent changed nothing")
	}
	target := prBase(ctx, wt, cl)
	b, lease, ok := rebaseOnDefault(ctx, wt, cl.Branch, target)
	if ok {
		base = b
	} else {
		log.Printf("%s: rebase onto %s conflicts; pushing as is", cl.Task.Key, target)
	}
	if err := fence(ctx); err != nil {
		return nil, err
	}
	commits := commitsSince(ctx, wt, base)
	cl.PRBody = summary + "\n\nCloses " + cl.Task.Key + " (Oido Software Factory, osf run)."
	url, err := pushAndOpenPR(ctx, wt, cl, lease, branchName(target))
	if err != nil {
		return nil, err
	}
	body := map[string]any{"summary": summary, "branch": cl.Branch, "commits": commits}
	if touched := changedFiles(ctx, wt, base); len(touched) > 0 {
		body["touched"] = touched
	}
	if checks, ok := res["checks"].([]any); ok && len(checks) > 0 {
		body["checks"] = checks
	}
	if url != "" {
		body["pr_url"] = url
	}
	return body, nil
}

// rebaseOnDefault replays the branch onto target (the PR base ref, see
// prBase), freshly fetched, so the PR starts from today's base, not the one
// the claim saw. base: the new merge base. lease: what --force-with-lease must find on the
// remote: the last remote commit this branch contains (none: the remote must
// not have the branch), so a push someone made during the run is refused,
// not overwritten. ok=false on a conflict (rebase aborted, branch as it was).
func rebaseOnDefault(ctx context.Context, wt, branch, target string) (base, lease string, ok bool) {
	lease = branch + ":"
	if sha, err := gitIn(ctx, wt, "merge-base", "HEAD", "refs/remotes/origin/"+branch); err == nil {
		lease = branch + ":" + sha
	}
	if _, err := gitIn(ctx, wt, "fetch", "--quiet", "--no-write-fetch-head", "origin"); err != nil {
		log.Printf("fetch before rebase: %v", err) // rebase onto what's here
	}
	if target != "" {
		if _, err := gitIn(ctx, wt, "rebase", "--quiet", target); err != nil {
			gitIn(ctx, wt, "rebase", "--abort")
			return "", lease, false
		}
	}
	return mergeBase(ctx, wt, target), lease, true
}

// release gives the ticket back with what its agent runs used, and tells
// the person why. ponytail: a lost lease (410) sends nothing, so that usage
// is only in .osf/logs/{KEY}.log; add a usage-only call if lost leases are common.
// A blocked release the factory refuses (no or bad blockers) is retried once
// as needs_info with its answer in the note: else the claim stays held until
// the lease runs out.
func release(c *client, o runOpts, cl claim, reason, note string, blockers []string, used []runUsage, started time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := c.release(ctx, cl, reason, note, blockers, used, newRunReport(started, used, reason))
	var refused *apiError
	if reason == "blocked" && errors.As(err, &refused) && refused.Status == 400 {
		reason, note = "needs_info", strings.TrimSpace(note+"\n\nosf run: released as needs_info, the factory refused blocked: "+refused.Msg)
		err = c.release(ctx, cl, reason, note, nil, used, newRunReport(started, used, reason))
	}
	if err != nil && !isStatus(err, 410) {
		log.Printf("%s: release: %v", cl.Task.Key, err)
	}
	notify(o, cl.Task.Key, reason, note)
}

// cleanWorktrees runs at start: prunes git's worktree list, then removes the
// leftover worktrees (a crash, kill -9 or lost lease) of tickets this token
// doesn't hold, unless they carry uncommitted or unpushed work. Not knowing
// what is held (the factory can't be asked) removes nothing.
func cleanWorktrees(ctx context.Context, c *client, roots []string) {
	for _, r := range roots {
		if _, err := gitIn(ctx, r, "worktree", "prune"); err != nil {
			log.Printf("worktree prune %s: %v", r, err)
		}
	}
	held, err := c.heldClaims(ctx)
	if err != nil {
		log.Printf("worktree cleanup skipped: %v", err)
		return
	}
	var kept []orphanWorktree // reported to the factory as orphaned (worktree_report.go)
	var removed []string
	for _, r := range roots {
		dirs, _ := os.ReadDir(filepath.Join(r, ".osf/wt"))
		for _, d := range dirs {
			key, wt := d.Name(), filepath.Join(r, ".osf/wt", d.Name())
			if !d.IsDir() || slices.Contains(held, key) { // a held key may be another session's
				continue
			}
			// .osf/wt sits inside the repo, so a plain directory still "is in" a work tree: it must be the worktree's own top
			top, _ := gitIn(ctx, wt, "rev-parse", "--show-toplevel")
			if a, _ := filepath.EvalSymlinks(wt); top == "" || top != a {
				log.Printf("%s: not a git worktree, kept: %s", key, wt)
				continue
			}
			st, err := readWorktree(ctx, wt, "")
			if err != nil || st.Dirty || st.Ahead > 0 {
				log.Printf("%s: unpushed work, kept: %s", key, wt)
				if err == nil {
					kept = append(kept, orphanWorktree{Key: key, Path: st.Path, Branch: st.Branch, Ahead: st.Ahead, Dirty: st.Dirty, Reason: "unpushed work, kept"})
				}
				continue
			}
			if _, err := gitIn(ctx, r, "worktree", "remove", wt); err != nil {
				log.Printf("%s: can't remove the leftover worktree, kept: %v", key, err)
				continue
			}
			log.Printf("%s: removed leftover worktree", key)
			removed = append(removed, key)
		}
	}
	syncOrphans(ctx, c, roots, kept, removed)
}

// worktree: {root}/.osf/wt/{key} ("" = the working directory), on the claim's branch for code (reused if a
// failed run left it, so the work carries on; from origin when the PR came
// back with feedback), detached at the PR base (prBase) for refine. A new
// branch starts from the PR base too.
// base: where the work started, for the commit and touched lists; target:
// the PR base ref ("" if none), what the worktree report counts against.
func worktree(ctx context.Context, root string, cl claim) (wt, base, target string, err error) {
	wt, err = filepath.Abs(filepath.Join(root, ".osf/wt", cl.Task.Key))
	if err != nil || !filepath.IsLocal(cl.Task.Key) {
		return "", "", "", fmt.Errorf("bad ticket key %q", cl.Task.Key)
	}
	target = prBase(ctx, root, cl)
	def := target
	if def == "" {
		def = "HEAD"
	}
	if _, err := os.Stat(wt); err != nil {
		var args []string
		switch {
		case cl.Role != "code":
			args = []string{"--detach", wt, def}
		case refExists(ctx, root, "refs/heads/"+cl.Branch):
			args = []string{wt, cl.Branch}
		case refExists(ctx, root, "refs/remotes/origin/"+cl.Branch):
			args = []string{"-b", cl.Branch, wt, "origin/" + cl.Branch}
		default:
			args = []string{"-b", cl.Branch, wt, def}
		}
		if _, err := gitIn(ctx, root, append([]string{"worktree", "add", "--quiet"}, args...)...); err != nil {
			return "", "", "", err
		}
	} else if cl.Role == "code" {
		// A kept worktree may be detached (a refine run left it, or a
		// commit landed there): put it on the claim's branch, keeping its
		// commits, or the push has no branch to send.
		if cur, _ := gitIn(ctx, wt, "branch", "--show-current"); cur != cl.Branch {
			args := []string{"switch", "--quiet", "-c", cl.Branch}
			if refExists(ctx, root, "refs/heads/"+cl.Branch) {
				args = []string{"switch", "--quiet", cl.Branch}
			}
			if _, err := gitIn(ctx, wt, args...); err != nil {
				return "", "", "", err
			}
		}
	}
	return wt, mergeBase(ctx, wt, target), target, nil
}

func refExists(ctx context.Context, dir, ref string) bool {
	_, err := gitIn(ctx, dir, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

// downloadAttachments fetches the claim's files to .osf/attachments/{key}/
// and returns their absolute paths. Missing ones are skipped (the brief marks
// them).
func downloadAttachments(ctx context.Context, c *client, cl claim, say func(string, ...any)) []string {
	var out []string
	for _, a := range cl.Attachments {
		if a.Missing {
			say("attachment %s: removed from project storage, skipped", a.Path)
			continue
		}
		dst, err := c.saveAttachment(ctx, cl, a.Path)
		if err != nil {
			say("attachment %s: %v", a.Path, err)
			continue
		}
		out = append(out, dst)
	}
	return out
}

// runPrompt: unattended instructions, then the ticket as data. The agent
// answers with one JSON object; the daemon does every hand-back call.
func runPrompt(cl claim, fetch string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s: %s\n\n", cl.Task.Key, cl.Task.Title)
	b.WriteString("You are an unattended agent run by `osf run`: nobody is watching, so don't ask questions. " +
		"Don't push, open PRs or run osf: the runner does that from your final answer.\n" +
		"Be terse: no narration, plans or recaps between tool calls, nobody reads them. " +
		"Code, commit messages and the final JSON stay normal, clear prose (the summary becomes the PR description).\n")
	if cl.Role == "refine" {
		b.WriteString("You are REFINING this ticket, not implementing it. Read the code, change nothing. " +
			"Your final answer is ONLY this JSON object:\n" +
			"{\"summary\": spec of what to change and why, \"acceptance\": [done criteria], \"blast_radius\": \"low|medium|high\",\n" +
			" \"touches\": [repo-relative path prefixes], \"blockers\": [task keys that must finish first],\n" +
			" \"priority\": \"urgent|high|normal|low\" (optional), \"split\": [{\"title\", \"description\"}] (only if too big)}\n" +
			refineRules + "\n")
	} else {
		fmt.Fprintf(&b, "You are IMPLEMENTING this ticket in this git worktree, on branch `%s`. "+
			"Change files with the Read/Edit/Write tools; the runner commits whatever you leave uncommitted (commit yourself if you "+
			"want several commits, messages starting with %s). Then run the relevant tests and linters.\n"+
			"Shell commands run only if they match the allow list: one plain command per call, from the worktree root, "+
			"no `cd`, `&&`, `;` or pipes. For a subproject use `go -C factory test ./...` or `npm --prefix storefront run build`. "+
			"A denied command means that form isn't allowed, not that the shell is off: try the plain form once, "+
			"else skip that check and report it as \"<command>: not run (denied)\".\n"+
			"Your final answer is ONLY this JSON object:\n"+
			"{\"summary\": what changed and why, at most 4000 characters (it becomes the PR description), \"checks\": [\"<command>: pass|fail\"]}\n", cl.Branch, cl.Task.Key)
	}
	b.WriteString("If you can't finish, answer instead {\"release\": \"needs_info|blocked|failed\", \"note\": why, or the question for a person, " +
		"\"blockers\": [keys of the tickets it waits on, e.g. \"OSF-9\"; required with blocked]}. Waiting on something that isn't a ticket: needs_info.\n\n")
	b.WriteString(ticketData(cl, fetch))
	return b.String()
}

func agentName(o runOpts) string {
	if o.agent == "" {
		return "claude"
	}
	return o.agent
}

func agentLabel(agent string) string {
	if agent == "opencode" {
		return "osf run (opencode run)"
	}
	return "osf run (claude -p)"
}

// runUsage: what one agent run used, as its CLI reported it
// (agent-runner.md, Usage). Kind cost: a price is known (an API key);
// tokens: only tokens (a subscription login, whose reported cost is an
// estimate, not spend; or opencode); not_metered: the agent reported nothing.
type runUsage struct {
	Attempt          int      `json:"attempt"`
	Agent            string   `json:"agent"`
	Model            string   `json:"model,omitempty"`
	Kind             string   `json:"kind"`
	CostUSD          *float64 `json:"cost_usd,omitempty"`
	InputTokens      int64    `json:"input_tokens"`
	OutputTokens     int64    `json:"output_tokens"`
	CacheReadTokens  int64    `json:"cache_read_tokens"`
	CacheWriteTokens int64    `json:"cache_write_tokens"`
	DurationMS       int64    `json:"duration_ms"`
	NumTurns         int      `json:"num_turns"`
}

// runReport: the whole run of a ticket, from the claim to this hand-back
// (agent-runner.md, Run telemetry).
type runReport struct {
	StartedAt  time.Time `json:"started_at"`
	DurationMS int64     `json:"duration_ms"`
	Attempts   int       `json:"attempts"`
	Outcome    string    `json:"outcome"` // done, or the release reason
	Model      string    `json:"model,omitempty"`
	CostUSD    *float64  `json:"cost_usd,omitempty"`
}

// newRunReport sums up used: the last model named, and the known cost (left
// out when no attempt had a price, never $0).
func newRunReport(started time.Time, used []runUsage, outcome string) *runReport {
	r := &runReport{StartedAt: started.UTC(), DurationMS: time.Since(started).Milliseconds(), Attempts: len(used), Outcome: outcome}
	for _, u := range used {
		if u.Model != "" {
			r.Model = u.Model
		}
		if u.CostUSD != nil {
			if r.CostUSD == nil {
				r.CostUSD = new(float64)
			}
			*r.CostUSD += *u.CostUSD
		}
	}
	return r
}

// String: the log line, e.g. "$0.42, 120k in / 8k out (95k cached), 14 turns, 6m0s".
func (u runUsage) String() string {
	var p []string
	switch u.Kind {
	case "not_metered":
		p = append(p, "not metered")
	case "cost":
		p = append(p, fmt.Sprintf("$%.2f", *u.CostUSD))
	}
	if u.Kind != "not_metered" {
		t := fmt.Sprintf("%s in / %s out", kilo(u.InputTokens), kilo(u.OutputTokens))
		if c := u.CacheReadTokens + u.CacheWriteTokens; c > 0 {
			t += fmt.Sprintf(" (%s cached)", kilo(c))
		}
		p = append(p, t)
	}
	if u.NumTurns > 0 {
		p = append(p, fmt.Sprintf("%d turns", u.NumTurns))
	}
	return strings.Join(append(p, (time.Duration(u.DurationMS)*time.Millisecond).Round(time.Second).String()), ", ")
}

func kilo(n int64) string {
	if n < 1000 {
		return fmt.Sprint(n)
	}
	return fmt.Sprintf("%dk", (n+500)/1000)
}

// limits: --mem / --cpu per agent run, as systemd takes them ("" or "0" = no
// limit). scoped: set by probe, when systemd-run can start a user scope.
type limits struct {
	mem, cpu string
	scoped   bool
}

var (
	memRe  = regexp.MustCompile(`^(0|[0-9]+[KMGT])$`)
	cpuRe  = regexp.MustCompile(`^(0|[0-9]+%)$`)
	unitRe = regexp.MustCompile(`[^A-Za-z0-9]+`)
)

const (
	defaultMem = "4G"
	defaultCPU = "200%"
)

func (l limits) validate() error {
	if !memRe.MatchString(l.mem) {
		return fmt.Errorf("--mem %q: want a size such as 512M or 4G, or 0", l.mem)
	}
	if !cpuRe.MatchString(l.cpu) {
		return fmt.Errorf("--cpu %q: want a percentage such as 200%%, or 0", l.cpu)
	}
	return nil
}

func (l limits) on() bool { return (l.mem != "" && l.mem != "0") || (l.cpu != "" && l.cpu != "0") }

// probe turns the scope on when systemd can run one, else logs once why the
// limits are off. ponytail: Linux only; macOS has no cgroups (launchd or
// taskpolicy limits are not built), so agents run unconstrained there.
func (l *limits) probe(ctx context.Context) {
	if !l.on() {
		return
	}
	err := errors.New("only Linux with systemd is supported (not " + runtime.GOOS + ")")
	if runtime.GOOS == "linux" {
		if _, err = exec.LookPath("systemd-run"); err == nil {
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if out, e := exec.CommandContext(pctx, "systemd-run", "--user", "--scope", "--quiet", "--collect", "true").CombinedOutput(); e != nil {
				err = fmt.Errorf("systemd-run --user failed: %w: %s", e, strings.TrimSpace(string(out)))
			}
		}
	}
	if l.scoped = err == nil; err != nil {
		log.Printf("resource limits off: %v; agents run unconstrained (--mem/--cpu ignored)", err)
	}
}

// agentRun: what runAgent needs besides the prompt.
type agentRun struct {
	env  []string // --env names
	lim  limits
	unit string // systemd scope name, unique per run
}

func (o runOpts) agentRun(key string, attempt int) agentRun {
	return agentRun{env: o.env, lim: o.lim, unit: fmt.Sprintf("osf-%s-%d-%d", strings.Trim(unitRe.ReplaceAllString(key, "-"), "-"), os.Getpid(), attempt)}
}

// agentCmd builds the agent's command: under a systemd user scope with the
// memory and CPU caps when limits are on and usable, plain otherwise. Either
// way the agent leads its own process group, and stopping it kills the group
// (and the scope), so tests and builds it started don't outlive it.
func agentCmd(ctx context.Context, lim limits, unit, name string, args ...string) *exec.Cmd {
	scoped := lim.scoped && lim.on()
	if scoped {
		pre := []string{"--user", "--scope", "--quiet", "--collect", "--unit=" + unit}
		if lim.mem != "" && lim.mem != "0" {
			pre = append(pre, "-p", "MemoryMax="+lim.mem)
		}
		if lim.cpu != "" && lim.cpu != "0" {
			pre = append(pre, "-p", "CPUQuota="+lim.cpu)
		}
		args = append(append(pre, "--", name), args...)
		name = "systemd-run"
	}
	// The CLI runs the developer's own agent command on purpose: name is the
	// validated --agent choice (or systemd-run wrapping it), never board data.
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, name, args...)
	killGroup(cmd, unit, scoped)
	return cmd
}

// runAgent runs the selected agent CLI in dir and returns the JSON object of
// its final answer, and what the run used (also on an error).
func runAgent(ctx context.Context, agent, dir, role, model, prompt string, ar agentRun, logw io.Writer) (map[string]any, runUsage, error) {
	start := time.Now()
	var res map[string]any
	var u runUsage
	var err error
	switch agent {
	case "claude":
		res, u, err = runClaude(ctx, dir, role, model, prompt, ar, logw)
	case "opencode":
		res, u, err = runOpencode(ctx, dir, role, model, prompt, ar, logw)
	default:
		err = fmt.Errorf("unknown agent %q", agent)
	}
	u.Agent = agent
	if u.Model == "" {
		u.Model = model
	}
	if u.Kind == "" {
		u.Kind = "not_metered"
	}
	if u.DurationMS == 0 { // the agent didn't say: measured here
		u.DurationMS = time.Since(start).Milliseconds()
	}
	return res, u, err
}

// runClaude runs `claude -p` in dir, streams its transcript to logw and
// returns the JSON object of its final answer.
func runClaude(ctx context.Context, dir, role, model, prompt string, ar agentRun, logw io.Writer) (map[string]any, runUsage, error) {
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "dontAsk", "--strict-mcp-config",
		"--setting-sources", "project,local"}
	if model != "" {
		args = append(args, "--model", model)
	}
	args = append(args, claudeArgs[role]...)
	cmd := agentCmd(ctx, ar.lim, ar.unit, "claude", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt) // not an argument: a flag list must not swallow it
	cmd.Stderr = logw
	cmd.WaitDelay = 10 * time.Second
	cmd.Env = agentEnv("claude", ar.env)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, runUsage{}, err
	}
	if err := cmd.Start(); err != nil {
		return nil, runUsage{}, err
	}
	final, failed, u := readClaude(out, logw)
	err = cmd.Wait()
	if failed && final != "" { // its own reason (usage limit, auth) beats "exit status 1"
		return nil, u, fmt.Errorf("claude: %s", final)
	}
	if err != nil {
		return nil, u, fmt.Errorf("claude: %w", err)
	}
	if failed {
		return nil, u, errors.New("claude: failed without a reason")
	}
	res, err := resultJSON(final)
	return res, u, err
}

// readClaude reads claude's stream-json to its end, copying it to logw: the
// final answer, and the usage of the result event (kind "" if there was none).
func readClaude(out io.Reader, logw io.Writer) (final string, failed bool, u runUsage) {
	keySource := ""
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		logw.Write(append(sc.Bytes(), '\n'))
		var ev struct {
			Type         string   `json:"type"`
			Subtype      string   `json:"subtype"`
			Model        string   `json:"model"`
			APIKeySource string   `json:"apiKeySource"`
			IsError      bool     `json:"is_error"`
			Result       string   `json:"result"`
			CostUSD      *float64 `json:"total_cost_usd"`
			DurationMS   int64    `json:"duration_ms"`
			NumTurns     int      `json:"num_turns"`
			Usage        struct {
				Input      int64 `json:"input_tokens"`
				Output     int64 `json:"output_tokens"`
				CacheRead  int64 `json:"cache_read_input_tokens"`
				CacheWrite int64 `json:"cache_creation_input_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch {
		case ev.Type == "system" && ev.Subtype == "init":
			u.Model, keySource = ev.Model, ev.APIKeySource
		case ev.Type == "result":
			final, failed = ev.Result, ev.IsError
			u.Kind, u.CostUSD = "tokens", nil
			if keySource != "" && keySource != "none" && ev.CostUSD != nil { // an API key: real spend
				u.Kind, u.CostUSD = "cost", ev.CostUSD
			}
			u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens = ev.Usage.Input, ev.Usage.Output, ev.Usage.CacheRead, ev.Usage.CacheWrite
			u.DurationMS, u.NumTurns = ev.DurationMS, ev.NumTurns
		}
	}
	return final, failed, u
}

// resultJSON: the JSON object in the agent's final answer (it may wrap it
// in a code fence or a sentence).
func resultJSON(s string) (map[string]any, error) {
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	var res map[string]any
	if i < 0 || j < i || json.Unmarshal([]byte(s[i:j+1]), &res) != nil {
		return nil, fmt.Errorf("final answer is not a JSON object: %.200q", s)
	}
	return res, nil
}

type ocRule struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

// opencodeConfig: the same unattended policy as claudeArgs, expressed as an
// OpenCode overlay. OPENCODE_CONFIG_PROJECT_DISABLE keeps a repository's
// opencode.json/agents out, and policies hard-deny MCP, plugins, skills and
// anything outside the role's allow list (saved approvals included). Project
// Bash allows from .claude/settings.json are carried over for tests/linters.
func opencodeConfig(role, dir string) ([]byte, error) {
	allowed := []ocRule{
		{"read", "*", "allow"},
		{"glob", "*", "allow"},
		{"grep", "*", "allow"},
		{"shell", "git log *", "allow"},
		{"shell", "git show *", "allow"},
	}
	if role == "code" {
		allowed = append(allowed,
			ocRule{"edit", "*", "allow"},
			ocRule{"shell", "git add *", "allow"},
			ocRule{"shell", "git commit *", "allow"},
			ocRule{"shell", "git status *", "allow"},
			ocRule{"shell", "git diff *", "allow"},
		)
	}
	for _, p := range projectShellAllows(dir) {
		allowed = append(allowed, ocRule{"shell", p, "allow"})
	}
	permissions := append([]ocRule{{"*", "*", "deny"}}, allowed...)
	policies := []ocRule{
		{"mcp.use", "*", "deny"},
		{"plugin.use", "*", "deny"},
		{"skill.use", "*", "deny"},
		{"tool.use", "*", "deny"},
	}
	for _, r := range allowed {
		policies = append(policies, ocRule{"tool.use", r.Action + ":" + r.Resource, "allow"})
	}
	cfg := struct {
		Update      string   `json:"update"`
		Policies    []ocRule `json:"policies"`
		Permissions []ocRule `json:"permissions"`
		Agents      map[string]struct {
			Mode string `json:"mode"`
		} `json:"agents"`
	}{
		Update:      "disable",
		Policies:    policies,
		Permissions: permissions,
		Agents: map[string]struct {
			Mode string `json:"mode"`
		}{"osf-" + role: {Mode: "primary"}},
	}
	return json.Marshal(cfg)
}

// projectShellAllows: Bash(...) allow entries from the worktree's committed
// Claude project settings, translated to OpenCode shell patterns.
func projectShellAllows(dir string) []string {
	var out []string
	for _, name := range []string{".claude/settings.json", ".claude/settings.local.json"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var st struct {
			Permissions struct {
				Allow []string `json:"allow"`
			} `json:"permissions"`
		}
		if json.Unmarshal(b, &st) != nil {
			continue
		}
		for _, a := range st.Permissions.Allow {
			if !strings.HasPrefix(a, "Bash(") || !strings.HasSuffix(a, ")") {
				continue
			}
			p := strings.TrimSpace(a[len("Bash(") : len(a)-1])
			if p == "" {
				continue
			}
			if strings.HasSuffix(p, ":*") {
				p = strings.TrimSuffix(p, ":*") + " *"
			}
			out = append(out, p)
		}
	}
	return out
}

// runOpencode runs `opencode run` in dir with an isolated overlay config,
// streams its NDJSON events to logw and returns the final answer's JSON.
func runOpencode(ctx context.Context, dir, role, model, prompt string, ar agentRun, logw io.Writer) (map[string]any, runUsage, error) {
	cfg, err := opencodeConfig(role, dir)
	if err != nil {
		return nil, runUsage{}, err
	}
	f, err := os.CreateTemp("", "osf-opencode-*.json")
	if err != nil {
		return nil, runUsage{}, err
	}
	path := f.Name()
	defer os.Remove(path)
	if _, err := f.Write(cfg); err != nil {
		f.Close()
		return nil, runUsage{}, err
	}
	if err := f.Close(); err != nil {
		return nil, runUsage{}, err
	}
	args := []string{"--standalone", "run", "--format", "json", "--archived", "--agent", "osf-" + role}
	if model != "" {
		args = append(args, "--model", model)
	}
	cmd := agentCmd(ctx, ar.lim, ar.unit, "opencode", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Stderr = logw
	cmd.WaitDelay = 10 * time.Second
	cmd.Env = agentEnv("opencode", ar.env, "OPENCODE_CONFIG="+path, "OPENCODE_CONFIG_PROJECT_DISABLE=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, runUsage{}, err
	}
	if err := cmd.Start(); err != nil {
		return nil, runUsage{}, err
	}
	var u runUsage // tokens only: opencode's cost is its own price table, not spend
	var final strings.Builder
	var errMsg string
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		logw.Write(append(sc.Bytes(), '\n'))
		var ev struct {
			Type  string `json:"type"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Part struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Tokens *struct {
					Input  int64 `json:"input"`
					Output int64 `json:"output"`
					Cache  struct {
						Read  int64 `json:"read"`
						Write int64 `json:"write"`
					} `json:"cache"`
				} `json:"tokens"`
			} `json:"part"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "step_start":
			final.Reset()
		case "step_finish":
			if t := ev.Part.Tokens; t != nil {
				u.Kind = "tokens"
				u.InputTokens += t.Input
				u.OutputTokens += t.Output
				u.CacheReadTokens += t.Cache.Read
				u.CacheWriteTokens += t.Cache.Write
				u.NumTurns++
			}
		case "text":
			if ev.Part.Type == "text" {
				final.WriteString(ev.Part.Text)
			}
		case "error":
			errMsg = "unknown error"
			if ev.Error != nil && ev.Error.Message != "" {
				errMsg = ev.Error.Message
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		if errMsg != "" {
			return nil, u, fmt.Errorf("opencode: %s", errMsg)
		}
		return nil, u, fmt.Errorf("opencode: %w", err)
	}
	if errMsg != "" {
		return nil, u, fmt.Errorf("opencode: %s", errMsg)
	}
	res, err := resultJSON(final.String())
	return res, u, err
}

// Agents read untrusted ticket and repo text, so they get an allowlisted
// environment, never the daemon's own (OSF_TOKEN, GH_TOKEN, cloud keys…).
var (
	baseEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LANGUAGE", "TERM", "COLORTERM", "TZ", "TMPDIR",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
		"GOPATH", "GOCACHE", "GOMODCACHE", "GOFLAGS", "GOTOOLCHAIN", "GOPROXY", "GOPRIVATE", "GONOSUMDB", "CGO_ENABLED",
		"NODE_OPTIONS", "NPM_CONFIG_CACHE", "SSL_CERT_FILE", "SSL_CERT_DIR",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"}
	opencodeEnv = []string{"OPENAI_API_KEY", "OPENROUTER_API_KEY", "GEMINI_API_KEY", "GOOGLE_GENERATIVE_AI_API_KEY",
		"GROQ_API_KEY", "MISTRAL_API_KEY", "DEEPSEEK_API_KEY", "XAI_API_KEY", "ANTHROPIC_API_KEY"}
	vertexEnv = []string{"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CLOUD_PROJECT", "CLOUD_ML_REGION"}
)

// envDenied: never reaches an agent, whatever allows it (prefix rules, --env).
func envDenied(name string) bool {
	return strings.HasPrefix(name, "OSF_") || strings.HasPrefix(name, "GH_") || strings.HasPrefix(name, "GITHUB_")
}

// agentEnv: the daemon's environment cut down to the allowlist for agent
// ("claude" or "opencode") plus the extra names (--env), then kv set on top.
func agentEnv(agent string, extra []string, kv ...string) []string {
	names := append(slices.Clone(baseEnv), extra...)
	prefixes := []string{"LC_"}
	switch agent {
	case "claude":
		prefixes = append(prefixes, "ANTHROPIC_", "CLAUDE_")
		if os.Getenv("CLAUDE_CODE_USE_BEDROCK") != "" {
			prefixes = append(prefixes, "AWS_")
		}
		if os.Getenv("CLAUDE_CODE_USE_VERTEX") != "" {
			names = append(names, vertexEnv...)
		}
	case "opencode":
		prefixes = append(prefixes, "OPENCODE_")
		names = append(names, opencodeEnv...)
	}
	var env []string
	for _, s := range os.Environ() {
		k, _, _ := strings.Cut(s, "=")
		if envDenied(k) {
			continue
		}
		if slices.Contains(names, k) || slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(k, p) }) {
			env = append(env, s)
		}
	}
	return withEnv(env, kv...)
}

func withEnv(env []string, kv ...string) []string {
	set := map[string]bool{}
	for _, s := range kv {
		k, _, _ := strings.Cut(s, "=")
		set[k] = true
	}
	out := make([]string, 0, len(env)+len(kv))
	for _, s := range env {
		k, _, _ := strings.Cut(s, "=")
		if !set[k] {
			out = append(out, s)
		}
	}
	return append(out, kv...)
}
