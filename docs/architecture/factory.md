# Factory Service — Design

Status: **Accepted** (2026-12-17). Built: service, Docker, auth via gateway, projects CRUD + repo allocation.
Repo allocation works once the GitHub App is configured (auth.md "GitHub App" settings + `GITHUB_APP_*` env).

## Requirements

Functional
- Project management: a user creates projects and allocates GitHub repos (one or many) to each.
- Only repos the user granted via the GitHub App installation can be allocated.
- Every endpoint requires a signed-in user.

Non-functional
- Same tech as auth-gateway: Go stdlib `net/http`, pgx, sqlc, golang-migrate, air in dev.
- Public at `https://$DOMAIN/api/factory/*` (Traefik strips `/api/factory`).
- No session logic duplicated; auth-gateway stays the only session owner.

Out of scope now (teams: see pipeline.md, project members): the code-generation work itself, events on RabbitMQ.

## Architecture

```mermaid
graph TD
    Browser --> Traefik
    Traefik -- "/" --> Storefront
    Traefik -- "/api" --> Gateway["auth-gateway"]
    Traefik -- "/api/factory (forwardAuth)" --> Factory["factory"]
    Traefik -. "GET /auth/verify (cookie)" .-> Gateway
    Gateway --> Redis[("Redis: sessions")]
    Gateway --> PG[("Postgres")]
    Factory --> PG
```

```mermaid
sequenceDiagram
    participant B as Browser
    participant T as Traefik
    participant G as auth-gateway
    participant F as factory
    B->>T: GET /api/factory/me (sid cookie)
    T->>G: GET /auth/verify (copied headers incl. cookie)
    alt valid session
        G-->>T: 204 X-User-Id, X-Login-Age (+ Set-Cookie sid if TTL refreshed)
        T->>F: GET /me, both headers overwritten from gateway
        F-->>B: 200 {"user_id": ...}
    else
        G-->>B: 401
    end
```

## API (service paths; public URL adds `/api/factory`)

| Method | Path | Auth | Purpose |
|---|---|---|---|
| GET | `/healthz` | – internally; publicly behind forwardAuth | DB ping |
| GET | `/me` | session | `{user_id}`; proves the auth chain |
| GET | `/projects` | session | Own projects, newest first. |
| POST | `/projects` | session | `{"name"}` (1–100 chars, trimmed; unknown fields → 400). 201; 409 if name used. |
| GET | `/projects/{id}` | session | `{project, repos:[{repo_id, full_name, private, installation_id}]}` |
| PATCH | `/projects/{id}` | session | `{"name"}` rename. |
| DELETE | `/projects/{id}` | session | 204. |
| PUT | `/projects/{id}/repos/{github_repo_id}` | fresh login | Allocate, idempotent. 204; 404 if project not yours or repo not granted to you. |
| DELETE | `/projects/{id}/repos/{github_repo_id}` | session | Unallocate. 204 / 404. |

*Fresh login*: a session whose login is at most `REAUTH_MAX_AGE` old (default 8h), else 403 `reauth_required`.
Also on the issue sync routes (github-issues.md): `PATCH /projects/{id}/repos/{repo_id}`, `POST …/resync`, `POST /projects/{id}/tasks/{tid}/issue`.

Gateway adds `GET /auth/verify`: 204 + `X-User-Id` and `X-Login-Age` (seconds since login), or 401.
Another user's project is always 404, never 403.

## Data model

Gateway-owned (gateway migration 000002), filled by its installation sync/webhook:

```sql
CREATE TABLE installation_repos (
    installation_id BIGINT NOT NULL REFERENCES github_installations(id) ON DELETE CASCADE,
    repo_id         BIGINT NOT NULL,
    full_name       TEXT   NOT NULL,
    private         BOOLEAN NOT NULL,
    -- + description, stargazers_count, forks_count, language, languages JSONB
    --   (migration 000004; refreshed on every sync, so as fresh as the last login/webhook)
    PRIMARY KEY (installation_id, repo_id)
);
```

Factory-owned (factory migration 000001):

```sql
CREATE TABLE projects (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id    UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, name)
);

CREATE TABLE project_repos (
    project_id      UUID   NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    github_repo_id  BIGINT NOT NULL,          -- numeric id survives renames/transfers
    installation_id BIGINT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    base_branch     TEXT,                     -- PR base for agent work; NULL = repo default branch (OSF-103)
    PRIMARY KEY (project_id, github_repo_id),
    FOREIGN KEY (installation_id, github_repo_id)
        REFERENCES installation_repos(installation_id, repo_id) ON DELETE CASCADE
);
```

- The composite FK means the DB itself rejects allocating a repo the installation didn't grant; repo removal or uninstall cascades allocations away.
- One repo may be in several projects (default; add `UNIQUE (github_repo_id)` to forbid).
- `AllocateRepo` is one `INSERT … SELECT` joining `projects` (owner), `installation_repos`, `user_installations` (user may use it) and `github_installations` (not suspended).
- `PATCH /projects/{id}/repos/{repo_id}` takes exactly one of `{"issues_sync": bool}` (github-issues.md) or `{"base_branch": string|null}` (owner; fresh login). The branch name must pass git's ref-name rules and be at most 255 bytes; `null` or `""` clears it. Audited as `repo.base_branch`; 404 for non-owners and repos not in the project.

