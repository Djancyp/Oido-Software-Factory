package api

import (
	"context"
	"errors"
	"log/slog"
	"mime"
	"net/http"
	pathpkg "path"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/files"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Project files (docs/architecture/files.md): every member can list, create
// folders, upload, download, preview, move and delete, and attach files to
// tasks. The factory proxies all of it, so the storage keys never leave this
// service.

// ponytail: fixed per-file cap, no per-project quota; make it a setting once
// someone needs bigger files or a storage budget.
const maxUpload = 100 << 20

func (s *Server) fileRoutes(mux *http.ServeMux) {
	mux.Handle("GET /projects/{id}/files", requireUser(s.listFiles))
	mux.Handle("GET /projects/{id}/files/content", requireUser(s.downloadFile))
	mux.Handle("PUT /projects/{id}/files", requireUser(s.uploadFile))
	mux.Handle("DELETE /projects/{id}/files", requireUser(s.deleteFile))
	mux.Handle("POST /projects/{id}/folders", requireUser(s.createFolder))
	mux.Handle("POST /projects/{id}/files/move", requireUser(s.moveFile))
	mux.Handle("GET /projects/{id}/files/stat", requireUser(s.statFile))
	mux.Handle("POST /projects/{id}/tasks/{tid}/attachments", requireUser(s.attachFile))
	mux.Handle("DELETE /projects/{id}/tasks/{tid}/attachments", requireUser(s.detachFile))
}

// fileProject: 503 without storage, 404 unless the user is a member.
func (s *Server) fileProject(w http.ResponseWriter, r *http.Request) (pgtype.UUID, bool) {
	if s.Files == nil {
		http.Error(w, "file storage isn't configured on this server", http.StatusServiceUnavailable)
		return pgtype.UUID{}, false
	}
	pid, ok := pathUUID(w, r)
	if !ok {
		return pid, false
	}
	_, err := s.Q.GetProject(r.Context(), store.GetProjectParams{ID: pid, UserID: userID(r.Context())})
	return pid, !s.writeErr(w, r, err)
}

func cleanPath(w http.ResponseWriter, p string) (string, bool) {
	p, err := files.CleanPath(p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	return p, true
}

// listFiles: ?prefix=a/b (empty = top level) → {prefix, folders, files}.
func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	dir := r.URL.Query().Get("prefix")
	if dir != "" && dir != "/" {
		if dir, ok = cleanPath(w, dir); !ok {
			return
		}
	} else {
		dir = ""
	}
	folders, list, err := s.Files.List(r.Context(), pid.String(), dir)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"prefix": dir, "folders": folders, "files": list})
}

var errExists = errors.New("exists")

// createFolder: {"path": "a/b"}. Parents need no markers of their own.
func (s *Server) createFolder(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	var b struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &b) {
		return
	}
	p, ok := cleanPath(w, b.Path)
	if !ok {
		return
	}
	err := s.tx(r.Context(), func(q *store.Queries) error {
		if err := record(r, q, pid, noTask, "folder.create", map[string]any{"path": p}); err != nil {
			return err
		}
		made, err := s.Files.MakeFolder(r.Context(), pid.String(), p)
		if err == nil && !made {
			err = errExists
		}
		return err
	})
	if errors.Is(err, errExists) {
		http.Error(w, "folder already exists", http.StatusConflict)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, files.Entry{Name: pathpkg.Base(p), Path: p})
}

// uploadFile: PUT ?path=a/b.txt[&overwrite=1], the raw file as the body.
// Stored first, recorded after: a 100 MiB upload must not hold a DB
// connection. A failed record removes the file again.
func (s *Server) uploadFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	p, ok := cleanPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	if r.ContentLength > maxUpload {
		http.Error(w, "file is larger than 100 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	ctx, project := r.Context(), pid.String()
	// ponytail: check-then-put, so two simultaneous uploads of one new name
	// can both win (last write stays); use conditional PUT if that matters.
	if r.URL.Query().Get("overwrite") != "1" {
		exists, err := s.Files.FileExists(ctx, project, p)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if exists {
			http.Error(w, "a file with that name already exists", http.StatusConflict)
			return
		}
	}
	ct := r.Header.Get("Content-Type")
	if _, _, err := mime.ParseMediaType(ct); err != nil {
		ct = "application/octet-stream"
	}
	size := r.ContentLength // -1 when unknown (chunked)
	err := s.Files.Put(ctx, project, p, http.MaxBytesReader(w, r.Body, maxUpload), size, ct)
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		http.Error(w, "file is larger than 100 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if size < 0 { // chunked: ask storage what arrived
		if n, err := s.Files.Stat(ctx, project, p); err == nil {
			size = n
		}
	}
	err = s.tx(ctx, func(q *store.Queries) error {
		return record(r, q, pid, noTask, "file.upload", map[string]any{"path": p, "size": size})
	})
	if err != nil {
		if _, derr := s.Files.Delete(context.WithoutCancel(ctx), project, p); derr != nil {
			slog.Error("unrecorded upload left in storage", "project", project, "path", p, "err", derr)
		}
		s.fail(w, r, err)
		return
	}
	now := time.Now().UTC()
	writeJSON(w, http.StatusCreated, files.Entry{Name: pathpkg.Base(p), Path: p, Size: size, Modified: &now})
}

// previewTypes: what ?inline=1 may serve, chosen by extension, never by the
// type the uploader sent (stored XSS, files.md ADR-F3). No SVG, no HTML.
var previewTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif",
	".webp": "image/webp", ".avif": "image/avif",
	".mp4": "video/mp4", ".webm": "video/webm",
	".mp3": "audio/mpeg", ".ogg": "audio/ogg", ".wav": "audio/wav",
	".pdf": "application/pdf",
}

