// Command osf runs next to a coding agent on a developer's machine
// (docs/architecture/pipeline.md step 4): it claims tickets from the factory,
// checks out their branch, keeps the lease alive and hands them back.
// `osf mcp` serves the same over MCP stdio, so Claude Code drives it itself.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const usage = `osf: claim and work factory tickets

  osf login --url https://<domain>/api/factory [--no-browser]   approve this machine in the browser
  osf login --url https://<domain>/api/factory --token osf_…    or paste a token (CI, headless)
  osf next [--role code|refine] [--no-git] [--ignore-main-red]
                                             claim a ticket, write .osf/task.md, check out its branch
  osf heartbeat [--note "running tests"]     keep the claim alive (runs until Ctrl-C); --note: report progress once and exit
  osf done --summary "…" [--pr-url URL] [--no-push] [--check "npm test: pass"]…
  osf done --refine refinement.json          hand back a refinement
  osf release --reason needs_info|blocked|failed [--note "…"]
  osf comment "markdown"                     comment on the claimed ticket
  osf file --title "…" [--description "…"]   file a follow-up ticket
  osf attachment <path>                      download a file attached to the claimed ticket into .osf/attachments/
  osf mcp                                    MCP server on stdio (claude mcp add osf -- osf mcp)
  osf run [--agent claude|opencode] [--slots 3] [--poll 30s] [--timeout 45m] [--retries 1] [--max N] [--model-code M] [--model-refine M] [--repo DIR]… [--env NAME]… [--mem 4G] [--cpu 200%] [--no-notify]
                                             daemon: claim refine + code tickets by rank, one worktree
                                             and headless agent each (claude -p or opencode run), push + PR + hand back itself;
                                             a desktop notification (notify-send) per outcome unless --no-notify
                                             --repo: another project repo's checkout; its GitHub-issue tasks run there
                                             --mem/--cpu: per agent run, a systemd scope's MemoryMax/CPUQuota (0 = none; Linux with systemd only)
                                             --env: pass one daemon env var (by name) to agents; they get an allowlist otherwise
  osf pause                                  osf run in this repo claims nothing new; held tickets keep running
  osf resume                                 osf run claims again

