# Project Files — Design

Status: **Built** (2026-12-20, OSF-5); phase 2 **Built** (2026-12-21). Builds on OSF-4 (RustFS in the dev stack).

Each project has a file area that every member can use: browse, create folders, upload, download, preview, rename/move and delete, and attach files to tasks.

## Storage layout

- One S3 bucket (`S3_BUCKET`, default `oido-files`, created at startup). RustFS in dev; any S3-compatible server works.
- Keys are `projects/{project_id}/{path}`. A folder is a zero-byte marker `{path}/`. A folder also exists while anything sits under it, marker or not.
- Listing uses delimiter `/`, so subfolders come back as common prefixes.
- Deleting a project removes its prefix after the DB delete commits. This is best effort: a failure is logged and the request still succeeds.

## Access

- The factory proxies every request: browser → Traefik `/api/factory/projects/{id}/…` (forwardAuth session) → factory → S3. Storage keys never leave the factory, and RustFS has no public route.
- Every route checks membership (`GetProject`); non-members get 404, the same as everywhere else.
- `files.CleanPath` validates client paths at the trust boundary:
  - relative and 1–512 bytes
  - no empty, `.` or `..` segments
  - no backslash or control characters
  - segments of at most 255 bytes

  The server adds the project prefix itself.
- Downloads are always `Content-Disposition: attachment` with `application/octet-stream`, `nosniff` and `Content-Security-Policy: sandbox`. Files are served from the app's own origin, so an uploaded HTML/SVG must never render (stored XSS).

## API (factory paths; public under `/api/factory`)

| Route | Does |
|---|---|
| `GET /projects/{id}/files?prefix=a/b` | `{prefix, folders:[{name,path}], files:[{name,path,size,modified}]}` |
| `POST /projects/{id}/folders` `{path}` | Creates a folder; 409 if it exists |
| `PUT /projects/{id}/files?path=…[&overwrite=1]` | Raw body. 413 over 100 MiB, 409 if the name exists |
| `GET /projects/{id}/files/content?path=…` | Download (attachment) |
| `DELETE /projects/{id}/files?path=…` | A file, or an empty folder (409 if not empty) |

No storage configured (`S3_ENDPOINT` unset) → 503, and the page says so.

## Decisions

- **Proxy, not presigned URLs.** Presigning would need RustFS reachable from browsers (a route plus CORS) and puts authorization in URL expiry. Proxying keeps one auth path; the cost is that upload bandwidth goes through the factory.
- **Upload first, record after.** Recording happens in a short transaction once the object is stored, so a 100 MiB upload doesn't hold a DB connection. If recording fails, the object is deleted again. Folder create and delete record first and roll back if storage fails.
- **Streaming with a fixed part size** (16 MiB). For an unknown-length (chunked) body, minio-go would otherwise size its buffers for a 5 TiB object.
- **Known limits** (`ponytail:` in files.go):
  - a fixed 100 MiB per-file cap and no quota
  - check-then-put for name conflicts, so two simultaneous uploads of one new name both succeed and the last one stays

## Phase 2 — rename/move, recursive delete, previews, task attachments

Status: **Built** (2026-12-21).

### Requirements

Functional:
- **Rename / move** a file or a folder (with everything in it) to a new path in the same project. 409 if the target exists. A folder can't move into itself.
- **Recursive delete**: delete a folder and everything under it. The UI shows how many files will go and how many are attached to tasks, and asks for confirmation.
- **Previews**: images, video, audio, PDF and plain text open in a dialog on the Files page and in the task sheet. Everything else stays download-only.
- **Task attachments**: a task lists project files. In the task sheet you can attach an existing file (picker), upload and attach (stored under `tasks/{KEY}-{n}/`), detach, preview and download. A coding agent's claim lists the attachments and can download them.

Non-functional:
- No new service or infra. Same proxy and auth path as phase 1.
- Security: previews must not open a stored-XSS hole (see ADR-F3). Agents read only the attachments of a task they hold a claim on.
- No data loss on partial failure. A failed move may leave duplicate objects, never missing ones.
- Moves and recursive deletes are capped at 10 000 objects per request (`ponytail:`), so one request stays bounded.

