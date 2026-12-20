# Project Files — Design

Status: **Built** (2026-12-20, OSF-5). Builds on OSF-4 (RustFS in the dev stack).

Each project has a file area that every member can use: browse, create folders, upload, download and delete.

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

## Not built

Rename/move, recursive folder delete, previews, quotas, versioning, search, task attachments.
