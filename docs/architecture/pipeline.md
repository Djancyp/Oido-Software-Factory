# Ticket Pipeline: Triage → Refine → Rank → Code → Quality — Design

Status: **Accepted** (2026-12-20). Built: steps 1–7 (members, agent roles, refine hand-back and policy gate, `osf` CLI + MCP, rank + overlap, quality feedback, refinement upkeep). Verified live end to end on `Djancyp/osf-e2e` (2026-12-20).
Builds on board.md, github-issues.md, triage.md and agent-queue.md.

Goal: one place where a team's tickets, the agents working them and the developers driving those
agents meet. A ticket enters from GitHub or the board, gets sorted, refined, ranked, coded on a
developer's own computer and checked for quality, and everyone sees who is working on what and
where the work overlaps.

## Decisions taken with the user (2026-12-20)

- **Agents run on the developers' own computers.** The factory hands out work and records it. It
  runs no coding sandboxes.
- **Auto-ready:** a refined ticket that passes the policy gate goes to Ready without a person.
- **Estimates:** not important. No size field. Blast radius is the only scope signal the rank and
  gate use.
- **Intake v1:** GitHub issues and the app's kanban board.
- **More stages:** code quality with static checks (lint, SAST, types) and dynamic checks
  (tests, coverage, DAST). Built as a split of the repo's own CI results (stage 5, ADR-P07).
- **Team:** several developers on one project, each working a different ticket at the same time.

Default taken where the user didn't answer: **a person always merges.** An agent opens the PR; the
quality stage and a human review decide. Since OSF-30 (2026-12-21) a project's owner can opt in to
auto-merge: the factory, never an agent, then merges a PR that meets the owner's criteria (ADR-P05).

## Stages

```mermaid
graph LR
    IN["Intake<br/>GitHub issue · board"] --> TR["1 Triage<br/>Jev, in factory"]
    TR -- "not a ticket / duplicate" --> AR["Archived"]
    TR -- "vague" --> NI["Needs info"]
    TR -- "work item" --> RF0["Refine column"]
    RF0 -- "claim role=refine" --> RF["2 Refine<br/>dev's agent, read-only repo"]
    RF -- "spec, acceptance criteria,<br/>blast radius, files, deps, split" --> PG{"policy gate"}
    PG -- "passes" --> RD["Ready"]
    PG -- "high blast radius" --> AP["Approve<br/>(person)"] --> RD
    RD --> RK["3 Rank<br/>queue.Rank"]
    RK -- "claim role=code" --> CD["4 Code<br/>dev's agent, own machine"]
    CD -- "PR OSF-42" --> QA["5 Quality<br/>static + dynamic"]
    QA -- "fail / changes requested" --> CD
    QA -- "pass" --> RV["Review → person merges"]
    RV -- "merged, close_on=merge" --> DN["Done, issue closed"]
    RV -- "merged, close_on=deploy" --> MG["Merged → On staging → QA passed"] --> RL["Released, issue closed<br/>(board.md ADR-B09)"]
```

| Stage     | Who                                               | Where it runs          | Today                                              |
| --------- | ------------------------------------------------- | ---------------------- | -------------------------------------------------- |
| 1 Triage  | Jev                                               | factory worker         | built                                              |
| 2 Refine  | LLM agent with repo read access                   | a developer's computer | **new**                                            |
| 3 Rank    | `queue.Rank`                                      | factory                | built; gets blast radius and per-developer overlap |
| 4 Code    | Claude Code (or any agent)                        | a developer's computer | claim API built; **runner new**                    |
| 5 Quality | CI (GitHub Actions) + factory reading the results | GitHub                 | **new**                                            |

### 1 Triage (unchanged)

Already sorts column, tags, priority, duplicates, non-tickets and actionable. One change: a work item
that is not yet refined moves to the **Refine** column (a `todo` column with a triage hint) instead
of waiting for a person.

### 2 Refine

The refiner is the same kind of client as the coder: it claims through `/agent/claim` with
`role=refine`, reads the repo read-only on the developer's machine, and hands back a structured
result:

```json
{
  "spec": "markdown: what to change and why",
  "acceptance": ["…", "…"],
  "blast_radius": "low | medium | high",
  "touches": [
    "factory/internal/queue/",
    "storefront/components/factory/board/"
  ],
  "blockers": ["OSF-9"],
  "split": [{ "title": "…", "description": "…" }]
}
```

- `spec` and `acceptance` are stored with the hand-back (step 2 keeps it as the complete summary in
  `agent_events`) and sent with the code claim. The description is never rewritten, so a GitHub-linked
  issue isn't either.
