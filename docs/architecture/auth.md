# Auth & User Settings — Design

Status: **Accepted** (2026-12-17) — settled: repo access needed, theme-only settings, 30d sessions, GitHub App (ADR-004), user tokens not stored (ADR-005).
Built: login, sessions, `/auth/verify`, installation sync + webhook, `/me/installations`, `/me/settings`, storefront sign-in.

## Requirements

Functional
- Sign in with GitHub only (for now). No passwords.
- First GitHub login creates the user; later logins find them by GitHub id.
- Sign out.
- Signed-in user can read and update their own settings.
- Storefront (Next.js) can tell who is signed in, server-side and client-side.
- The platform can read/write the repos a user grants it (clone, push branches, open PRs) — the next feature builds on this.
- User chooses which repos/orgs to grant, and can revoke.

Non-functional
- Same origin: storefront at `https://$DOMAIN/`, gateway at `https://$DOMAIN/api` (Traefik strips `/api`).
- Sessions revocable immediately (logout, ban).
- Adding a second provider later must not need a users-table rewrite.
- No secrets in the browser (no tokens in JS-readable storage).

Out of scope (add when needed): other providers, roles/permissions, API keys,
service-to-service auth, account linking UI, the repo features themselves.

## GitHub App, not OAuth App (see ADR-004)

One **GitHub App** does both jobs:
- **Login** — the App's user-authorization flow (same OAuth web flow, same endpoints, no scopes; access is set by App permissions). Gives a *user token* (8h) + *refresh token* (6 months).
- **Repo access** — user installs the App on their account/org and picks repos. Backend mints short-lived (1h) *installation tokens* from the App private key whenever it needs to clone/push/open PRs.