Env OSF_URL / OSF_TOKEN override the saved login. OSF_RUNTIME, OSF_MODEL and
OSF_HOST describe this agent to the team (default runtime "osf cli", host = hostname).
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "osf:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	if cmd == "login" {
		url := fs.String("url", "", "factory API base, https://<domain>/api/factory")
		token := fs.String("token", "", "agent token (osf_…); omit to approve in the browser")
		noBrowser := fs.Bool("no-browser", false, "print the approval link, don't open a browser")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if !strings.HasPrefix(*url, "https://") && !strings.HasPrefix(*url, "http://localhost") {
			return errors.New("--url must be https (the token is sent with every call)")
		}
		if *token != "" && !strings.HasPrefix(*token, "osf_") {
			return errors.New("--token must be an osf_ agent token")
		}
		repo := originRepo(ctx, "") // in a checkout: this login is that repo's (ADR-Q07)
		if *token == "" {
			open := openBrowser
			if *noBrowser {
				open = nil
			}
			res, err := deviceLogin(ctx, *url, repo, os.Stdout, open)
			if err != nil {
				return err
			}
			*token = res.Token
			fmt.Printf("approved: this machine works %s (%s)\n", res.Project.Name, res.Project.Key)
		}
		p, err := saveConfig(repo, config{URL: *url, Token: *token})
		if err == nil && repo != "" {
			fmt.Printf("saved to %s for %s (other checkouts keep their own login)\n", p, repo)
		} else if err == nil {
			fmt.Println("saved to", p, "as the default login")
		}
		return err
	}
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		fmt.Print(usage)
		return nil
	}
	if cmd == "pause" || cmd == "resume" { // local flag, no login needed
		if err := fs.Parse(args); err != nil {
			return err
		}
		return setPaused(ctx, cmd == "pause")
	}
	cfg, err := loadConfig(originRepo(ctx, ""))
	if cmd == "mcp" && err != nil {
		// stay up so the agent can tell the person what to do (it has no terminal for a login)
		return serveMCP(ctx, nil, err, mcpLogin(ctx), os.Stdin, os.Stdout)
	}
	if err != nil {
		return err
	}
	c := newClient(cfg)
	switch cmd {
	case "next":
		role := fs.String("role", "code", "code or refine")
		noGit := fs.Bool("no-git", false, "don't check out the branch")
		ignoreRed := fs.Bool("ignore-main-red", false, "claim even while the default branch's CI is red (your call; recorded on the ticket)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		q := url.Values{"role": {*role}}
		if *ignoreRed {
			q.Set("main_gate", "off")
		}
		cl, err := c.claimQuery(ctx, q, clientInfo(""))
		var red mainRedErr
		if errors.As(err, &red) {
			fmt.Printf("paused: %v (only tickets tagged fixes-main are handed out; --ignore-main-red claims anyway)\n", red)
			return nil
		} else if errors.Is(err, errNothing) {
			fmt.Printf("nothing ready for %s%s\n", *role, whyNothing(err))
			return nil
		} else if err != nil {
			return err
		}
		if cl.Role == "code" && !*noGit {
			if err := checkout(ctx, cl.Branch); err != nil {
				saveTask(cl) // still held: release or heartbeat it from here
				return fmt.Errorf("claimed %s but couldn't check out %s: %w", cl.Task.Key, cl.Branch, err)
			}
			cl.Base = mergeBase(ctx, "", prBase(ctx, "", cl))
		}
		if err := saveTask(cl); err != nil {
			return err
		}
		fmt.Printf("claimed %s (%s), lease until %s\nbrief: .osf/task.md · keep it alive: osf heartbeat\n", cl.Task.Key, cl.Role, cl.LeaseUntil)
		return nil
	case "heartbeat":
		note := fs.String("note", "", "progress note: what you're doing now (sends once and exits)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		cl, err := loadTask()
		if err != nil {
			return err
		}
		if *note != "" {
			return c.heartbeat(ctx, cl, *note, nil)
		}
		return keepAlive(ctx, c, cl, func(err error) { fmt.Fprintln(os.Stderr, "osf: heartbeat:", err) })
	case "done":
		summary := fs.String("summary", "", "what was done (code) — required unless --refine")
		prURL := fs.String("pr-url", "", "PR link; default: push and `gh pr create`")
		noPush := fs.Bool("no-push", false, "don't push or open a PR")
		refineFile := fs.String("refine", "", "JSON file with the refinement")
		var checks multi
		fs.Var(&checks, "check", `a check you ran and its result, e.g. "go test ./...: pass" (repeatable)`)
		if err := fs.Parse(args); err != nil {
			return err
		}
		cl, err := loadTask()
		if err != nil {
			return err
		}
		body := map[string]any{}
		if *refineFile != "" {
			b, err := os.ReadFile(*refineFile)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(b, &body); err != nil {
				return fmt.Errorf("%s: %w", *refineFile, err)
			}
		} else {
			if strings.TrimSpace(*summary) == "" {
				return errors.New("--summary is required")
			}
			body["summary"] = *summary
			if cl.Role == "code" {
				body["branch"] = cl.Branch
				if touched := changedFiles(ctx, "", cl.Base); len(touched) > 0 {
					body["touched"] = touched
				}
				if commits := commitsSince(ctx, "", cl.Base); len(commits) > 0 {
					body["commits"] = commits
				}
				if len(checks) > 0 {
					body["checks"] = []string(checks)
				}
				if *prURL == "" && !*noPush {
					if *prURL, err = pushAndOpenPR(ctx, "", cl, "", branchName(prBase(ctx, "", cl))); err != nil {
						return err
					}
				}
				if *prURL != "" {
					body["pr_url"] = *prURL
				}
			}
		}
		if err := c.complete(ctx, cl, body); err != nil {
			return err
		}
		clearTask()
		fmt.Println("handed back", cl.Task.Key)
		return nil
	case "release":
		reason := fs.String("reason", "", "needs_info, blocked or failed")
		note := fs.String("note", "", "why, or the question to ask")
		blockers := fs.String("blockers", "", "with blocked: keys of the tickets it waits on, e.g. OSF-9,OSF-10")
		if err := fs.Parse(args); err != nil {
			return err
		}
		cl, err := loadTask()
		if err != nil {
			return err
		}
		var keys []string
		for _, k := range strings.Split(*blockers, ",") {
			if k = strings.TrimSpace(k); k != "" {
				keys = append(keys, k)
			}
		}
		if err := c.release(ctx, cl, *reason, *note, keys, nil, nil); err != nil {
			return err
		}
		clearTask()
		fmt.Println("released", cl.Task.Key)
		return nil
	case "comment":
		if len(args) != 1 {
			return errors.New(`usage: osf comment "markdown"`)
		}
		cl, err := loadTask()
		if err != nil {
			return err
		}
		if err := c.comment(ctx, cl, args[0]); err != nil {
			return err
		}
		fmt.Println("commented on", cl.Task.Key)
		return nil
	case "file":
		title := fs.String("title", "", "ticket title")
		desc := fs.String("description", "", "ticket description")
		if err := fs.Parse(args); err != nil {
			return err
		}
		from := ""
		if cl, err := loadTask(); err == nil {
			from = cl.Task.ID
		}
		key, err := c.file(ctx, *title, *desc, from, nil)
		if err == nil {
			fmt.Println("filed", key)
		}
		return err
	case "attachment":
		if len(args) != 1 {
			return errors.New("usage: osf attachment <path>")
		}
		cl, err := loadTask()
		if err != nil {
			return err
		}
		dst, err := c.saveAttachment(ctx, cl, args[0])
		if err == nil {
			fmt.Println(dst)
		}
		return err
	case "mcp":
		return serveMCP(ctx, c, nil, mcpLogin(ctx), os.Stdin, os.Stdout)
	case "run":
		o := runOpts{model: map[string]string{}}
		fs.IntVar(&o.slots, "slots", 3, "tickets worked at once")
		fs.DurationVar(&o.poll, "poll", 30*time.Second, "how often to look for work when the board is empty")
		fs.DurationVar(&o.timeout, "timeout", 45*time.Minute, "per agent run; the agent is stopped and the ticket released after it")
		fs.IntVar(&o.retries, "retries", 1, "extra agent runs after a failed one, before the ticket is released")
		fs.IntVar(&o.max, "max", 0, "stop after starting this many tickets (0 = keep going)")
		fs.BoolVar(&o.noNotify, "no-notify", false, "no desktop notification when a ticket is done or released")
		fs.StringVar(&o.agent, "agent", "claude", "agent CLI that works tickets: claude or opencode")
		code := fs.String("model-code", "", "model for coding (Claude model, or OpenCode provider/model; default: agent's)")
		refine := fs.String("model-refine", "", "model for refining (Claude model, or OpenCode provider/model; default: agent's)")
		fs.Var((*multi)(&o.repos), "repo", "another project repo's checkout: its GitHub-issue tasks run there (repeatable)")
		fs.StringVar(&o.lim.mem, "mem", defaultMem, "memory cap per agent run (systemd MemoryMax: 512M, 4G, 0 = none); Linux with systemd only")
		fs.StringVar(&o.lim.cpu, "cpu", defaultCPU, "CPU cap per agent run (systemd CPUQuota: 100% = one core, 0 = none); Linux with systemd only")
		fs.Var((*multi)(&o.env), "env", "daemon env var NAME passed through to agents, e.g. DATABASE_URL for tests (repeatable; OSF_*, GH_*, GITHUB_* refused)")
		if err := fs.Parse(args); err != nil {
			return err
		}
		if err := o.lim.validate(); err != nil {
			return err
		}
		o.env = slices.DeleteFunc(o.env, func(n string) bool {
			if envDenied(n) {
				log.Printf("osf run: --env %s refused: never passed to agents", n)
			}
			return envDenied(n)
		})
		if o.slots < 1 || o.poll <= 0 || o.timeout <= 0 || o.retries < 0 || o.max < 0 {
			return errors.New("--slots, --poll and --timeout must be positive, --retries and --max not negative")
		}
		switch o.agent {
		case "claude":
			if _, err := exec.LookPath("claude"); err != nil {
				return errors.New("osf run --agent claude needs Claude Code (`claude`) on PATH")
			}
		case "opencode":
			if _, err := exec.LookPath("opencode"); err != nil {
				return errors.New("osf run --agent opencode needs OpenCode (`opencode`) on PATH")
			}
		default:
			return fmt.Errorf("unknown --agent %q (want claude or opencode)", o.agent)
		}
		o.model["code"], o.model["refine"] = *code, *refine
		return runDaemon(ctx, c, o)
	}
	return fmt.Errorf("unknown command %q\n\n%s", cmd, usage)
}

// keepAlive heartbeats until ctx ends or the claim is gone (410). Network
// errors are reported and retried: the lease outlives a few misses.
func keepAlive(ctx context.Context, c *client, cl claim, report func(error)) error {
	return keepAliveWith(ctx, c, cl, report, nil)
}

// keepAliveWith is keepAlive whose heartbeats carry state's worktree report
// (osf run; state nil or returning nil: none).
func keepAliveWith(ctx context.Context, c *client, cl claim, report func(error), state func(context.Context) *worktreeReport) error {
	every := time.Duration(max(cl.HeartbeatSecs, 30)) * time.Second
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		var wt *worktreeReport
		if state != nil {
			wt = state(ctx)
		}
		err := c.heartbeat(ctx, cl, "", wt)
		if isStatus(err, 410) {
			return fmt.Errorf("lost %s: %w", cl.Task.Key, err)
		} else if err != nil && ctx.Err() == nil {
			report(err)
		}
	}
}