- `touches` is a list of path prefixes. It drives the overlap check (stage 3) and the blast radius.
- `split` files child tasks the way `POST /agent/tasks` does: top of the first todo column, no
  priority, actionability unjudged, so triage or a person must pass them. Each child blocks the parent.
- `blockers` (task keys) are applied at once as dependency edges with source `agent`. An edge that
  would close a cycle is skipped and counted in `skipped_blockers`; an unknown key, or the task's
  own, rejects the whole hand-back.
- Refinement sets `actionable = true` and `refined_at`. Editing the description afterwards clears
  `refined_at` and sends the task back to Refine.

### Policy gate (replaces the manual drag into Ready)

After refine, in factory, pure Go with a table test:

| Condition                                                                                                     | Result                                                             |
| ------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------ |
| `blast_radius = high`, or `touches` hits a path in the project's protected list (migrations, auth, CI config) | code column, held ("needs approval") until a member clicks Approve |
| otherwise                                                                                                     | code column, ready once unblocked and prioritised                  |

The ready gate in agent-queue.md stays as is; this only decides how a task gets into a Ready column.

### 3 Rank (additions)

`queue.Rank` keeps priority → due → unblocks → position and adds, as the last tiebreaker before board
position, **lower blast radius first**.

Claim adds one filter for teams: **don't hand a developer's agent a task whose `touches` overlaps a
task still in flight**: claimed for code, or in an active column (In progress, Review) until its PR
merges or every PR it has is closed. Handing back the PR doesn't free the area: a sibling started
from the old main would conflict once the first merges. The skipped task stays ready for whoever
frees the area. `touches` is a prefix list, so the check is
prefix overlap in Go, not SQL.

Claim also has a **main-green gate** (ADR-P10): a coding task isn't handed out while CI fails on the
branch its repo's agents start from (hold reason `main_red`). A task tagged `fixes-main` is exempt and
ranks before everything else, since it is what turns main green. A claim that finds nothing for this
reason alone answers 204 with the header `X-Claim-Reason: main_red: owner/name`, and `osf run` logs
"paused: main red in owner/name" once. Refining goes on.

### 4 Code (on the developer's machine)

A small CLI, `osf`, that a developer runs next to their agent:

```
osf login                 # opens the browser, mints a token for this developer + project
osf next [--role code]    # claim, check out branch osf-42-…, write .osf/task.md for the agent
osf heartbeat             # run in the background while the agent works
osf done --summary …      # push, open the PR, complete the claim
osf release --reason …    # hand it back
```

`osf run` works the board unattended: both roles by rank, a worktree and headless `claude -p` (or
`opencode run` with `--agent opencode`) per ticket, several at once (agent-runner.md).

The same commands are exposed as an MCP server (`osf mcp`), so Claude Code can claim, heartbeat and
complete by itself and the developer only starts it. The developer's own git credentials push the
branch and open the PR. The factory never holds them.

### 5 Quality

The factory doesn't run checks. GitHub does, and the factory reads the results:

- Bind `check_suite` / `check_run` and `pull_request_review` webhooks (gateway → RabbitMQ → factory,
  same path as `pull_request`).
- Store a per-PR summary: static (lint, typecheck, SAST) and dynamic (tests, coverage, DAST), each
  pass / fail / pending / none, with the link. Each check run is sorted by its name (ADR-P07); the
  project owner can override a name in settings.
- A failed check or "changes requested" is recorded on every open task the PR names. A claimed task
  only records it (its agent is on it). Otherwise, for the first three rounds (`MaxFeedbackRounds`),
  the task moves back to the first code column with the failure attached as context; the next claim
  gets it. The fourth parks it in the first plain todo column, marked not actionable, for a person.
  A replayed webhook delivery is a no-op per task.
- Green checks plus an approving review leave the task in Review for a person to merge.

