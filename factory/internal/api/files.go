package api

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	pathpkg "path"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/files"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Project files (docs/architecture/files.md): every member can list, create
// folders, upload, download and delete. The factory proxies all of it, so the
// storage keys never leave this service.

// ponytail: fixed per-file cap, no per-project quota; make it a setting once
// someone needs bigger files or a storage budget.
const maxUpload = 100 << 20

func (s *Server) fileRoutes(mux *http.ServeMux) {
	mux.Handle("GET /projects/{id}/files", requireUser(s.listFiles))
	mux.Handle("GET /projects/{id}/files/content", requireUser(s.downloadFile))
	mux.Handle("PUT /projects/{id}/files", requireUser(s.uploadFile))
	mux.Handle("DELETE /projects/{id}/files", requireUser(s.deleteFile))
	mux.Handle("POST /projects/{id}/folders", requireUser(s.createFolder))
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
		if rc, n, err := s.Files.Open(ctx, project, p); err == nil {
			rc.Close()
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

// downloadFile: ?path=… as an attachment. Files come from the app's own
// origin, so nothing uploaded may ever render as a page (stored XSS):
// generic type, nosniff, attachment, and a sandbox CSP as the backstop.
func (s *Server) downloadFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	p, ok := cleanPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	rc, size, err := s.Files.Open(r.Context(), pid.String(), p)
	if errors.Is(err, files.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer rc.Close()
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": pathpkg.Base(p)}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	h.Set("Cache-Control", "private, no-store")
	h.Set("Content-Length", strconv.FormatInt(size, 10))
	if _, err := io.Copy(w, rc); err != nil {
		slog.Warn("download interrupted", "path", r.URL.Path, "err", err)
	}
}

// deleteFile: ?path=… a file, or an empty folder (409 when not empty).
func (s *Server) deleteFile(w http.ResponseWriter, r *http.Request) {
	pid, ok := s.fileProject(w, r)
	if !ok {
		return
	}
	p, ok := cleanPath(w, r.URL.Query().Get("path"))
	if !ok {
		return
	}
	err := s.tx(r.Context(), func(q *store.Queries) error {
		if err := record(r, q, pid, noTask, "file.delete", map[string]any{"path": p}); err != nil {
			return err
		}
		_, err := s.Files.Delete(r.Context(), pid.String(), p)
		return err
	})
	switch {
	case errors.Is(err, files.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, files.ErrNotEmpty):
		http.Error(w, "folder is not empty", http.StatusConflict)
	case err != nil:
		s.fail(w, r, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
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
