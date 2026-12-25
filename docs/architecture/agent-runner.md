# Agent runner (`osf run`)

Status: **Built** (2026-12-21). Code: `factory/cmd/osf/run.go`, test `TestRunDaemon`.
Pause and notify switch (OSF-26): **Built** (2026-12-21), test `TestRunDaemonPause`.

`osf next` / MCP make a developer pick each ticket by hand. `osf run` works the board unattended:
refine and code tickets, by rank, several at once, each in its own git worktree with a headless
`claude -p` (or `opencode run` with `--agent opencode`).

## Decisions

- **One rank, both roles.** `POST /agent/claim?role=any` hands out the first ready entry of
  `queue.Rank`'s single order (priority → due → unblocks → blast radius → board position), chosen
  under the project lock like any claim. The daemon never merges queues client-side.
- **The daemon holds the claim, the agent does the work.** osf heartbeats every lease, rebases the
  branch onto the freshly fetched default branch (a conflict aborts it and pushes as is), sends a
  synchronous heartbeat (a daemon that was offline past its lease gets 410 and pushes nothing: the
  claim is kept as lost, no PR, no release; the fresh lease then covers the push), pushes
  with `--force-with-lease` pinned to the last remote commit the branch holds, opens the PR, then
  completes or releases. The agent only reads, edits and commits, then answers
  with one JSON object. A crashed agent can't leave a claim half-handed-back.
- **A worktree per ticket**, `.osf/wt/{KEY}` (ignored via `.osf/.gitignore`):
  - code: on the claim's branch, reused if a failed run left it, from `origin/{branch}` for a
    feedback round, else from the remote's default branch;
  - refine: detached at the default branch, so the spec reads the code as merged, not your checkout.
  `git fetch origin` runs before each claim. Removed once handed back done, kept on failure.
  On start, `osf run` prunes git's worktree list and removes leftover worktrees of tickets the token
  doesn't hold (`GET /agent/claims`) that have no uncommitted or unpushed work; the others are kept
  and logged (`{KEY}: unpushed work, kept: <path>`). If the factory can't be asked, nothing is removed.
- **Several repos per daemon.** `osf run --repo ../other` (repeatable) adds checkouts of the
  project's other repos, each mapped by its `origin` remote's owner/name. A GitHub-issue task runs
  in its repo's checkout (`{checkout}/.osf/wt/{KEY}`; push and `gh pr create` from there); a board
  task, the logs and the pause flag stay in the checkout `osf run` started in (the primary). Every
  claim sends `?repos=` with the mapped repos, a single checkout too, so the factory never hands out
  an issue of a repo with no checkout here. A `--repo` that isn't a checkout or repeats a repo is
  logged and skipped; one the factory says isn't the project's is dropped at the first claim.
  Board tasks don't name a repo: in a multi-repo project they always go to the primary.
- **Parallelism** `--slots 3`. The server's overlap gate already holds a coding ticket whose
  `touches` overlap a held one, so slots don't collide in files. One token holds all leases.
- **Stops at the PR.** CI failures and review requests come back as feedback through the factory
  and the ticket is claimed again (same branch).
- **Permissions.** `claude -p --permission-mode dontAsk --strict-mcp-config --setting-sources
  project,local`: anything not allowed is denied, no MCP servers (the agent can't claim tickets
  itself), and no user settings, whose hooks may rewrite Bash commands so they stop matching the
  allow list. Rules match plain commands only (no `cd … &&`), so the prompt asks for
  `go -C factory …` / `npm --prefix storefront …`. Code may Read/Edit/Write and run
  `git add|commit|status|diff|log|show`; the daemon commits whatever is left. Refine is read-only. Both are denied `git push`, `gh` and
  `osf`. Project test and lint commands come from the repo's `.claude/settings.json` allow list
  (worktrees read the committed copy).
  `--agent opencode` runs `opencode run --standalone` with an isolated overlay config and
  `OPENCODE_CONFIG_PROJECT_DISABLE=1`; policies hard-deny MCP, plugins, skills and everything
  outside the same role allow list, and the project `.claude/settings.json` Bash allows are
  translated to OpenCode shell patterns.
- **Failure = release and move on.** A failed agent run (non-zero exit or unparsable answer) or a
  rejected hand-back (`codeHandBack` or `complete` error) is retried in the same worktree up to
  `--retries` times (default 1), keeping the claim and heartbeat. Each retry logs the attempt and
  previous error and appends that failure to the prompt. After the last attempt, the ticket is
  released as failed with that attempt's note. The agent's `{"release": "needs_info|blocked|failed",
  "note", "blockers"?}`, a lost lease (410), Ctrl-C and an agent timeout are not retried: the explicit
  release hands back with that reason, note and blockers (`blocked` needs the keys of the tickets it
  waits on; the factory then hands it out again once they are done; a `blocked` the factory refuses,
  400, is sent once more as `needs_info` with the factory's answer in the note, so the claim isn't
  held until its lease runs out), 410 stops the agent with nothing released, Ctrl-C releases
  every held ticket ("osf run was stopped"), and a timeout releases at once (a retry would spend
  another `--timeout`).
