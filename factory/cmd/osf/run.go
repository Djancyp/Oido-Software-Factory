package main

// osf run: the board daemon (docs/architecture/agent-runner.md). It claims
// the best ready ticket of either role, gives each its own git worktree and a
// headless `claude -p`, keeps the lease alive, and does the hand-back itself:
// push, PR, complete or release. The agent only reads, edits and commits.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type runOpts struct {
	slots   int
	poll    time.Duration
	timeout time.Duration
	max     int               // claims to start, 0 = no limit
	model   map[string]string // per role, "" = claude's default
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
	root, err := git(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("osf run works inside the project's git repo: %w", err)
	}
	if err := os.Chdir(root); err != nil { // .osf/ paths below are relative to the repo root
		return err
	}
	for _, d := range []string{".osf/logs", ".osf/wt"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	os.WriteFile(taskFile(".gitignore"), []byte("*\n"), 0o644)
	log.Printf("osf run: %d slots, poll %s, timeout %s per ticket, Ctrl-C stops (held tickets are released)", o.slots, o.poll, o.timeout)

	sem := make(chan struct{}, o.slots)
	freed := make(chan struct{}, 1)
	var wg sync.WaitGroup
	defer wg.Wait()
	started := 0
	for {
		for (o.max == 0 || started < o.max) && len(sem) < cap(sem) && ctx.Err() == nil {
			if _, err := git(ctx, "fetch", "--quiet", "origin"); err != nil {
				log.Printf("fetch: %v", err) // work from what's here
			}
			cl, err := c.claim(ctx, "any", clientInfo("osf run (claude -p)"))
			if errors.Is(err, errNothing) {
				break
			} else if err != nil {
				log.Printf("claim: %v", err)
				break
			}
			started++
			sem <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				work(ctx, c, o, cl)
				<-sem
				select { // wake the loop; one pending wake is enough
				case freed <- struct{}{}:
				default:
				}
			}()
		}
		if o.max > 0 && started >= o.max {
			wg.Wait()
			log.Printf("osf run: %d tickets started, --max reached", started)
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-freed:
		case <-time.After(o.poll):
		}
	}
}

// work takes one claim to a hand-back. A worktree is removed once the
// ticket is handed back done, and kept for inspection otherwise.
func work(ctx context.Context, c *client, o runOpts, cl claim) {
	key := cl.Task.Key
	logf, err := os.OpenFile(filepath.Join(".osf/logs", key+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		release(c, cl, "failed", "osf run: "+err.Error())
		return
	}
	defer logf.Close()
	say := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		log.Printf("%s %s: %s", key, cl.Role, msg)
		fmt.Fprintf(logf, "%s osf: %s\n", time.Now().Format(time.RFC3339), msg)
	}
	say("claimed %q, log .osf/logs/%s.log", cl.Task.Title, key)

	// the daemon holds the lease; a lost claim (410) stops the agent
	agentCtx, stopAgent := context.WithTimeout(ctx, o.timeout)
	defer stopAgent()
	var lost error
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		if err := keepAlive(agentCtx, c, cl, func(err error) { say("heartbeat: %v", err) }); err != nil {
			lost = err
			stopAgent()
		}
	}()
	defer func() { stopAgent(); <-hbDone }()

	wt, base, err := worktree(ctx, cl)
	if err != nil {
		say("worktree: %v", err)
		release(c, cl, "failed", "osf run couldn't make a worktree: "+err.Error())
		return
	}
	fetch := "not downloaded"
	if paths := downloadAttachments(ctx, c, cl, say); len(paths) > 0 {
		fetch = "downloaded to " + strings.Join(paths, ", ")
	}
	res, err := runClaude(agentCtx, wt, cl.Role, o.model[cl.Role], runPrompt(cl, fetch), logf)
	stopAgent()
	<-hbDone // heartbeat stopped: lost is settled
	switch {
	case lost != nil:
		say("%v; worktree kept: %s", lost, wt)
		return
	case ctx.Err() != nil:
		say("stopped; worktree kept: %s", wt)
		release(c, cl, "failed", "osf run was stopped")
		return
	case errors.Is(agentCtx.Err(), context.DeadlineExceeded):
		say("timed out after %s; worktree kept: %s", o.timeout, wt)
		release(c, cl, "failed", fmt.Sprintf("agent timed out after %s", o.timeout))
		return
	case err != nil:
		say("agent: %v; worktree kept: %s", err, wt)
		release(c, cl, "failed", "agent: "+oneLine(err.Error()))
		return
	}
	if reason, _ := res["release"].(string); reason != "" {
		note, _ := res["note"].(string)
		say("agent gives it back (%s): %s; worktree kept: %s", reason, note, wt)
		release(c, cl, reason, note)
		return
	}
	// hand-back runs on its own clock: the agent's timeout is spent
	hctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if cl.Role == "code" {
		if res, err = codeHandBack(hctx, wt, base, cl, res); err != nil {
			say("%v; worktree kept: %s", err, wt)
			release(c, cl, "failed", oneLine(err.Error()))
			return
		}
	}
	if err := c.complete(hctx, cl.Task.ID, res); err != nil {
		say("complete: %v; worktree kept: %s", err, wt)
		release(c, cl, "failed", "hand-back rejected: "+oneLine(err.Error()))
		return
	}
	if url, _ := res["pr_url"].(string); url != "" {
		say("done: %s", url)
	} else {
		say("done")
	}
	if _, err := git(hctx, "worktree", "remove", wt); err != nil {
		say("worktree kept (%v)", err)
	}
}