// ---------- .osf/ in the working directory ----------

func taskFile(name string) string { return filepath.Join(".osf", name) }

func saveTask(cl claim) error {
	if err := os.MkdirAll(".osf", 0o755); err != nil {
		return err
	}
	// keep .osf/ out of commits without touching the repo's .gitignore
	os.WriteFile(taskFile(".gitignore"), []byte("*\n"), 0o644)
	b, _ := json.MarshalIndent(cl, "", "  ")
	if err := os.WriteFile(taskFile("task.json"), b, 0o644); err != nil {
		return err
	}
	return os.WriteFile(taskFile("task.md"), []byte(brief(cl)), 0o644)
}

// clearTask forgets the handed-back claim (task.md would be a stale brief).
func clearTask() {
	os.Remove(taskFile("task.json"))
	os.Remove(taskFile("task.md"))
}

func loadTask() (claim, error) {
	var cl claim
	b, err := os.ReadFile(taskFile("task.json"))
	if errors.Is(err, os.ErrNotExist) {
		return cl, errors.New("no claimed task here: run `osf next` in this directory first")
	} else if err != nil {
		return cl, err
	}
	return cl, json.Unmarshal(b, &cl)
}

// ---------- git / gh ----------

func git(ctx context.Context, args ...string) (string, error) { return gitIn(ctx, "", args...) }

