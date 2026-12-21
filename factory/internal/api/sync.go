package api

// GitHub issue sync endpoints (docs/architecture/github-issues.md).

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/github"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/syncer"
)

func (s *Server) syncRoutes(mux *http.ServeMux) {
	mux.Handle("PATCH /projects/{id}/repos/{repo_id}", requireUser(s.freshLogin(s.setIssuesSync)))
	mux.Handle("POST /projects/{id}/repos/{repo_id}/resync", requireUser(s.freshLogin(s.resync)))
	mux.Handle("POST /projects/{id}/tasks/{tid}/issue", requireUser(s.freshLogin(s.createIssue)))
}

type linkJSON struct {
	Repo      string `json:"repo"`
	Number    int32  `json:"number"`
	URL       string `json:"url"`
	PushError string `json:"push_error,omitempty"`
}

func toLink(fullName string, number int32, pushErr pgtype.Text) *linkJSON {
	return &linkJSON{
		Repo: fullName, Number: number, PushError: pushErr.String,
		URL: "https://github.com/" + fullName + "/issues/" + itoa(number),
	}
}

func (s *Server) syncOff(w http.ResponseWriter) bool {
	if s.Sync == nil {
		http.Error(w, "GitHub issue sync isn't configured on this server", http.StatusServiceUnavailable)
		return true
	}
	return false
}

// setIssuesSync: {"issues_sync": bool}. On → 202, a full reconcile imports
// open issues shortly. Off → links removed, tasks stay. 409: another project
// already syncs this repo (ADR-I04).
func (s *Server) setIssuesSync(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	repoID, ok := pathRepoID(w, r)
	if !ok || s.syncOff(w) {
		return
	}
	var b struct {
		IssuesSync *bool `json:"issues_sync"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.IssuesSync == nil {
		http.Error(w, "issues_sync required", http.StatusBadRequest)
		return
	}
	err := s.inProject(r, pid, func(q *store.Queries) error {
		if _, err := q.SetIssuesSync(r.Context(), store.SetIssuesSyncParams{
			Enabled: *b.IssuesSync, ProjectID: pid, OwnerID: userID(r.Context()), RepoID: repoID,
		}); err != nil {
			return err
		}
		if !*b.IssuesSync {
			if err := q.DeleteRepoLinks(r.Context(), store.DeleteRepoLinksParams{ProjectID: pid, GithubRepoID: repoID}); err != nil {
				return err
			}
		}
		return record(r, q, pid, noTask, "repo.issues_sync", map[string]any{"repo_id": repoID, "enabled": *b.IssuesSync})
	})
	if s.boardErr(w, r, err, "another project already syncs this repository's issues") {
		return
	}
	s.Sync.Kick()
	if *b.IssuesSync {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) resync(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	repoID, ok := pathRepoID(w, r)
	if !ok || s.syncOff(w) {
		return
	}
	n, err := s.recordedRows(r, pid, noTask, "repo.resync", map[string]any{"repo_id": repoID}, func(q *store.Queries) (int64, error) {
		return q.RequestReconcileOwned(r.Context(), store.RequestReconcileOwnedParams{ID: pid, UserID: userID(r.Context()), GithubRepoID: repoID})
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	if n == 0 {
		http.NotFound(w, r) // not yours, not in the project, or sync off
		return
	}
	s.Sync.Kick()
	w.WriteHeader(http.StatusAccepted)
}

// createIssue: {"repo_id": n} → 201 {github: link}. Synchronous: the user
// waits for GitHub, and errors come back directly.
func (s *Server) createIssue(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok || s.syncOff(w) {
		return
	}
	var b struct {
		RepoID int64 `json:"repo_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	is, err := s.Sync.CreateIssue(r.Context(), userID(r.Context()), pid, tid, b.RepoID)
	switch {
	case errors.Is(err, syncer.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, syncer.ErrLinked), errors.Is(err, syncer.ErrSyncOff):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, syncer.ErrTooLongBody):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, github.ErrNoInstallation) || github.Status(err) != 0:
		http.Error(w, "GitHub refused: "+err.Error(), http.StatusBadGateway)
	case err != nil:
		s.fail(w, r, err)
	default:
		info, err := s.Q.GetTaskLinkInfo(r.Context(), tid)
		if s.boardErr(w, r, err, "") {
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"github": toLink(info.FullName, info.IssueNumber, info.PushError), "html_url": is.HTMLURL})
	}
}

// taskLink returns the task's GitHub link, or nil.
func (s *Server) taskLink(r *http.Request, tid pgtype.UUID) (*linkJSON, error) {
	info, err := s.Q.GetTaskLinkInfo(r.Context(), tid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toLink(info.FullName, info.IssueNumber, info.PushError), nil
}

func itoa(n int32) string { return strconv.Itoa(int(n)) }