App settings on GitHub:
- Permissions (repo): Contents R/W, Pull requests R/W, Issues R/W (issue sync), Metadata R. Account: Email addresses R. Add more only when a feature needs them.
- Callback URL `https://$DOMAIN/api/auth/github/callback`; "Expire user authorization tokens" **on**; "Request user authorization during installation" **off** (that mode sends GitHub's own redirect to the callback without our `state`, which the callback rejects).
- Setup URL `https://$DOMAIN/api/github/setup`, "Redirect on update" **on**; Webhook URL `https://$DOMAIN/api/github/webhook` with secret; events: Installation, Installation repositories, Installation target, Issues, Label (issue sync, github-issues.md).
- Generate a private key → save as `./secrets/github-app.pem` (gitignored, mounted read-only).

## Architecture

```mermaid
sequenceDiagram
    participant B as Browser
    participant T as Traefik
    participant G as auth-gateway
    participant GH as GitHub
    participant R as Redis
    participant P as Postgres

    B->>T: GET /api/auth/github
    T->>G: GET /auth/github
    G-->>B: 302 github.com/login/oauth/authorize (state, PKCE) + oauth_state cookie
    B->>GH: authorize
    GH-->>B: 302 /api/auth/github/callback?code&state
    B->>G: callback (via Traefik)
    G->>G: check state == cookie
    G->>GH: exchange code (+ PKCE verifier)
    G->>GH: GET /user, GET /user/emails
    G->>P: upsert identity + user, settings row
    G->>GH: GET /user/installations (user token, then discarded)
    G->>GH: per installation: App JWT → installation token → GET /installation/repositories
    G->>P: sync github_installations, user_installations, installation_repos
    G->>R: SET sess:<id> user_id|login_unix EX 30d
    G-->>B: 302 / + Set-Cookie sid (HttpOnly, Secure, SameSite=Lax)
    B->>G: GET /api/me (cookie)
    G->>R: GET sess:<id>
    G->>P: load user
```

```mermaid
graph TD
    Browser --> Traefik
    Traefik -- "/" --> Storefront["storefront (Next.js)"]
    Traefik -- "/api" --> Gateway["auth-gateway (Go)"]
    Storefront -- "server-side, forwards cookie" --> Gateway
    Gateway --> Redis[("Redis: sessions")]
    Gateway --> PG[("Postgres: users, identities, user_settings")]
    Gateway --> GitHub["GitHub OAuth + REST"]
```

## Data model

Replaces migration `000001` (nothing deployed yet: it still has `password_hash NOT NULL`).

```sql
CREATE TABLE users (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email       TEXT,                 -- primary verified GitHub email; may be NULL
    name        TEXT NOT NULL,
    avatar_url  TEXT,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE identities (
    provider          TEXT NOT NULL CHECK (provider IN ('github')),
    provider_user_id  TEXT NOT NULL,   -- GitHub numeric id, never login/email
    user_id           UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    login             TEXT NOT NULL,   -- GitHub username, refreshed each login
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (provider, provider_user_id)
);
CREATE INDEX identities_user_id_idx ON identities(user_id);

CREATE TABLE user_settings (
    user_id     UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    -- typed columns, one per setting; defaults live here
    theme       TEXT NOT NULL DEFAULT 'system' CHECK (theme IN ('system','light','dark')),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE github_installations (
    id            BIGINT PRIMARY KEY,          -- GitHub installation id
    account_login TEXT NOT NULL,
    account_type  TEXT NOT NULL CHECK (account_type IN ('User','Organization')),
    suspended_at  TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- which users may use which installation; rebuilt from GET /user/installations
CREATE TABLE user_installations (
    user_id         UUID   NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    installation_id BIGINT NOT NULL REFERENCES github_installations(id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, installation_id)
);
```

Granted repos per installation live in `installation_repos` (migration 000002), kept by the
installation sync and `installation_repositories` webhook; factory reads it to validate
repo allocations (see factory.md ADR-F03).

Installation tokens are **not** stored: minted per use (sync/webhook). Cache in Redis
once factory needs them often (clone/push). User tokens are not stored either (ADR-005;
migration 000003 drops the planned `github_user_tokens`).

Sessions live in Redis only:
- `sess:<sha256(sid)>` → `user_id|login_unix`, TTL 30 days, refreshed when under half left. The login time never changes (ADR-005).
- `user_sess:<user_id>` → set of sids, for "sign out everywhere" / bans.

## API (gateway paths; public URL adds `/api`)

| Method | Path | Auth | Purpose |
|---|---|---|---|
| GET | `/auth/github` | – | Start login. Optional `?next=/path` (must be a relative path). |
| GET | `/auth/github/callback` | – | Finish login, set `sid`, redirect to `next` or `/`. |
| POST | `/auth/logout` | session | Delete session, clear cookie. 204. |
| GET | `/me` | session | `{id, name, email, avatar_url, github_login}`; 401 if none. |
| GET | `/me/settings` | session | Settings object. |
| PATCH | `/me/settings` | session | Partial update; unknown fields → 400. |
| GET | `/github/install` | session | 302 to `github.com/apps/<slug>/installations/new`. |
| GET | `/auth/verify` | session | Traefik forwardAuth target: 204 + `X-User-Id` and `X-Login-Age` (seconds), or 401 (factory.md). |
| GET | `/github/setup` | – | Post-install/update redirect. Ignores `installation_id` (untrusted); 302 → `/api/auth/github?next=/factory`, whose login re-syncs. |
| POST | `/github/webhook` | HMAC | `installation` (deleted → delete row, cascades; else re-read), `installation_repositories`, `installation_target` → re-read installation + repos from GitHub. |
| GET | `/me/installations` | session | `[{id, account_login, account_type, suspended, repos:[{id, full_name, private}]}]` from DB. |

`/github/*` and `/me/installations` exist only when `GITHUB_APP_ID` is set.

## Security

- **State + PKCE** on the OAuth flow (`golang.org/x/oauth2`: `GenerateVerifier`, `S256ChallengeOption`). State and verifier in a short-lived (10 min) HttpOnly cookie scoped to `/api/auth`.
- **Session cookie** `sid`: 32 random bytes, `HttpOnly; Secure; SameSite=Lax; Path=/`. No `Domain` attribute (host-only).
- **CSRF**: SameSite=Lax blocks cross-site POST/PATCH cookies; additionally reject mutating requests whose `Origin` ≠ `https://$DOMAIN`.
- **Open redirect**: `next` accepted only if it starts with `/` and not `//`.
- **Identity key** is GitHub's numeric id. Never match users by email (emails change and can be unverified).
- **Least privilege** via App permissions (no `repo` scope, which would grant every private repo the user can see).
- **Tokens at rest**: none. User tokens live only for the login request; installation tokens only for one sync. Never sent to the browser.
- **Installation authorization**: a user may act on installation X only if `user_installations` has (user, X). That table is filled only from `GET /user/installations` with *their* token — never from query params or client input. Repo-level: before acting on a repo, confirm it is in the installation's repo list.
- **Webhooks**: verify `X-Hub-Signature-256` (HMAC-SHA256, constant-time compare) before parsing. No delivery dedupe needed: every handler re-reads current state from GitHub, so replays and reordering are harmless.
- **Repo sync never deletes unchanged repos**: `installation_repos` rows are pruned by diff, because a delete cascades to factory's `project_repos`.
- **Revocation**: uninstall → webhook deletes installation (cascades repos + allocations). User losing org access → their `user_installations` link drops at next login (see ADR-005 risk).
- **Fresh login for repo writes**: factory rejects user-initiated repo writes with 403 `reauth_required` when the login is older than `REAUTH_MAX_AGE` (default 8h), so the links above are at most that old. The age comes from the session via `/auth/verify`'s `X-Login-Age`; Traefik overwrites a client-sent value, as with `X-User-Id`. Which routes: ADR-005.
- Session lookup is the only thing on the hot path: one Redis GET per request.

## Config (new env)

```
GITHUB_APP_ID=                         # empty → login only; set → all below required
GITHUB_APP_SLUG=                       # for the install URL
GITHUB_APP_PRIVATE_KEY_FILE=/run/secrets/github-app.pem   # compose mounts ./secrets
GITHUB_CLIENT_ID=                      # the App's client id/secret
GITHUB_CLIENT_SECRET=
GITHUB_WEBHOOK_SECRET=
PUBLIC_URL=https://${DOMAIN}           # builds callback URL
REAUTH_MAX_AGE=8h                      # factory: oldest login allowed to start a repo write (Go duration)
```

Dev webhooks: GitHub can't reach `oido.localhost` → forward with `gh webhook forward` or smee.io.

GitHub OAuth App callback URL: `https://oido.localhost/api/auth/github/callback`.

## Decisions

### ADR-001: Opaque server-side sessions in Redis, not JWTs
- **Context**: One origin, one backend that checks sessions, Redis already in the stack. Logout and bans must take effect immediately.
- **Decision**: Random session id in an HttpOnly cookie; session state in Redis.
- **Alternatives**: *JWT in cookie* — no lookup per request, but can't be revoked before expiry without a denylist (which is a session store again). *Postgres sessions* — works, but adds a DB write/read per request that Redis does cheaper.
- **Consequences**: + instant revocation, tiny cookie, no key rotation. − Redis outage = everyone logged out / 401s; Redis needs persistence (AOF) so a restart doesn't drop sessions.
- **Revisit when**: other services need to verify users without calling the gateway → add Traefik `forwardAuth` to `/auth/verify` that sets `X-User-Id`, still no JWT needed.

### ADR-002: Separate `identities` table now
- **Context**: GitHub only today; more providers "later".
- **Decision**: Store provider identity in `identities(provider, provider_user_id)`, not as a `github_id` column on `users`.
- **Alternatives**: *`users.github_id` column* — one less table and join, but a second provider means a data migration and nullable columns per provider.
- **Consequences**: + new provider = new row type, no schema change. − one extra table / join at login only (not per request).

### ADR-003: Settings as typed columns in `user_settings`
- **Context**: Settings list is small and owned by us.
- **Decision**: 1:1 table, one typed column per setting with DB default and CHECK.
- **Alternatives**: *JSONB blob* — no migration per new setting, but validation and defaults move to app code and drift. *Columns on `users`* — fine too, but mixes profile (overwritten from GitHub each login) with user-owned prefs.
- **Consequences**: + DB enforces validity and defaults, sqlc gives typed Go structs. − new setting = migration (cheap with golang-migrate).

### ADR-004: GitHub App for login + repo access, not an OAuth App with `repo` scope
- **Context**: Next features clone, push and open PRs on user repos. Login must stay GitHub-only.
- **Decision**: One GitHub App. Its user-authorization flow is the login; its installations grant repo access. User tokens are used only at login to sync which installations a user can use (ADR-005); repo work uses installation tokens.
- **Alternatives**:
  - *OAuth App + `repo` scope* — simplest (one token, no install step, no private key), but grants read/write to **every** repo the user can reach, incl. org repos; token never expires; orgs often block OAuth Apps. Too broad for an agent that writes code.
  - *Fine-grained PATs pasted by user* — precise, but bad UX and manual rotation.
- **Consequences**: + per-repo consent, minimal permissions, 1h repo tokens, webhooks, org-admin friendly, commits/PRs show as `<app-slug>[bot]`. − more moving parts: private key, install step, webhook endpoint, refresh-token rotation, installation sync.
- **Commit attribution** (decided 2026-12-21, OSF-23): commits and PRs the backend makes with installation tokens appear as `<app-slug>[bot]`; no user tokens are stored. The token only sets who pushed: git commits must also set the bot as author/committer. The `osf` CLI is out of scope: it runs on the developer's machine with their own git identity and `gh` login. Why: attributing to the user needs stored user tokens, which ADR-005 rejects (no tokens at rest), and background pushes can outlive a user token (expired or revoked by the time a retry runs). Same choice as issue sync: github-issues.md ADR-I05.
- **Revisit attribution when**: factory clone/push work needs per-user attribution, or teams need user-authored commits. Then reconsider ADR-005's stored-token alternative (encrypted tokens + refresh).

### ADR-005: Don't store user tokens; sync installations at login
- **Status**: Accepted 2026-12-17.
- **Context**: The user token's only job is `GET /user/installations` (which installations may this user use). Storing it means encryption key management, refresh-token rotation and a per-user refresh lock.
- **Decision**: Use the token during the login request only. `/github/setup` sends the user through login (instant once authorized), so every install/update re-syncs with a fresh token. Webhooks keep installations and repo lists fresh in between.
- **Alternatives**: *Encrypted tokens + refresh* (original plan) — membership can be re-checked any time, but ~200 lines of crypto/rotation/locking and a key that must never leak with a DB dump.
- **Consequences**: + no tokens at rest, no `TOKEN_ENC_KEY`. − A user removed from an org keeps their `user_installations` link until their next login (sessions last 30d). Today that only lets them allocate org repos to their own projects (metadata).
- **Revisited 2026-12-21 (OSF-24): fresh login chosen, tokens stay unstored.** The original trigger was "factory acts on repos"; the options were a login younger than N hours for write actions, or stored tokens. Factory already writes issues with installation tokens, so the trigger is met.
  - *Session format*: `sess:<sha256(sid)>` → `user_id|login_unix`, set once at login. The sliding TTL refresh doesn't touch it. Values without a login time (older sessions) count as infinitely old, so they stay signed in but need one new login before a repo write.
  - *Gateway*: `/auth/verify` adds `X-Login-Age` (whole seconds; an age, so services need no clock agreement). It doesn't gate: forwardAuth always calls it with GET, so it can't see the real method.
  - *Factory*: `freshLogin` (`factory/internal/api/reauth.go`) answers 403 `reauth_required` when the age is over `REAUTH_MAX_AGE` (default `8h`, the lifetime of a GitHub user token), missing or malformed.
  - *Gated*: user requests that give a project access to a repo or start GitHub work on it: allocate repo, switch issue sync, resync, create issue. New routes that clone, push or open PRs for a user must use it too.
  - *Not gated*: removing a repo (gives access up); board edits of a linked task, which only queue a push for the background syncer; the syncer and webhooks, which have no user session; agents (own port, bearer tokens).
  - *Storefront*: `factory()` in `lib/auth.ts` redirects to `/api/auth/github?next=<current page>`. The user repeats the action after login; it isn't replayed.
  - *Why*: one Redis GET per request as before, nothing at rest, instant revocation. Stored tokens still need key management and refresh rotation.
  - *Limit*: a user removed from an org can still start repo writes until their login is `REAUTH_MAX_AGE` old, and their linked-task edits still sync after that.
- **Revisit when**: that window, or background pushes of a former member's edits, is too loose. Then re-check membership per write, or store tokens as originally planned.

## Risks

| Risk | Mitigation |
|---|---|
| Redis loss logs everyone out | Enable AOF on Redis; acceptable — users just log in again. |
| GitHub outage blocks login | Existing sessions keep working; only new logins fail. |
| User has no public/verified email | `email` nullable; UI must not assume it. |
| GitHub username changes | Keyed on numeric id; `login` refreshed each sign-in. |
| Client secret / App key leak | Env + mounted secret file only, never `NEXT_PUBLIC_*`; rotate in App settings. Key leak = write access to all installs → treat as incident. |
| Stale org membership (ADR-005) | Re-synced every login; user-initiated repo writes need a login younger than `REAUTH_MAX_AGE`. |
| Missed webhook (dev, outage) | Re-sync on each login and on `/github/setup`. |

## Build order

1. ✅ Rewrite migration 000001 → schema above; sqlc queries (`CreateUser`, `CreateIdentity`, `GetUserIDByIdentity`, `GetMe`, `GetUserSettings`, `UpdateUserSettings`).
2. ✅ Gateway: `/auth/github`, callback, session middleware, `/me`, logout.
3. ✅ Gateway: `/me/settings` GET/PATCH.
4. ✅ Gateway: `/github/install`, `/github/setup`, webhook, `/me/installations`, installation sync; App JWT + installation tokens with stdlib (`crypto/rsa`), no GitHub client libs.
5. ✅ Storefront: sign-in link → `/api/auth/github`; server components call `API_URL/me` forwarding the `cookie` header.