- **Environment.** Agents read untrusted ticket and repo text (prompt injection), and the `git
  push`/`gh`/`osf` deny rules don't stop `env` or `curl`. The daemon holds every credential an agent
  could misuse and the agent needs none: it never pushes or calls the factory. So `cmd.Env` is built
  from an allowlist, never `os.Environ()` (`agentEnv`, run.go). Both agents: `PATH HOME USER LOGNAME
  SHELL LANG LANGUAGE LC_* TERM COLORTERM TZ TMPDIR XDG_{CONFIG,DATA,CACHE,STATE}_HOME XDG_RUNTIME_DIR`,
  toolchain `GOPATH GOCACHE GOMODCACHE GOFLAGS GOTOOLCHAIN GOPROXY GOPRIVATE GONOSUMDB CGO_ENABLED
  NODE_OPTIONS NPM_CONFIG_CACHE`, `SSL_CERT_FILE SSL_CERT_DIR`, and `HTTP(S)_PROXY`/`NO_PROXY` (either
  case). claude adds `ANTHROPIC_*` and `CLAUDE_*`; `AWS_*` only when `CLAUDE_CODE_USE_BEDROCK` is set;
  `GOOGLE_APPLICATION_CREDENTIALS GOOGLE_CLOUD_PROJECT CLOUD_ML_REGION` only when
  `CLAUDE_CODE_USE_VERTEX` is set. opencode adds `OPENCODE_*` and the provider keys it reads
  (`opencodeEnv`, one line per provider). `OSF_*`, `GH_*` and `GITHUB_*` are never passed, whatever
  else matches. `osf run --env NAME` (repeatable) passes one more daemon variable through by name,
  e.g. `DATABASE_URL` for project tests; the value is never on the command line, and `--env OSF_TOKEN`
  / `GH_TOKEN` is logged and ignored.
- **Guardrails.** `--timeout 45m` per agent run (agent killed, ticket released), `--retries 1`
  extra runs after a failed one before release, `--max N` claims per run, `--agent`, `--model-code` /
  `--model-refine`, `--env NAME`, `--mem 4G`, `--cpu 200%`.
  **Resource limits.** `--mem` (systemd `MemoryMax`: `512M`, `4G`, `0` = none) and `--cpu`
  (`CPUQuota`: `100%` = one core, `0` = none) cap each agent run, so the total is slots × mem. On
  Linux each agent starts as `systemd-run --user --scope --quiet --collect --unit=osf-<KEY>-<pid>-<attempt>
  -p MemoryMax=… -p CPUQuota=… -- claude …` (foreground: stdin, stdout and the exit code are
  unchanged). At start `osf run` probes `systemd-run --user --scope true`; if that fails (no user bus,
  a container, ssh without lingering) it logs once `resource limits off: <reason>; agents run
  unconstrained (--mem/--cpu ignored)` and runs agents as before. macOS (and anything without
  systemd) has no cgroups: limits aren't built there yet (launchd/`taskpolicy` later). On any unix
  the agent leads its own process group; on timeout or stop the group gets SIGTERM, then SIGKILL after
  10 s, and a scope is killed through `systemctl --user kill`, so tests, builds and dev servers the
  agent started don't outlive it.
- **Idle.** Polls every `--poll 30s`; a finished slot claims again at once. An idle daemon sends one `/agent/claim` per poll interval (not one per slot): an empty claim is a short transaction under the project lock, so 2/min per daemon is cheap.
- **Pause.** `osf pause` creates `.osf/paused` in the repo root, `osf resume` removes it. A file, not
  a signal: it survives daemon restarts, people can see it, and no PID is needed. While it exists the
  daemon neither fetches nor claims; held tickets run to their hand-back and no claim is released.
  The flag is checked every 3 s, so resuming doesn't wait for `--poll`. Ctrl-C works as usual.
  Run both in the checkout the daemon runs in: a ticket's worktree has its own root.
- **Notify.** One desktop notification per outcome through `notify-send`: `{KEY} done` with the PR
  URL (or the summary), `{KEY} failed|blocked|needs_info` with the release note. Without
  `notify-send` on PATH outcomes are only logged; a notification error never fails the run.
  `--no-notify` turns it off. A lost lease (410) is only logged: nothing was released.
- **Terse output.** The prompt asks for no narration between tool calls (caveman-style), but
  normal prose in code, commits and the final JSON (the PR description). It lives in the prompt,
  not a caveman plugin: user settings, plugins and skills are kept out of both agents on purpose.
  It saves output tokens only; reading files and tool results cost the same.