```mermaid
graph TD
    B["Browser: Files page / task sheet"] -- "server actions: move, delete, attach" --> SF["Storefront"]
    B -- "PUT upload, GET content?inline=1 (Traefik session)" --> F["factory"]
    SF --> F
    A["osf agent (token)"] -- "GET /agent/claims/{tid}/attachments/content?path=" --> F
    F --> S3[("RustFS<br/>projects/{id}/…")]
    F --> PG[("Postgres<br/>task_attachments, audit")]
```

### API additions

| Route | Does |
|---|---|
| `POST /projects/{id}/files/move` `{from, to}` | Moves a file or folder; attachment paths follow. 409 if `to` exists, 400 for a move into itself, 409 over 10 000 objects |
| `DELETE /projects/{id}/files?path=…&recursive=1` | Deletes the folder and everything under it, and drops attachments under it |
| `GET /projects/{id}/files/stat?path=…` | `{files, attached, too_many}`: what a delete would take, for its confirmation |
| `GET /projects/{id}/files/content?path=…&inline=1` | Inline with an allow-listed type when the extension is previewable (ADR-F3), else attachment as before. Range requests work for both (`http.ServeContent`) |
| task GET gains `attachments: [{path, name, size, missing, attached_at}]` | `[]` when there are none, `null` without file storage |
| `POST /projects/{id}/tasks/{tid}/attachments` `{path}` | Attaches an existing file. 404 if the file doesn't exist, 409 if it is already attached |
| `DELETE /projects/{id}/tasks/{tid}/attachments?path=…` | Detaches the file. The file itself stays |
| agent: claim JSON gains `attachments: [{path, size, missing}]` | Lists the claimed task's attachments, `[]` when none. Sizes are read after the claim commits; without storage, or if a stat fails, the path is listed with size 0 and the claim still succeeds. `missing`: attached but removed from storage |
| agent: `GET /agent/claims/{tid}/attachments/content?path=…` | Downloads an attachment. Only while the token holds the claim, and only paths attached to that task. A missing file is a 404 saying it was removed from project storage |
| agent: `POST /agent/tasks` gains `attachments: [path]` (≤20) | Attaches each path to the filed follow-up. Needs `from`, and every path must already be attached to `from`; otherwise 400 and nothing is filed. Paths must be clean (`files.CleanPath`, never rewritten); duplicates collapse. Listed in the `agent.file` audit detail. No storage call |
| agent: refine `complete` `split[].attachments: [path]` (≤20 each) | The same for each split part, with the refined (claimed) task as the parent. One bad path rejects the whole hand-back |

`task_attachments (project_id, task_id, path, created_at, PRIMARY KEY (task_id, path))`, with FK `(project_id, task_id) → tasks ON DELETE CASCADE` and an index on `(project_id, path)`. Prefix matches use `starts_with`, not `LIKE`: paths may hold `%` and `_`.

### ADR-F1: Move = copy, commit, then delete the sources

- **Context.** S3 has no rename. A folder is N keys, and attachments point at paths in Postgres. Neither S3 nor the DB can join one transaction.
- **Decision.**
  1. List the source keys (cap 10 000) and check that the target prefix is empty.
  2. `CopyObject` each key to the target. Server-side, so the bytes don't pass through the factory.
  3. In one transaction, record `file.move`, drop stale attachment rows at the target, and rewrite `task_attachments.path` at `from` or under `from/`.
  4. After the commit, `RemoveObjects` the sources.
  - If step 2 or 3 fails, the copies are deleted (best effort). If step 4 fails, the error is logged and the duplicates stay.
- **Alternatives.**
  - *A DB file index with immutable object keys* (path only in Postgres): rename becomes an `UPDATE` and is atomic. But it re-platforms phase 1 (migrate every object, and the DB becomes the listing source). Too much for this need. Revisit it with versioning or search.
  - *Delete before commit*: a DB failure would lose data. Rejected.