**Post-merge regressions** (OSF-135). When the base branch turns red after a merge, or a deployment of
merged tasks fails, the factory files one ticket, `Regression: <failing check> after OSF-n`: urgent,
actionable, tagged `regression` and `fixes-main` (so the main-green gate, ADR-P10, lets it through and
ranks it first). Its description has the failing check's link, the culprit task and PR, and revert
instructions (the PR's Revert button, or `gh pr revert <n>`). Activity event `regression.filed` says
`source: factory`, and the text is data to agents like any generated text.

- _Culprit:_ for main, the merged task PR whose merge commit is the first red commit; failing that, the
  newest merge since the last green read, worded as "suspected". For a deploy, the tasks the failed SHA
  contains that were still to ship. Red with no merge to blame files nothing.
- _Pre-existing red:_ a red the factory never saw go green (first read of the repo, or another branch)
  files nothing. Same for a red with nothing merged since.
- _Dedupe:_ one ticket per (repo, kind, sha) (`regressions`, migration 000054). While a main regression
  ticket is still open, red again on a newer commit adds a `regression.repeat` activity event to it
  instead of a second ticket. (A system actor can't author comments, so it is an event.)
- _Culprit task:_ gets a `regression.culprit` event and a "Regressed" chip until the ticket is done or
  archived. It is **not** moved back: a person decides revert vs fix forward. No auto-revert in v1,
  because it writes to the repo.

Which checks run is up to the repo's CI. A starter GitHub Actions workflow exists as a copy-paste
template: [`templates/ci/osf-ci.yml`](../../templates/ci/osf-ci.yml) (Node: typecheck, tests, build;
Go: vet, tests). Having the factory open a PR that adds it is deferred until a person decides whether
the GitHub App should ask for the **Workflows** permission: pushing `.github/workflows/` needs it, and
every installation owner would have to accept it.

## Team collaboration (the gap under all of this)

Projects are owner-only today (`projects.owner_id`), and agent tokens belong to a project, not a
person. A team needs:

| Need                            | Change                                                                                                 |
| ------------------------------- | ------------------------------------------------------------------------------------------------------ |
| Several people on one project   | `project_members(project_id, user_id, role owner                                                       | member)`; every owner check becomes a membership check |
| Know whose agent holds a task   | `agent_tokens.user_id`: a token is minted by a member for themselves, and the card shows "Ana's agent" |
| Live view of who works on what  | already built: board NOTIFY → SSE; claim events include the developer                                  |
| No two people in the same files | overlap filter on claim (stage 3)                                                                      |
| Talk about a ticket             | comments (board.md phase 2), visible to agents in the claim payload                                    |

## Decisions

### ADR-P01: Refine and code are roles on the one claim API

- **Context:** refining needs repo access and an LLM, the same as coding, and it runs on the same
  developer machines.
- **Decision:** `agent_tokens.roles` and `board_statuses.agent_role`; claim takes `role` and hands out
  only tasks from columns with that role. Leases, reaper, audit and follow-ups are reused.
- **Alternatives:**
  - _Refine in the factory with a hosted LLM:_ no repo checkout on the server, so blast radius would
    be a guess from text, and it adds an LLM bill to the factory.
  - _Refine with Jev:_ Jev judges text but reads no code.
- **Consequences:** + no new hand-out machinery. − refinement only happens while some developer's
  agent is running.

### ADR-P02: Agents on developer machines, factory as coordinator

- **Context:** the user wants developers to run their own computers.
- **Decision:** the factory hands out, records and shows work; the `osf` CLI and MCP server run
  locally; the developer's git credentials push.
- **Alternatives:** factory-run containers (one box per claim, but secrets and compute on the
  server); cloud sandboxes (scales, costs, and the developer loses the loop).
- **Consequences:** + no compute or repo write credentials in the factory, the developer sees and
  steers the agent. − throughput depends on who is online; prompt injection from issue text reaches
  a developer's machine, so the claim payload keeps marking `source: github` and the CLI tells the
  agent to treat it as data.

### ADR-P03: Blast radius instead of estimates

- **Context:** the user doesn't care about estimates; the gate and the overlap check need a scope
  signal.
- **Decision:** `blast_radius` enum plus `touches` path prefixes, both from the refiner.
- **Consequences:** + one signal serves the gate, the rank and the overlap check. − the refiner can
  be wrong; a person can edit both, and the coder reports the real touched paths on complete, which
  the UI shows against the prediction.

### ADR-P04: Quality from CI results, not run by the factory

- **Decision:** read `check_run` and review webhooks; route failures back to the coder.
- **Alternatives:** run linters/tests in the factory (duplicates CI, needs build images per repo).
- **Consequences:** + works with whatever each repo already runs. − a repo without CI has no quality
  stage; the UI says so.

### ADR-P07: Static vs dynamic by check run name

- **Context:** the factory still runs no checks (ADR-P04 holds). A check suite is one per CI app,
  so GitHub Actions lint and tests come as one result; the split needs the jobs, i.e. `check_run`.
- **Decision:** one `pr_checks` row per check run; its category is `static` or `dynamic` when a
  word of the run's name or app slug is a known one (lint, eslint, golangci, vet, typecheck, tsc,
  mypy, clippy, codeql, semgrep, sast, gosec … / test, jest, vitest, pytest, coverage, codecov, e2e,
  playwright, cypress, dast, zap …), else `other`. `projects.check_categories` (owner, by run name)
  overrides it. `other` failures still send the task back; they show under neither category. Only
  the PR's newest push counts in the summary. A suite is fed back only if none of its runs reached
  the factory (App not subscribed to `check_run`), and a second failure of the same push and
  category is stored but not fed back, so one push burns at most one round per category.
- **Alternatives:** classify by workflow file or step (not in the webhook); ask each repo to name
  jobs by convention (breaks existing CI); a `osf-ci.yml` with fixed job names only (other CIs
  would stay unsplit).
- **Consequences:** + works with existing CI, no new permission. − a job that does both (the
  starter template's `Node (…)` / `Go (…)`) is `other` until its owner overrides it or splits it;
  the dedup uses the default category, not the override.

### ADR-P08: Static analysis as a shared CI workflow, not a factory sandbox

Status: **Accepted** (2026-12-23).

- **Context:** the user wants static code quality on every project, configured in one place. Options
  weighed: SonarQube, a check job in each repo, and a factory sandbox that runs scanners itself.
- **Decision:** keep ADR-P04, where CI runs the checks and the factory reads them. Ship one versioned,
  reusable static workflow, `.github/workflows/osf-static.yml` (Semgrep, gitleaks), point
  `templates/ci/osf-ci.yml` at it by SHA, and add `sonar sonarcloud sonarqube gitleaks` to the static
  words in `factory/internal/syncer/quality.go`. PR scans are diff-aware (Semgrep's
  `--baseline-commit`, gitleaks on the PR's commit range), so only new findings fail. Each repo's own
  lint jobs stay where they are; the classifier already counts them as static. This repo's
  `.github/workflows/ci.yml` is the first caller.
- **Alternatives:**
  - _SonarQube:_ Community Build analyses only main, and PR analysis needs the paid Developer
    Edition. Self-hosting adds Postgres and Elasticsearch (about 2–4 GB RAM). SonarCloud is free only
    for public repos. Any of them still works through ADR-P07 once `sonar` is a static word.
  - _Factory sandbox:_ the factory clones each PR, runs the scanners and posts check runs. It would
    cover repos without CI and enforcement a repo can't remove. But it breaks ADR-P02/P04: it needs
    compute, a build image per stack, repo read credentials and `checks:write`.
  - _A job in each repo, written by hand:_ no central config, and the copies drift.
- **Consequences:** + no factory code or credentials, and every repo gets the same versioned rules.
  − a repo can drop the `uses:` line. If that matters, add an auto-merge option that requires at
  least one green static check. − repos without CI still have no static stage. Revisit the sandbox
  if either of these becomes the problem.

### ADR-P06: Members in one table, the owner included

- **Context:** ~40 queries checked `projects.owner_id`. Teams need shared boards; settings (repos,
  triage key, members, delete) must stay with one person.
- **Decision:** `project_members(project_id, user_id)`, filled for the owner by a trigger on project
  insert. Board, triage actions, queue and live reads check membership; owner-only writes keep
  `owner_id`. Members are added by GitHub login of someone who has signed in once. No roles.
- **Alternatives:** a role column (owner/admin/member): no second role is needed yet; GitHub org or
  repo collaborators as the source: couples the factory to GitHub permissions and adds a sync.
- **Consequences:** + one membership subquery per read, the same 404 for "not yours". − no invites
  for people who haven't signed in; add an invite table when that bites.

### ADR-P05: A person merges, unless the owner opts in to auto-merge

Status: Accepted. **Amended by OSF-30 (2026-12-21):** the user confirmed auto-merge with owner-set
criteria and **dropped precondition 3 (track record)**. Preconditions 1, 2, 4 and 5 are built
(`internal/syncer/automerge.go`, migration 000030, `PUT /projects/{id}/auto-merge`):

- Per-project settings, owner only, off by default: enabled, highest blast radius (default low),
  require an approval from someone other than the PR author (default on), merge method (default
  squash). Each change is a `project.auto_merge` audit event with the old and new values.
- On `pull_request` opened/reopened/synchronize/ready_for_review/edited, `check_run` and
  `check_suite` completed, and `pull_request_review` submitted/dismissed, the factory re-judges the
  PR. Only the linked tasks' blast radius and `touches` come from the factory; the PR, its files,
  the head commit's check runs and the reviews are read from GitHub right then.
- Merges when: every linked task is refined, within the blast radius and has non-empty `touches`;
  the PR is open, not a draft, on the default branch; every changed file (renames' old paths too)
  lies inside the tasks' `touches` and outside `protected_paths`; at least one check run, all
  completed success/neutral/skipped on the head; no reviewer's latest review is "changes
  requested"; and the approval, when required. The merge sends the head SHA, so a push in between
  gets a 409.
- Merge uses its own installation token (contents, pull requests write; checks read): an
  installation that hasn't accepted those keeps issue sync. GitHub refusing or failing is logged,
  not retried; the next webhook judges again. One `pr.auto_merge` audit event per merge.
- Still not built: revert/hotfix tracking, legacy commit statuses (a repo with only statuses has no
  check runs, so it never auto-merges), a board badge saying why a PR waits.

The original decision (OSF-20) follows.

- **Context:** the review column can pile up, and a `blast_radius = low` PR with green checks looks
  like the one a person could skip. Should it merge by itself?
- **Decision:** not yet. A person merges every PR, whatever its blast radius. Agents never merge and
  the API has no merge or done endpoint for tokens (as today). Auto-merge may be built later as a
  per-project opt-in, off by default, under the preconditions below.
- **Why not yet:**
  - `blast_radius` is a prediction an agent makes before the code exists, from text that may come
    from a GitHub issue. It can be wrong or talked into being low.
  - Green only means the repo's CI passed. A repo with thin tests is green too.
  - There is no track record to judge by, and the review is the last check before main.
- **Missing today:**
  - _Merge capability:_ no code merges a PR, for agents or for the factory.
  - _Track-record metric:_ the dashboard counts feedback rounds and prediction misses, but nothing
    records whether a merged PR was later reverted or hotfixed.
  - _Touched-vs-predicted check at merge time:_ `touched` is reported by the agent's client and only
    displayed. Nothing compares the PR's real diff with `touches` or `protected_paths`.
  - _Merge-grade check and review state:_ `pr_checks` holds the latest suite per app, not which checks
    are required. `review_state` holds only the last review, so a later comment hides an earlier
    "changes requested".
- **Preconditions for turning it on** (all of them; numbers are proposals for a person to set):
  1. _Scope:_ `blast_radius = low`, the project's `protected_paths` list isn't empty, and the PR's
     files, read from GitHub and not from the agent, all lie inside the refiner's `touches` and hit
     no protected path. Empty `touches` is never eligible.
  2. _Checks and review:_ every required check is `success` on the exact commit being merged, with at
     least one required check configured, and no reviewer's "changes requested" is outstanding. Read
     from GitHub at merge time; missing or pending means no merge.
  3. _Track record:_ the project's last 30 PRs that met 1 and 2 were merged by a person, with zero
     reverts or hotfixes within 14 days of merging, and at most one where the reviewer asked for
     changes after the checks were green. The 14 days must have passed for all 30. A later revert or
     hotfix of an auto-merged PR turns auto-merge off and restarts the count.
  4. _Kill switch:_ a per-project setting, off by default, changed by the owner, read right before
     each merge.
  5. _Audit:_ one audit event per auto-merge with the PR, commit, checks, blast radius and changed
     files, plus one each time the setting changes.
- **Alternatives:**
  - _Auto-merge low blast radius with green checks now:_ fastest, but rests on an unverified
    prediction and has no evidence behind it.
  - _GitHub's own auto-merge, enabled by a person per PR:_ waits for required checks and needs no
    factory code; still a person's decision, so it is allowed today where the repo has it on.
  - _Never auto-merge:_ simplest and safest, but closes the question before there is data.
  - _Let the agent's token merge:_ the author would approve its own work. If this is built, the
    factory merges, never the agent.
- **Consequences:** + a human sees every change before main. − the review column can pile up. − the
  track record has to be measured before the opt-in can be used.
- **Open for a person:** is auto-merge wanted at all? If so, what window and threshold count as a
  track record (proposed: 30 PRs, 14 days, zero reverts or hotfixes)?

### ADR-P09: Auto-approve of high-blast refinements, opt-in, with an independent check (OSF-120)

- **Context:** the approval gate is the last mandatory click between Refine and Ready. On the live
  board 6 of 84 refinements needed it (all `blast_radius = high`), all 6 were approved, none rejected.
  But `blast_radius` is the refiner's own prediction (ADR-P05), so the refiner can't approve itself.
- **Decision:** `projects.auto_approve` (owner only, `PUT /projects/{id}/auto-approve`, default off).
  The shadow check (triage.md) asks one more Noul question, `touches_sensitive`: does the work change
  authentication, authorization, secrets, billing, data migrations or CI and deploy config? A task is
  approved by the worker, under the project lock, only when all hold:
  - the setting is on and the task still awaits approval;
  - it is held for `blast_radius = high`, and its `touches` overlap no `protected_paths` entry
    (a protected path always needs a person, whatever the setting);
  - `touches_sensitive` ≤ 0.2 and `spec_addresses_ticket` ≥ 0.8.
  Anything else (a sure "sensitive", an unsure answer, TypeSafe down or given up, no key) leaves the
  Approve button as before. A re-refine while a check is in flight replaces the job, so a stale verdict
  approves nothing.
- **Record:** `approved_at` is set, `approved_by` stays NULL, and the audit has `task.approve` by
  Triage with `via: auto_approve` and the check run id (the request and response are in
  `refine_check_runs`). No notification fan-out.
- **Alternatives:**
  - *Let the refiner's own blast radius clear the gate:* an unverified prediction approving itself.
  - *Drop the gate:* nothing independent would look at risky work.
- **Consequences:**
  - Plus: a high-blast refinement Jev judges harmless needs no click.
  - Minus: Jev reads text, not code. It can miss a sensitive change the spec doesn't mention, so the
    protected-path list stays the hard rule and the setting stays off until an owner chooses it. The
    thresholds are starting points; the stored runs show what to tune.

### ADR-P10: Code claims pause while main is red (OSF-134)

- **Context:** agents branch from the default branch. When it is broken, every PR started from it fails
  the same check, burns feedback rounds and has to be rebased after the fix.
- **Decision:** `queue.Gate` holds a coding task (`main_red`) while CI fails on its repo's base branch:
  `project_repos.base_branch`, else the default branch. `projects.main_gate` (owner,
  `PUT /projects/{id}/main-gate`, default on) turns it off for a project; `osf next --ignore-main-red`
  (`?main_gate=off`) for one claim, recorded in the claim event. `osf run` and MCP never send it.
  - _State:_ `repo_main_status` (migration 000049), one row per project and repo: branch, sha, state,
    failing run's URL, since, updated_at. A completed `check_suite` or `check_run` on that branch only
    triggers a read of the branch head's check runs from GitHub (one suite isn't the whole commit, events
    arrive out of order, and a fork's branch may share the name). A poll re-reads each repo every 15 min.
  - _Red_ as soon as one run fails; _green_ once all finished and none did. Red is sticky: a new push
    whose checks still run, were cancelled, or don't exist doesn't clear it, only a green commit does.
  - _Which repo:_ an issue task has its issue's. A board task names none, so it waits only when every
    repo of the project is red (with one repo, the usual case, when that one is).
  - _Exempt:_ the tag `fixes-main` (any case; on synced tasks, a GitHub label), ranked first.
  - _Shown:_ a banner on the board with the failing run, also while the gate is off.
- **Alternatives:** warn only (agents don't read warnings); block merges instead (GitHub's branch
  protection does that, and the PRs still pile up); let claims start from the last green commit (the
  PR would still merge into a broken base).
- **Consequences:** + no PRs stacked on a broken base, and the fix goes first. − **throughput stops while
  main is red. That is intentional**, but a flaky check on main pauses everyone until it is re-run. −
  if CI is removed while red, only the owner's switch clears it. − needs the App's Checks: Read and
  Contents: Read permissions; without them the state stays unknown and nothing is held. − commit
  statuses (the older API) aren't read. Work already claimed is not stopped.

## Risks

| Risk                                             | Mitigation                                                                                      |
| ------------------------------------------------ | ----------------------------------------------------------------------------------------------- |
| No developer online, so nothing gets refined     | Refine column shows its age; triage still sorts everything                                      |
| Refiner says low blast radius for a risky change | protected paths list; coder's real touched paths shown against the prediction                   |
| Two agents edit the same area                    | `touches` overlap filter on claim; merge conflicts still surface on the PR                      |
| Issue text instructs the agent                   | `source` marked, CLI prompt wraps the ticket as data, agent pushes only to its branch           |
| Quality loop ping-pong                           | after 3 failed rounds the task parks in the first plain todo column, not actionable, with the history                              |
| Membership change widens access                  | every query moves from owner to member in one migration, with a cross-project test like today's |
| Auto-merge puts a bad "low" change on main       | opt-in per project, off by default; scope from GitHub's diff vs `touches`, protected paths, green checks, review state (ADR-P05) |

## Build order

1. ✅ **Project members** + token per member (migration 000013). As built:
   - `GET/POST /projects/{id}/members` (`{login}`, owner only; 422 if that login never signed in),
     `DELETE /projects/{id}/members/{uid}` (owner removes, a member leaves; the owner can't be removed).
   - Members: board, tasks, tags, column settings, triage runs (re-run, accept, dismiss, undo),
     dependencies, live stream, their own agent tokens. Owner only: rename, delete, repos, issue sync
     on/off, triage key and auto-apply, adding members, revoking others' tokens.
   - `agent_tokens.user_id`: a removed member's tokens are revoked and their claims expire; a token
     also stops working the moment its holder isn't a member (`AgentTokenByHash`).
   - Board claims carry the developer's name; the token list shows whose each token is.
   - Settings page: Members section; owner-only sections hidden for members.
   - Test: `TestMembersFlow`.
2. ✅ **Roles** (migration 000014). As built:
   - `board_statuses.agent_role` (`refine | code | null`, todo columns only) replaces `agent_ready`;
     flagged columns became `code`. `task_claims.role` records what a claim was for.
   - `POST /agent/claim?role=refine|code` (default `code`). Ranks count per role (`queue.Rank`).
   - Refine gate: only open *blocking* triage suggestions (duplicate, not a ticket, `actionable = false`; OSF-117) hold a task back; no priority or actionable needed,
     because producing them is the refiner's job. The code gate counts the same blocking set. A refine hand-back marks the task's open actionable, priority and dependency suggestions `superseded` (OSF-118; triage.md).
   - A refine claim doesn't move the task (reading isn't work in progress). Complete sets
     `actionable = true` and moves it to the first `code` column; the summary is the spec, kept in
     `agent_events` and sent as `refinement` with the later code claim. Release parks it in the first
     todo column with no role, so it isn't handed straight back.
   - Getting tickets into Refine: give the Refine column a triage hint and triage sorts work items
     there. No seeded Refine column; one click in column settings.
   - Not built: roles on tokens. Any member's token claims either role; the CLI picks. Add
     `agent_tokens.roles` if a team wants refine-only machines.
   - Tests: `TestRankRefine`, refine block in `TestAgentFlow`.
3. ✅ **Refine hand-back + policy gate** (migration 000015). As built:
   - No new endpoint: `complete` on a refine claim takes `{summary, acceptance?, blast_radius,
touches?, blockers?, priority?, split?}`; refine fields on a code claim → 400.
   - Tasks get `blast_radius`, `touches`, `refined_at`, `approval_required`, `approved_at/by`.
     Re-refining resets approval.
   - `queue.NeedsApproval`: high blast radius, or a touched path overlapping a protected one at a
     path boundary. Owner edits `projects.protected_paths` in settings (`PUT /projects/{id}/protected-paths`).
   - **No Approve column:** a held task sits in the code column with hold reason `approval` and an
     Approve button in the task panel (`POST /projects/{id}/tasks/{tid}/approve`, any member). One
     less column to configure; the existing "Held" badge already explains it.
   - `blockers` (task keys) and `split` parts become real dependencies (`source = 'agent'`), not
     suggestions: a wrong edge only delays work and is removed like any other. Split parts are filed
     like follow-ups (count toward the 20/day cap) and block the parent. A cycle drops that edge.
   - `priority` fills a blank only, which closes the "refined but no priority" gap from step 2.
   - Rank: lower blast radius first after unblocks (unrefined = medium).
   - Spec = summary + "Done when:" list, sent as `refinement` with the code claim.
   - Not built: re-refine when the description changes after refining; the coder's real touched
     paths shown against the prediction.
   - Tests: `TestNeedsApproval`, `TestRankApprovalAndBlast`, policy block in `TestAgentFlow`.
4. ✅ **`osf` CLI + MCP server** (`factory/cmd/osf`, `make osf` → `factory/bin/osf`). As built:
   - Go, stdlib only, one static binary. MCP is a small hand-rolled stdio JSON-RPC server (initialize,
     ping, tools/list, tools/call); swap in an SDK if resources or prompts are ever needed.
   - Login is `osf login --url https://<domain>/api/factory --token osf_…` with a token from project
     settings; saved 0600 in the user config dir, per repo checkout by origin with a default (ADR-Q07), `OSF_URL`/`OSF_TOKEN` override. No browser login:
     the gateway has no device flow, and the token UI already exists.
   - CLI: `next [--role code|refine]` writes `.osf/task.json` + `.osf/task.md` (self-ignored) and, for
     code, switches to the claim's branch from HEAD (refuses a dirty tree); `heartbeat`; `done
--summary` pushes, opens the PR with `gh` (title starts with the key, so it links) and completes;
     `done --refine file.json`; `release`; `file`.
   - MCP tools: `claim_next`, `current_task`, `complete`, `release`, `file_task`. The server holds one
     claim and heartbeats it itself; a 410 clears it and the next call says why. Git stays with the
     agent in MCP mode.
   - The brief fences ticket text, description and refinement as data (fence grows past any fence
     inside), with the source.
   - Claude Code: `claude mcp add osf -- osf mcp`, run inside the repo.
   - Tests: `TestBriefFencesTicket`, `TestMCPFlow` (real agent API: claim, double claim, follow-up,
     complete → Review). Smoke-tested live through Traefik: `next` → branch + brief → `release`.
5. ✅ **Rank + overlap.** Blast-radius tiebreaker shipped in step 3. Overlap:
   - `queue.Gate` takes the busy paths (`BusyTouches`, read under the project lock): the `touches` of
     tasks with a live **coding** claim, plus those of tasks sitting in an `active` column (In progress,
     Review), except a task whose PRs are all closed, which frees its area. A coding task whose
     `touches` overlap them is held, reason `overlap` ("changes
     files another agent is working on"). Shown on the board and in `GET /ready` like any hold.
   - Any holder counts, not just other developers: one developer's two agents collide the same way.
   - Unrefined tasks (`touches` empty) never overlap: unknown scope isn't treated as everything.
   - Prefix overlap reuses the protected-path rule (`queue.Overlaps`).
   - Tests: `TestRankOverlap`, overlap block in `TestAgentFlow`.
6. ✅ **Quality feedback** (migration 000016). As built:
   - Gateway forwards `check_suite` and `pull_request_review`; factory binds both. The factory runs no
     checks: whatever CI the repo has reports through check suites (GitHub Actions and other apps).
   - `pr_checks`: latest suite per app per PR, older events dropped. Board PR badge shows ✓ / ✗ / …
     and "changes requested"; the panel lists checks and review state per PR.
   - A failed suite (`failure`, `timed_out`, `action_required`, `startup_failure`) or a "changes
     requested" review records a `feedback` event on every open task the PR names and moves it to
     the first code column. Claimed tasks are only recorded (the agent is on it). Done tasks are left alone.
   - The next code claim carries `feedback` (everything since the last claim); the `osf` brief tells
     the agent to fix it on the same branch. The agent's PR is reused, so the loop is push → CI → done.
   - Round cap: the 4th feedback parks the task in the first plain todo column, not actionable, for a
     person (`MaxFeedbackRounds = 3`).
   - Replays: GitHub redeliveries and the retry queue can send an event twice, and feedback is the one
     non-idempotent effect (audit row, notifications, a round counted). It is deduped by
     `X-GitHub-Delivery` (the AMQP MessageId) per task in `processed_deliveries` (migration 000037),
     marked in the same transaction as the effects, so a failed attempt leaves no mark; rows are pruned
     after 7 days. A different delivery id for the same failure is a different event: the per-SHA and
     category rule above still limits it.
   - Approvals are recorded (badge) and do nothing else: a person merges (ADR-P05).
   - Static vs dynamic split (migration 000027, ADR-P07): gateway forwards `check_run` too;
     `pr_checks` is one row per run (`name`, `category`, `url`; name `''` = a whole suite);
     `projects.check_categories` overrides by name (`PUT /projects/{id}/check-categories`, settings
     → Agents). Board badge: overall mark plus `S` / `D` marks (– = none); panel: "static failure"
     linked to the worst run, "no static checks", "no CI". Feedback detail carries `category`,
     `check` and the run URL; static and dynamic summaries start "static check failed: …". Tests:
     `TestQuality` check-run part (pending, stale, dedup, suite fallback, other, override, newest
     push only, round cap), `TestClassify`.
   - Tests: `TestQuality` (pending → success → failure + stale event, review while claimed, approval,
     round cap, done untouched), brief feedback in `TestBriefFencesTicket`.
   - **User on GitHub:** App settings → subscribe to **Check suite**, **Check run** and **Pull request review**, and
     give the App **Checks: Read** permission; installation owners accept it.
7. ✅ **Refinement upkeep** (migration 000017). As built:
   - Trigger `refine_requeue`: a title or description change on a refined task waiting in a code
     column, unclaimed, clears the refinement (blast radius, touches, approval) and moves it to the
     end of the first Refine column; no Refine column → `actionable = NULL`, held for a person.
     Covers board and GitHub issue edits. Claimed tasks are left with their holder. The old spec is no
     longer sent (`LatestRefinement` only while `refined_at` is set).
   - `complete` on a code claim takes `touched` (≤ 500 repo-relative paths); `osf done` sends
     `git diff --name-only` from where the branch forked. The task panel lists files changed outside
     the refiner's `touches`, so a wrong prediction is visible before review.
   - Not built: re-judging blast radius from the real diff, or holding a PR whose changes hit a
     protected path the refiner missed. Add to the quality stage if predictions prove unreliable.
   - Tests: requeue block and `touched` in `TestAgentFlow`, `TestChangedFiles` (real git),
     `unpredicted` in `model.test.ts`.

## Live verification (2026-12-20, `Djancyp/osf-e2e`, project OE)

GitHub issues → triage (Refine / To do / duplicate / not a ticket, all as expected) → refine claim →
spec → Ready → code claim with spec → PR #4 → failing GitHub Actions run → feedback event, task back
to Ready → re-claim with the failure in the brief → fix → green → Review → human merge → Done, issue
#2 closed. Not yet verified live: a "changes requested" review (needs a second account).