// gitIn runs git in dir ("" = the working directory).
func gitIn(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out)), nil
}

// checkout switches to the claim's branch, creating it from HEAD if new.
// Refuses on a dirty tree rather than carrying someone's edits along.
func checkout(ctx context.Context, branch string) error {
	if st, err := git(ctx, "status", "--porcelain", "--untracked-files=no"); err != nil {
		return err
	} else if st != "" {
		return errors.New("working tree has uncommitted changes")
	}
	if _, err := git(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		_, err = git(ctx, "switch", branch)
		return err
	}
	_, err := git(ctx, "switch", "-c", branch)
	return err
}

// mergeBase: where the work starts, so `done` can list what it changed. A
// reused branch (feedback round) diffs from where it forked off ref (the PR
// base, see prBase), not from its own tip. "" if git can't tell.
func mergeBase(ctx context.Context, dir, ref string) string {
	if ref != "" {
		if b, err := gitIn(ctx, dir, "merge-base", "HEAD", ref); err == nil {
			return b
		}
	}
	b, _ := gitIn(ctx, dir, "rev-parse", "HEAD")
	return b
}

// prBase: the ref the claim's PR targets in dir's repo: origin/<branch> when
// the claim's repo_bases configures one for dir's origin (owner/name, any
// case), fetched first; else, or when that branch isn't on origin (warning
// logged), the default branch. "" if there is neither.
func prBase(ctx context.Context, dir string, cl claim) string {
	repo := originRepo(ctx, dir)
	for name, branch := range cl.RepoBases {
		if repo == "" || !strings.EqualFold(name, repo) || branch == "" {
			continue
		}
		if strings.HasPrefix(branch, "-") { // never an option to git
			log.Printf("%s: base branch %q is not a branch name, using the default branch", repo, branch)
			break
		}
		gitIn(ctx, dir, "fetch", "--quiet", "--no-write-fetch-head", "origin", "+refs/heads/"+branch+":refs/remotes/origin/"+branch)
		if refExists(ctx, dir, "refs/remotes/origin/"+branch) {
			return "origin/" + branch
		}
		log.Printf("%s: base branch %q is not on origin, using the default branch", repo, branch)
		break
	}
	return defaultBranch(ctx, dir)
}