- **Usage.** Each agent run records what it used, from the CLI's own report: claude's stream-json
  `result` (`total_cost_usd`, `usage` tokens incl. cache, `duration_ms`, `num_turns`) plus `model`
  and `apiKeySource` from `system`/`init`; opencode's `step_finish` `part.tokens`, summed. Kinds:
  `cost` (an API key: a price is known), `tokens` (tokens only: a subscription login, whose reported
  cost is an API-equivalent estimate, not spend, so it is never shown as $ and never as $0; and
  opencode), `not_metered` (no result: crash, timeout, kill; duration measured by osf). One entry per
  attempt, so retries add up; every hand-back (complete and each release path) sends the whole list
  as `usage`, and osf logs `usage: $0.42, 120k in / 8k out (95k cached), 14 turns, 6m0s` per run. A
  lost lease (410) sends nothing: that usage is only in the log. Metering only: no caps or budgets.
  Shown in the task panel (one line per run, a task total) and as a per-day project total in Flow.
- **Run telemetry.** Every hand-back (complete and each release path) also sends one `run`:
  `{started_at, duration_ms, attempts, outcome, model?, cost_usd?}`, from the claim to the hand-back.
  `attempts` counts agent runs (0: no worktree could be made), `outcome` is `done` or the release
  reason, `cost_usd` sums the attempts with a known price and is left out when there are none. The
  factory treats it as optional (older daemons, MCP and `osf done` send none), but a factory older
  than OSF-138 rejects the unknown field: deploy the factory before updating `osf`.
- **Logs.** `.osf/logs/{KEY}.log`: the agent's stream-json transcript plus osf's own lines; one
  status line per event on stderr.

## Worktree report

Status: **Built** (2026-12-25, OSF-131). Code: `factory/cmd/osf/worktree_report.go`,
`factory/internal/api/worktree.go`; tests `TestReadWorktree`, `TestCleanWorktrees`,
`TestParseWorktree`, `TestPostWorktreeValidation`, `TestWorktreeReport`.

The data source of the Work view. The factory never reads repos (ADR-P02), so it can't see
`.osf/wt/{KEY}` on a developer's machine: `osf run` reports it, with plain git, names and counts only.
File names and contents are never sent (`git status --porcelain` is only checked for being empty).

- **On every heartbeat** of a claim `osf run` works (and once right after the worktree is made), the
  body carries `worktree: {path, branch, head_sha, ahead, behind, dirty, updated_at}`:
  `git --no-optional-locks status --porcelain` (non-empty = dirty; no index lock, the agent may be
  committing), `git branch --show-current` (`""` = detached), `git rev-parse HEAD` and
  `git rev-list --left-right --count {base}...HEAD` against the claim's PR base ref (`origin/main`,
  or the project's base branch). The path is capped at 500 runes (its end kept), the branch at 255.
  A failed read sends the heartbeat without the field.
- **The factory** validates it (unknown fields → 400, over 2 KB → 400, path 1-500 and branch ≤ 255
  characters on one line, `head_sha` hex, counts 0-1 000 000, `updated_at` RFC 3339) and stores it
  in `task_claims.worktree` (JSONB); a heartbeat without it keeps the last one. It goes with the
  claim row (complete, release, expiry, a move on the board). The field is optional: `osf
  heartbeat`, MCP and older daemons send none. The board shows it as `claims[task].worktree`. A
  report that only changes `updated_at` doesn't notify open boards (like the lease, migration 48).
- **Orphans.** At start, each leftover worktree `osf run` keeps with unpushed work
  (`{KEY}: unpushed work, kept: <path>`) is posted to `POST /agent/worktrees` `{key, path, branch,
  ahead, dirty, reason}` (2 KB body cap, strict fields; ahead here counts commits on no remote
  branch). One row per token and task (`agent_worktrees`): a repeat at the next start refreshes it.
  It is removed by `DELETE /agent/worktrees/{key}` when the daemon removes that worktree, when an
  earlier report under one of its checkouts is no longer on disk (`GET /agent/worktrees` lists the
  token's own; another machine's paths are left alone), and when the same token claims the task again
  (it then works in that worktree). The board lists them as `worktrees` (orphaned, with agent and user).
  Best effort: a failed report is logged and never stops the run.

## Agent contract

The prompt is the unattended instructions, then the ticket fenced as data (as in the MCP brief).
Final answer, one JSON object:

- code: `{"summary": "… (PR description)", "checks": ["go test ./...: pass"]}` after editing
  (committing is optional: the daemon commits the rest);
- refine: the refinement body (`summary`, `blast_radius`, `acceptance`, `touches`, `blockers`,
  `priority`, `split`), validated by the factory as for `osf done --refine`;
- either: `{"release": "needs_info", "note": "the question"}`, or `{"release": "blocked", "note":
  "why", "blockers": ["OSF-9"]}` when it waits on other tickets.

## Not built

Webhook or email notifications; a repo per board task (board tasks go to the primary checkout);
one daemon across several projects (one token = one project). Add them when needed.