var textExts = strings.Fields(".txt .md .log .csv .json .yaml .yml .toml .go .js .ts .py .rs .sql .sh")

func previewType(p string) string {
	ext := strings.ToLower(pathpkg.Ext(p))
	if slices.Contains(textExts, ext) {
		return "text/plain; charset=utf-8"
	}
	return previewTypes[ext]
}

// downloadFile: ?path=… as an attachment; ?inline=1 previews it when its
// extension allows (previewType). Files come from the app's own origin, so
// nothing uploaded may ever render as a page: nosniff, and a sandbox CSP as
// the backstop.
func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	p, ok := cleanPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	s.serveFile(w, r, pid.String(), p, r.URL.Query().Get("inline") == "1", "")
}

// serveFile streams a stored file, with Range support (video seeking,
// resumed downloads). missing is the 404 body when storage lacks it ("" for
// the default).
func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, project, p string, inline bool, missing string) {
	obj, _, mod, err := s.Files.Open(r.Context(), project, p)
	if errors.Is(err, files.ErrNotFound) {
		if missing == "" {
			http.NotFound(w, r)
		} else {
			http.Error(w, missing, http.StatusNotFound)
		}
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer obj.Close()
	ct, disp := "application/octet-stream", "attachment"
	if t := previewType(p); inline && t != "" {
		ct, disp = t, "inline"
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": pathpkg.Base(p)}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", mod, obj)
}

// deleteFile: ?path=… a file, or an empty folder (409 when not empty);
// &recursive=1 deletes the folder with everything in it. Attachments of what
// was deleted go with it.
func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	p, ok := cleanPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	ctx, project := r.Context(), pid.String()
	err := s.tx(ctx, func(q *store.Queries) error {
		if r.URL.Query().Get("recursive") == "1" {
			if _, err := q.DetachUnder(ctx, store.DetachUnderParams{ProjectID: pid, Path: p}); err != nil {
				return err
			}
			n, err := s.Files.DeleteTree(ctx, project, p)
			if err != nil {
				return err
			}
			return record(r, q, pid, noTask, "folder.delete", map[string]any{"path": p, "files": n})
		}
		if err := record(r, q, pid, noTask, "file.delete", map[string]any{"path": p}); err != nil {
			return err
		}
		if _, err := q.DetachPath(ctx, store.DetachPathParams{ProjectID: pid, Path: p}); err != nil {
			return err
		}
		_, err := s.Files.Delete(ctx, project, p)
		return err
	})
	switch {
	case errors.Is(err, files.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, files.ErrNotEmpty):
		http.Error(w, "folder is not empty", http.StatusConflict)
	case errors.Is(err, files.ErrTooMany):
		http.Error(w, "the folder holds more than 10,000 files: delete subfolders first", http.StatusConflict)
	case err != nil:
		s.fail(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// statFile: ?path=… → {files, attached, too_many}: what a recursive delete
// would take, for its confirmation.
func (s *Server) statFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	p, ok := cleanPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	_, n, err := s.Files.Tree(r.Context(), pid.String(), p)
	tooMany := errors.Is(err, files.ErrTooMany)
	switch {
	case errors.Is(err, files.ErrNotFound):
		http.NotFound(w, r)
		return
	case err != nil && !tooMany:
		s.fail(w, r, err)
		return
	}
	attached, err := s.Q.CountAttachedUnder(r.Context(), store.CountAttachedUnderParams{ProjectID: pid, Path: p})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": n, "attached": attached, "too_many": tooMany})
}

// moveFile: {"from","to"} renames or moves a file or a folder. Attachments
// follow in the commit step (files.md ADR-F1).
func (s *Server) moveFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	var b struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if !decode(w, r, &b) {
		return
	}
	from, ok := cleanPath(w, b.From)
	if !ok {
		return
	}
	to, ok := cleanPath(w, b.To)
	if !ok {
		return
	}
	ctx := r.Context()
	n, err := s.Files.Move(ctx, pid.String(), from, to, func(n int) error {
		return s.tx(ctx, func(q *store.Queries) error {
			if err := record(r, q, pid, noTask, "file.move", map[string]any{"from": from, "to": to, "files": n}); err != nil {
				return err
			}
			if _, err := q.DetachUnder(ctx, store.DetachUnderParams{ProjectID: pid, Path: to}); err != nil {
				return err
			}
			_, err := q.MoveAttachments(ctx, store.MoveAttachmentsParams{ProjectID: pid, FromPath: from, ToPath: to})
			return err
		})
	})
	switch {
	case errors.Is(err, files.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, files.ErrExists):
		http.Error(w, "something with that name already exists", http.StatusConflict)
	case errors.Is(err, files.ErrTooMany):
		http.Error(w, "the folder holds more than 10,000 files: move subfolders first", http.StatusConflict)
	case errors.Is(err, files.ErrInto), errors.Is(err, files.ErrTooLong):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		s.fail(w, r, err)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"path": to, "files": n})
	}
}