## Security

- Factory has no published port; reachable only via Traefik, so `X-User-Id` always comes from the gateway (forwardAuth's `authResponseHeaders` replaces any client-sent value — verified with a spoofed header). `X-Login-Age` is in the same list, so it can't be spoofed either.
- User-initiated repo writes need a fresh login (auth.md ADR-005): `freshLogin` in `internal/api/reauth.go` wraps the routes marked above. A missing or malformed age is rejected. Enforced here, not in the gateway: forwardAuth hides the method, and the internal token endpoint has no user. Background sync and the agent port don't pass through it.
- forwardAuth calls `/auth/verify` with GET regardless of the original method, so the gateway's cross-origin check never sees writes. Factory wraps its mux in `http.NewCrossOriginProtection` itself.
- Allocating a repo: the client sends only a repo id; installation is derived server-side, and the insert happens only if `user_installations` has (user, installation) and the repo is in that installation's repo list.
- Storefront server code calls `http://factory:8080` directly, so it must first verify the session at the gateway (`/auth/verify`) and pass that `X-User-Id` and `X-Login-Age` — never values from the browser (`storefront/lib/auth.ts` `factory()`).

## Decisions

### ADR-F01: Separate factory service, auth via Traefik forwardAuth
- **Context**: Project management is a new domain; must reuse gateway sessions. ADR-001 already named forwardAuth as the path once a second service exists.
- **Decision**: New Go service `factory`. Traefik router `/api/factory` with middlewares `factory-auth` (forwardAuth → `auth-gateway:8080/auth/verify`, `authResponseHeaders=X-User-Id,X-Login-Age`, `addAuthCookiesToResponse=sid`) and `factory-strip`.
- **Alternatives**: *Module inside auth-gateway* — simplest (no hop, one deploy), but mixes session/identity with product domain; user asked for separate service. *Factory reads Redis sessions itself* — no extra hop, but duplicates session code and couples to the key format (`sha256` hashing, TTL refresh). *JWT* — rejected in ADR-001.
- **Consequences**: + one session owner, factory has no auth code beyond reading a header. − one extra internal HTTP hop + Redis GET per factory request; gateway down ⇒ factory 401/5xx.

### ADR-F02: Shared Postgres database, factory owns its tables
- **Context**: Projects reference users and installations, which live in the gateway's schema.
- **Status**: Accepted 2026-12-17.
- **Decision**: Same database; factory tables FK to `users` / `github_installations`. Factory gets its own migrations dir and a separate golang-migrate table (`x-migrations-table=factory_schema_migrations`), run after the gateway's migrate.
- **Alternatives**: *Separate DB per service* — clean ownership, but no FKs: user/installation deletes must propagate by event (RabbitMQ) and orphans need cleanup jobs. Premature at this size.
- **Consequences**: + cascades for free, joins for authorization checks. − schema coupling: gateway can't rename `users`/`github_installations` columns without checking factory.

### ADR-F03: Repo access via gateway-owned repo lists; tokens from gateway later
- **Status**: Accepted 2026-12-17.
- **Context**: Installation tokens need the App private key; auth.md puts minting in the gateway.
- **Decision**: The gateway stores each installation's granted repos in `installation_repos`. Factory validates allocations by reading it plus `user_installations` — no GitHub calls, no tokens. Once factory must clone/push, add a gateway internal endpoint `POST /internal/installations/{id}/token` (with service-to-service auth).
- **Alternatives**: *Factory holds the App key* — fewer hops, but two places can mint write tokens for every install. *Factory calls GitHub live per allocation* — always fresh, but needs tokens and adds GitHub latency/rate limits to a DB check.
- **Consequences**: + App key in one service; allocation is one SQL statement. − Repo lists can be stale until the next webhook/sync; nothing can be allocated until gateway step 4 ships.

## Risks

| Risk | Mitigation |
|---|---|
| Gateway down ⇒ factory unusable | Same blast radius as login today; healthchecks + restart. |
| Service exposed without Traefik (port published, other container calls it) | No `ports:` on factory; internal callers must forward a verified identity. |
| Route shadowing between `/api` and `/api/factory` | Traefik priority = rule length; factory rule longer. Set explicit `priority` if rules change. |
| Cross-service schema coupling | Factory only reads `users.id` and `github_installations.id`; document as contract. |

## Build order

1. ✅ Skeleton, Dockerfile/air, compose service, `/auth/verify`, forwardAuth, `/me`.
2. ✅ Migrations (`factory-migrate`, table `factory_schema_migrations`) + sqlc for `projects`, `project_repos`; gateway `installation_repos`.
3. ✅ Projects CRUD + repo allocation (`factory/internal/api/api_test.go` covers authz, suspension, cascade).
4. ✅ Gateway fills `installation_repos` (login sync + webhook) — auth.md step 4.
5. ✅ Storefront `/factory` page calls `/api/factory/*`.
