package api

// Worktree report (agent-runner.md): the factory never reads repos (ADR-P02),
// so osf run tells it the state of each ticket's worktree. A heartbeat may
// carry the claim's worktree; worktrees kept after a failure are reported as
// orphans at osf run's start. Names and counts only, never file contents.

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// maxWorktreeBytes caps a worktree report (the heartbeat's field, or the
// whole POST /agent/worktrees body).
const maxWorktreeBytes = 2 << 10

var headRe = regexp.MustCompile(`^[0-9a-f]{7,64}$`) // SHA-1 or SHA-256 repos

// worktreeReport: a heartbeat's worktree field, stored as sent (re-encoded)
// in task_claims.worktree.
type worktreeReport struct {
	Path      string    `json:"path"`
	Branch    string    `json:"branch"`   // "" = detached HEAD
	HeadSHA   string    `json:"head_sha"` // "" = no commit yet
	Ahead     int       `json:"ahead"`    // commits on HEAD not on the PR base
	Behind    int       `json:"behind"`   // commits on the PR base not on HEAD
	Dirty     bool      `json:"dirty"`    // uncommitted or untracked changes
	UpdatedAt time.Time `json:"updated_at"`
}

// plainText: no control characters (a path or branch is one line).
func plainText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

func validPath(p string) string {
	if !runeLen(p, 1, 500) || !plainText(p) {
		return "path must be 1-500 characters on one line"
	}
	return ""
}

func validBranch(b string) string {
	if !runeLen(b, 0, 255) || !plainText(b) {
		return "branch must be at most 255 characters on one line"
	}
	return ""
}

func validCount(name string, n int) string {
	if n < 0 || n > 1_000_000 {
		return name + " must be 0-1000000"
	}
	return ""
}

func (wt worktreeReport) validate() string {
	switch {
	case validPath(wt.Path) != "":
		return "worktree." + validPath(wt.Path)
	case validBranch(wt.Branch) != "":
		return "worktree." + validBranch(wt.Branch)
	case wt.HeadSHA != "" && !headRe.MatchString(wt.HeadSHA):
		return "worktree.head_sha must be a lowercase hex commit SHA"
	case validCount("ahead", wt.Ahead) != "":
		return "worktree." + validCount("ahead", wt.Ahead)
	case validCount("behind", wt.Behind) != "":
		return "worktree." + validCount("behind", wt.Behind)
	case wt.UpdatedAt.IsZero():
		return "worktree.updated_at is required (RFC 3339)"
	}
	return ""
}

// parseWorktree checks a heartbeat's raw worktree field and returns what to
// store: nil when none was sent (or null), else the re-encoded report. A
// non-empty msg is the 400.
func parseWorktree(raw json.RawMessage) (json.RawMessage, string) {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, ""
	}
	if len(raw) > maxWorktreeBytes {
		return nil, "worktree must be at most 2 KB"
	}
	var wt worktreeReport
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&wt); err != nil {
		return nil, "worktree: " + strings.TrimPrefix(err.Error(), "json: ")
	}
	if msg := wt.validate(); msg != "" {
		return nil, msg
	}
	wt.UpdatedAt = wt.UpdatedAt.UTC()
	out, _ := json.Marshal(wt)
	return out, ""
}

// decodeSmall is decode with a body cap of n bytes; over it is a 400 that
// says so.
func decodeSmall(w http.ResponseWriter, r *http.Request, v any, n int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, n))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			badRequest(w, "body must be at most 2 KB")
		} else {
			badRequest(w, "invalid JSON body")
		}
		return false
	}
	return true
}

// agentTaskByKey: the task id of key ("OSF-9") in the agent's project; ok
// false has answered 404.
func (s *Server) agentTaskByKey(w http.ResponseWriter, r *http.Request, key string) (store.AgentTokenByHashRow, pgtype.UUID, bool) {
	ag := agentOf(r.Context())
	var id pgtype.UUID
	p, err := s.Q.ProjectKeyByID(r.Context(), ag.ProjectID)
	if s.writeErr(w, r, err) {
		return ag, id, false
	}
	n, ok := keyNumber(p, strings.ToUpper(strings.TrimSpace(key)))
	if !ok {
		http.Error(w, "key is not a ticket of this project", http.StatusNotFound)
		return ag, id, false
	}
	id, err = s.Q.TaskIDByNumber(r.Context(), store.TaskIDByNumberParams{ProjectID: ag.ProjectID, Number: n})
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "key is not a ticket of this project", http.StatusNotFound)
		return ag, id, false
	} else if s.writeErr(w, r, err) {
		return ag, id, false
	}
	return ag, id, true
}

// postWorktree: POST /agent/worktrees {key, path, branch, ahead, dirty,
// reason}, a worktree osf run kept (unpushed work). Reported again it
// refreshes the one row. 204.
func (s *Server) postWorktree(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Key    string `json:"key"`
		Path   string `json:"path"`
		Branch string `json:"branch"`
		Ahead  int    `json:"ahead"`
		Dirty  bool   `json:"dirty"`
		Reason string `json:"reason"`
	}
	if !decodeSmall(w, r, &b, maxWorktreeBytes) {
		return
	}
	b.Reason = strings.TrimSpace(b.Reason)
	switch {
	case badRequest(w, validPath(b.Path)), badRequest(w, validBranch(b.Branch)), badRequest(w, validCount("ahead", b.Ahead)):
		return
	case !runeLen(b.Reason, 1, 200) || !plainText(b.Reason):
		badRequest(w, "reason must be 1-200 characters on one line")
		return
	}
	ag, tid, ok := s.agentTaskByKey(w, r, b.Key)
	if !ok {
		return
	}
	err := s.Q.UpsertAgentWorktree(r.Context(), store.UpsertAgentWorktreeParams{
		TokenID: ag.ID, TaskID: tid, ProjectID: ag.ProjectID,
		Path: b.Path, Branch: b.Branch, Ahead: int32(b.Ahead), Dirty: b.Dirty, Reason: b.Reason,
	})
	if s.writeErr(w, r, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteWorktree: DELETE /agent/worktrees/{key}, the daemon removed it. 204,
// also when nothing was reported (idempotent).
func (s *Server) deleteWorktree(w http.ResponseWriter, r *http.Request) {
	ag, tid, ok := s.agentTaskByKey(w, r, r.PathValue("key"))
	if !ok {
		return
	}
	_, err := s.Q.DeleteAgentWorktree(r.Context(), store.DeleteAgentWorktreeParams{TokenID: ag.ID, TaskID: tid})
	if s.writeErr(w, r, err) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listWorktrees: GET /agent/worktrees → {worktrees: [{key, path, …}]}, the
// caller's own orphans, so osf run can drop those that are gone.
func (s *Server) listWorktrees(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Q.ListTokenWorktrees(r.Context(), agentOf(r.Context()).ID)
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"worktrees": orEmpty(rows)})
}