// ---- task attachments (files.md ADR-F2)

type attachmentJSON struct {
	Path     string             `json:"path"`
	Name     string             `json:"name"`
	Size     int64              `json:"size"`
	Missing  bool               `json:"missing,omitempty"` // removed behind the API's back
	Attached pgtype.Timestamptz `json:"attached_at"`
}

// attachments lists a task's files with their sizes; nil without storage.
// ponytail: one stat per attachment; batch them if tasks grow long lists.
func (s *Server) attachments(ctx context.Context, project string, tid pgtype.UUID) ([]attachmentJSON, error) {
	if s.Files == nil {
		return nil, nil
	}
	rows, err := s.Q.ListTaskAttachments(ctx, tid)
	if err != nil {
		return nil, err
	}
	out := make([]attachmentJSON, len(rows))
	for i, a := range rows {
		out[i] = attachmentJSON{Path: a.Path, Name: pathpkg.Base(a.Path), Attached: a.CreatedAt}
		size, err := s.Files.Stat(ctx, project, a.Path)
		switch {
		case errors.Is(err, files.ErrNotFound):
			out[i].Missing = true
		case err != nil:
			return nil, err
		}
		out[i].Size = size
	}
	return out, nil
}

// claimAttachment is one entry of a claim's attachments.
type claimAttachment struct {
	Path    string `json:"path"`
	Size    int64  `json:"size"`              // 0 when unknown (no storage, stat failed)
	Missing bool   `json:"missing,omitempty"` // attached, but gone from storage
}

// claimAttachments sizes a claim's attachments. Never fails: without storage,
// or when a stat errors, the path is listed with size 0 so the claim stands.
// ponytail: one stat per attachment; parallelise if claims get slow.
func (s *Server) claimAttachments(ctx context.Context, project string, paths []string) []claimAttachment {
	out := make([]claimAttachment, len(paths))
	for i, p := range paths {
		out[i].Path = p
		if s.Files == nil {
			continue
		}
		size, err := s.Files.Stat(ctx, project, p)
		switch {
		case errors.Is(err, files.ErrNotFound):
			out[i].Missing = true
		case err != nil:
			slog.WarnContext(ctx, "claim: stat attachment", "path", p, "err", err)
		default:
			out[i].Size = size
		}
	}
	return out
}

// attachFile: {"path"} attaches an existing project file. 409 if attached.
func (s *Server) attachFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	tid, ok := pathID(w, r, "tid")
	if !ok {
		return
	}
	var b struct {
		Path string `json:"path"`
	}
	if !decode(w, r, &b) {
		return
	}
	p, ok := cleanPath(w, b.Path)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := s.Q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); s.boardErr(w, r, err, "") {
		return
	}
	size, err := s.Files.Stat(ctx, pid.String(), p)
	if errors.Is(err, files.ErrNotFound) {
		http.Error(w, "no such file", http.StatusNotFound)
		return
	} else if err != nil {
		s.fail(w, r, err)
		return
	}
	n, err := s.recordedRows(r, pid, tid, "task.attach", map[string]any{"path": p}, func(q *store.Queries) (int64, error) {
		return q.AttachFile(ctx, store.AttachFileParams{ProjectID: pid, TaskID: tid, Path: p})
	})
	switch {
	case err != nil:
		s.boardErr(w, r, err, "")
	case n == 0:
		http.Error(w, "already attached", http.StatusConflict)
	default:
		writeJSON(w, http.StatusCreated, attachmentJSON{Path: p, Name: pathpkg.Base(p), Size: size,
			Attached: pgtype.Timestamptz{Time: time.Now().UTC(), Valid: true}})
	}
}

// detachFile: ?path=… detaches; the file itself stays.
func (s *Server) detachFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	tid, ok := pathID(w, r, "tid")
	if !ok {
		return
	}
	p, ok := cleanPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	n, err := s.recordedRows(r, pid, tid, "task.detach", map[string]any{"path": p}, func(q *store.Queries) (int64, error) {
		return q.DetachFile(r.Context(), store.DetachFileParams{ProjectID: pid, TaskID: tid, Path: p})
	})
	s.writeRows(w, r, n, err)
}

// removeProjectFiles runs after a project is deleted; best effort.
func (s *Server) removeProjectFiles(ctx context.Context, pid pgtype.UUID) {
	if s.Files == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := s.Files.RemoveProject(ctx, pid.String()); err != nil {
		slog.Error("deleted project's files not removed", "project", pid.String(), "err", err)
	}
}