// branchName: a remote-tracking ref's branch ("origin/x" → "x"); "" for
// origin/HEAD or none, where gh picks the repo's default branch itself.
func branchName(ref string) string {
	b := strings.TrimPrefix(ref, "origin/")
	if b == "HEAD" || b == ref {
		return ""
	}
	return b
}

// defaultBranch: the remote's default branch ref, "" if there is none.
func defaultBranch(ctx context.Context, dir string) string {
	for _, ref := range []string{"origin/HEAD", "origin/main", "origin/master"} {
		if _, err := gitIn(ctx, dir, "rev-parse", "--verify", "--quiet", ref); err == nil {
			return ref
		}
	}
	return ""
}

// commitsSince: SHAs on the branch since base, oldest first, capped at 50.
func commitsSince(ctx context.Context, dir, base string) []string {
	if base == "" {
		return nil
	}
	out, err := gitIn(ctx, dir, "rev-list", "--reverse", "--max-count=50", base+"..HEAD")
	if err != nil || out == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

// multi is a repeatable string flag.
type multi []string

func (m *multi) String() string     { return strings.Join(*m, ", ") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

// changedFiles: files changed since base, capped at the API's 500.
func changedFiles(ctx context.Context, dir, base string) []string {
	if base == "" {
		return nil
	}
	out, err := gitIn(ctx, dir, "diff", "--name-only", base+"..HEAD")
	if err != nil || out == "" {
		return nil
	}
	fs := strings.Split(out, "\n")
	return fs[:min(len(fs), 500)]
}

// pushAndOpenPR pushes the branch and opens a PR titled with the key (which
// links it to the task), or returns the existing PR's URL. lease ""
// pushes plainly; else "branch:sha" for --force-with-lease, after osf run
// rebased its own branch onto main. base: the branch the PR targets ("" =
// the repo's default branch).
func pushAndOpenPR(ctx context.Context, dir string, cl claim, lease, base string) (string, error) {
	push := []string{"push", "-u", "origin", cl.Branch}
	if lease != "" {
		push = []string{"push", "--force-with-lease=" + lease, "-u", "origin", cl.Branch}
	}
	if _, err := gitIn(ctx, dir, push...); err != nil {
		return "", err
	}
	if _, err := exec.LookPath("gh"); err != nil {
		fmt.Fprintln(os.Stderr, "osf: pushed; gh not installed, open the PR yourself (title must start with "+cl.Task.Key+")")
		return "", nil
	}
	view := exec.CommandContext(ctx, "gh", "pr", "view", cl.Branch, "--json", "url", "-q", ".url")
	view.Dir = dir
	if out, err := view.Output(); err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	cmd := exec.CommandContext(ctx, "gh", prCreateArgs(cl, base)...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("gh pr create: %w\n%s", err, stderr.String())
	}
	return prURL(string(out)), nil
}

// prCreateArgs: gh's arguments to open the claim's PR against base ("" =
// gh's default, the repo's default branch).
func prCreateArgs(cl claim, base string) []string {
	body := cl.PRBody
	if body == "" {
		body = "Closes " + cl.Task.Key + " (Oido Software Factory)."
	}
	args := []string{"pr", "create", "--head", cl.Branch}
	if base != "" {
		args = append(args, "--base", base)
	}
	return append(args, "--title", cl.Task.Key+" "+cl.Task.Title, "--body", body)
}

// prURL picks the PR link out of gh's output (it may print notices around
// it); "" if none, so complete still goes through without a link.
func prURL(out string) string {
	for _, f := range strings.Fields(out) {
		if strings.HasPrefix(f, "https://") && strings.Contains(f, "/pull/") {
			return f
		}
	}
	return ""
}

// mcpLogin: the login for the directory osf mcp runs in, read fresh each time.
func mcpLogin(ctx context.Context) func() (config, error) {
	return func() (config, error) { return loadConfig(originRepo(ctx, "")) }
}