- **Consequences.** A crash between commit and cleanup leaves duplicate files at the old path. They are visible, so a user can delete them, and nothing is lost. An upload into a folder that is moving at that moment can land at the old path. That is acceptable and documented.

### ADR-F2: Attachments reference paths, not copies

- **Decision.** An attachment is a row `(task, path)`. Moves rewrite it (F1) and deletes drop it in the same transaction as the audit record. If a file is removed outside the API (for example in the RustFS console), the row stays and the UI shows *missing*.
- **Alternatives.** *Copy the file into a task-owned area*: no coupling, but storage doubles and edits don't follow. *An FK to a file table*: needs F1's rejected index.
- **Consequences.** Deleting an attached file needs a warning, which the stat route gives. A file attached to several tasks has one copy.

### ADR-F3: Previews by an extension allow-list, never by the stored Content-Type

- **Context.** Files are served from the app's own origin. The uploader chooses the Content-Type, so trusting it is stored XSS.
- **Decision.** With `inline=1`, the factory maps the **extension** through a fixed table:
  - images: `png jpg jpeg gif webp avif`
  - video: `mp4 webm`
  - audio: `mp3 ogg wav`
  - PDF: `pdf`
  - text: `txt md log csv json yaml yml toml go js ts py rs sql sh` → `text/plain; charset=utf-8`

  It sends `inline` with that type, plus `nosniff` and `CSP: sandbox`. Anything else, including SVG and HTML, falls back to the phase-1 attachment response. The UI renders images and media with `<img>`/`<video>`/`<audio>` and text by fetching the first 1 MiB into a `<pre>`. PDF opens in a new tab.
- **Alternatives.**
  - *A separate preview origin* (`files.` subdomain): the strongest isolation, but it needs a new route, cookies and DNS.
  - *Server-side thumbnails*: needs an image pipeline. Neither is needed yet.
- **Verified.** Chrome's PDF viewer renders under `CSP: sandbox` (2026-12-21). If a browser refuses it, PDF falls back to download; the sandbox is never dropped. The UI keeps a copy of the extension table (`file-preview.tsx`) to decide what to offer: change both together.

### ADR-F4: Agents read attachments through their claim

- **Decision.** The download route is on the agent port and is keyed by claim. The token must hold a live claim on `{tid}`, and the path must be in that task's `task_attachments`. The brief lists the attachments. `osf attachment <path>` and the MCP tool `get_attachment` save one to `.osf/attachments/{KEY}/{path}`, and refuse paths that would leave that folder. `get_attachment` also returns the saved path and size. Text files whose extension is on the ADR-F3 list come back inline, fenced as data, when they are at most 64 KiB and valid UTF-8. PNG, JPEG, GIF and WebP images of at most 1 MiB come back as an MCP image block. Any other file is returned as its path only.
- **Carrying attachments on (OSF-110).** An agent can pass its claim's attachments to the follow-ups (`file_task`, `osf file`'s route) and split parts (`complete`, `refine_bulk`) it files, by explicit path. Only paths already attached to the parent task (the `from` task, or the refined one) are accepted, checked against `task_attachments` in the filing transaction. So no new read power, no storage call (it works with storage down), and a bad path files nothing. osf checks the held claim's attachments first for a clear error. Not built: an inherit-all shortcut, and agents uploading files they produce (logs, screenshots), which needs an upload route on the agent port with its own quota and size design.
- **Alternative.** *Full project file read for any token*: simpler, but it widens a stolen token's blast radius from one task to the whole project's files.

### Risks

| Risk | Mitigation |
|---|---|
| Partial move leaves duplicates | Sources are deleted only after the commit. Logged. Visible to the user |
| A large folder move ties up a request | 10 000-object cap. Server-side copy |
| Preview XSS | Extension allow-list, never the stored type. Sandbox CSP and nosniff kept |
| Concurrent move and upload | Documented: the upload lands at the old path |
| Agent exfiltration | Claim-scoped, attachment-only route |

## Not built

Quotas, versioning, search, thumbnails, drag-and-drop move.