// codeHandBack commits what the agent left uncommitted, pushes, opens the
// PR and builds the complete body. No changes = nothing to hand back.
func codeHandBack(ctx context.Context, wt, base string, cl claim, res map[string]any) (map[string]any, error) {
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
	commits := commitsSince(ctx, wt, base)
	if len(commits) == 0 {
		return nil, errors.New("the agent changed nothing")
	}
	cl.PRBody = summary + "\n\nCloses " + cl.Task.Key + " (Oido Software Factory, osf run)."
	url, err := pushAndOpenPR(ctx, wt, cl)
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

func release(c *client, cl claim, reason, note string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.release(ctx, cl.Task.ID, reason, note); err != nil && !isStatus(err, 410) {
		log.Printf("%s: release: %v", cl.Task.Key, err)
	}
}

// worktree: .osf/wt/{key}, on the claim's branch for code (reused if a
// failed run left it, so the work carries on; from origin when the PR came
// back with feedback), detached at the default branch for refine.
// base: where the work started, for the commit and touched lists.
func worktree(ctx context.Context, cl claim) (string, string, error) {
	wt, err := filepath.Abs(filepath.Join(".osf/wt", cl.Task.Key))
	if err != nil || !filepath.IsLocal(cl.Task.Key) {
		return "", "", fmt.Errorf("bad ticket key %q", cl.Task.Key)
	}
	def := defaultBranch(ctx, "")
	if def == "" {
		def = "HEAD"
	}
	if _, err := os.Stat(wt); err != nil {
		var args []string
		switch {
		case cl.Role != "code":
			args = []string{"--detach", wt, def}
		case refExists(ctx, "refs/heads/"+cl.Branch):
			args = []string{wt, cl.Branch}
		case refExists(ctx, "refs/remotes/origin/"+cl.Branch):
			args = []string{"-b", cl.Branch, wt, "origin/" + cl.Branch}
		default:
			args = []string{"-b", cl.Branch, wt, def}
		}
		if _, err := git(ctx, append([]string{"worktree", "add", "--quiet"}, args...)...); err != nil {
			return "", "", err
		}
	}
	return wt, mergeBase(ctx, wt), nil
}

func refExists(ctx context.Context, ref string) bool {
	_, err := git(ctx, "rev-parse", "--verify", "--quiet", ref)
	return err == nil
}

// downloadAttachments fetches the claim's files to .osf/attachments/{key}/
// and returns their absolute paths.
func downloadAttachments(ctx context.Context, c *client, cl claim, say func(string, ...any)) []string {
	var out []string
	for _, p := range cl.Attachments {
		dst, err := c.saveAttachment(ctx, cl, p)
		if err != nil {
			say("attachment %s: %v", p, err)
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
		"Don't push, open PRs or run osf: the runner does that from your final answer.\n")
	if cl.Role == "refine" {
		b.WriteString("You are REFINING this ticket, not implementing it. Read the code, change nothing. " +
			"Your final answer is ONLY this JSON object:\n" +
			"{\"summary\": spec of what to change and why, \"acceptance\": [done criteria], \"blast_radius\": \"low|medium|high\",\n" +
			" \"touches\": [repo-relative path prefixes], \"blockers\": [task keys that must finish first],\n" +
			" \"priority\": \"urgent|high|normal|low\" (optional), \"split\": [{\"title\", \"description\"}] (only if too big)}\n")
	} else {
		fmt.Fprintf(&b, "You are IMPLEMENTING this ticket in this git worktree, on branch `%s`. "+
			"Change files with the Read/Edit/Write tools; the runner commits whatever you leave uncommitted (commit yourself if you "+
			"want several commits, messages starting with %s). Then run the relevant tests and linters.\n"+
			"Shell commands run only if they match the allow list: one plain command per call, from the worktree root, "+
			"no `cd`, `&&`, `;` or pipes. For a subproject use `go -C factory test ./...` or `npm --prefix storefront run build`. "+
			"A denied command means that form isn't allowed, not that the shell is off: try the plain form once, "+
			"else skip that check and report it as \"<command>: not run (denied)\".\n"+
			"Your final answer is ONLY this JSON object:\n"+
			"{\"summary\": what changed and why (it becomes the PR description), \"checks\": [\"<command>: pass|fail\"]}\n", cl.Branch, cl.Task.Key)
	}
	b.WriteString("If you can't finish, answer instead {\"release\": \"needs_info|blocked|failed\", \"note\": why, or the question for a person}.\n\n")
	b.WriteString(ticketData(cl, fetch))
	return b.String()
}

// runClaude runs `claude -p` in dir, streams its transcript to logw and
// returns the JSON object of its final answer.
func runClaude(ctx context.Context, dir, role, model, prompt string, logw io.Writer) (map[string]any, error) {
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", "dontAsk", "--strict-mcp-config",
		"--setting-sources", "project,local"}
	if model != "" {
		args = append(args, "--model", model)
	}
	args = append(args, claudeArgs[role]...)
	cmd := exec.CommandContext(ctx, "claude", args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt) // not an argument: a flag list must not swallow it
	cmd.Stderr = logw
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var final string
	var failed bool
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		logw.Write(append(sc.Bytes(), '\n'))
		var ev struct {
			Type    string `json:"type"`
			IsError bool   `json:"is_error"`
			Result  string `json:"result"`
		}
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type == "result" {
			final, failed = ev.Result, ev.IsError
		}
	}
	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	if failed {
		return nil, fmt.Errorf("claude: %s", final)
	}
	return resultJSON(final)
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
