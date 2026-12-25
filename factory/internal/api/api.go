// Package api is the factory's HTTP surface. Paths here are as the service
// sees them; Traefik serves them publicly under /api/factory, behind
// forwardAuth to auth-gateway's /auth/verify.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/board"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/files"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/syncer"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/triage"
)

type Server struct {
	Q      *store.Queries
	DB     *pgxpool.Pool   // for transactions
	Sync   *syncer.Syncer  // nil → issue sync endpoints answer 503
	Triage *triage.Service // nil → triage endpoints answer 503
	Files  *files.Store    // nil → file endpoints answer 503

	// AuditRetentionMonths: audit months kept; older ones are dropped by the
	// reaper (audit.md step 6). 0 keeps everything.
	AuditRetentionMonths int

	// ReauthMaxAge: oldest login allowed to start a repo write (reauth.go).
	// 0 means DefaultReauthMaxAge, never "off".
	ReauthMaxAge time.Duration

	live hub // board change streams (live.go)
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /me", requireUser(s.me))
	mux.Handle("GET /projects", requireUser(s.listProjects))
	mux.Handle("GET /projects/stats", requireUser(s.projectStats))
	mux.Handle("POST /projects", requireUser(s.createProject))
	mux.Handle("GET /projects/{id}", requireUser(s.getProject))
	mux.Handle("PATCH /projects/{id}", requireUser(s.patchProject))
	mux.Handle("DELETE /projects/{id}", requireUser(s.deleteProject))
	mux.Handle("PUT /projects/{id}/protected-paths", requireUser(s.setProtectedPaths))
	mux.Handle("PUT /projects/{id}/check-categories", requireUser(s.setCheckCategories))
	mux.Handle("PUT /projects/{id}/auto-merge", requireUser(s.setAutoMerge))
	mux.Handle("PUT /projects/{id}/auto-approve", requireUser(s.setAutoApprove))
	mux.Handle("PUT /projects/{id}/main-gate", requireUser(s.setMainGate))
	mux.Handle("PUT /projects/{id}/filing-caps", requireUser(s.setFilingCaps))
	mux.Handle("PUT /projects/{id}/watchdog", requireUser(s.setWatchdog)) // watchdog.go
	mux.Handle("PUT /projects/{id}/repos/{repo_id}", requireUser(s.freshLogin(s.allocateRepo)))
	mux.Handle("PATCH /projects/{id}/repos/{repo_id}", requireUser(s.freshLogin(s.patchRepo)))
	mux.Handle("DELETE /projects/{id}/repos/{repo_id}", requireUser(s.unallocateRepo))
	s.boardRoutes(mux)
	s.syncRoutes(mux)
	s.triageRoutes(mux)
	s.agentOwnerRoutes(mux)
	s.memberRoutes(mux)
	s.fileRoutes(mux)
	s.notificationRoutes(mux)
	s.loginRoutes(mux)
	// forwardAuth always checks with GET, so cross-origin writes are
	// rejected here, not by the gateway.
	return http.NewCrossOriginProtection().Handler(mux)
}

type ctxKey struct{}

func userID(ctx context.Context) pgtype.UUID { return ctx.Value(ctxKey{}).(pgtype.UUID) }

// requireUser trusts X-User-Id: Traefik's forwardAuth overwrites it from
// auth-gateway, and this service is reachable only through Traefik.
func requireUser(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var uid pgtype.UUID
		if uid.Scan(r.Header.Get("X-User-Id")) != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, uid)))
	})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user_id": userID(r.Context())})
}

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	ps, err := s.Q.ListProjects(r.Context(), userID(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if ps == nil {
		ps = []store.Project{}
	}
	writeJSON(w, http.StatusOK, ps)
}

func (s *Server) projectStats(w http.ResponseWriter, r *http.Request) {
	ps, err := s.Q.ListProjectStats(r.Context(), userID(r.Context()))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if ps == nil {
		ps = []store.ListProjectStatsRow{}
	}
	writeJSON(w, http.StatusOK, ps)
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	name, ok := readName(w, r)
	if !ok {
		return
	}
	var p store.CreateProjectRow
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		if p, err = q.CreateProject(r.Context(), store.CreateProjectParams{OwnerID: userID(r.Context()), Name: name, Key: board.ProjectKey(name)}); err != nil {
			return err
		}
		return record(r, q, p.ID, noTask, "project.create", map[string]any{"name": name})
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	uid := userID(r.Context())
	p, err := s.Q.GetProject(r.Context(), store.GetProjectParams{ID: id, UserID: uid})
	if s.writeErr(w, r, err) {
		return
	}
	repos, err := s.Q.ListProjectRepos(r.Context(), store.ListProjectReposParams{ProjectID: id, UserID: uid})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if repos == nil {
		repos = []store.ListProjectReposRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": p, "repos": repos})
}

// closeOnValues: what closes a task's GitHub issue (board.md ADR-B09).
var closeOnValues = []string{"merge", "deploy", "manual"}

// patchProject: {"name"?, "close_on"?} (owner); at least one. close_on:
// merge | deploy | manual (board.md ADR-B09).
func (s *Server) patchProject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b struct {
		Name    *string `json:"name"`
		CloseOn *string `json:"close_on"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || (b.Name == nil && b.CloseOn == nil) {
		http.Error(w, "invalid JSON body: need name and/or close_on", http.StatusBadRequest)
		return
	}
	name := ""
	if b.Name != nil {
		name = strings.TrimSpace(*b.Name)
		if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
			http.Error(w, "name must be 1-100 characters", http.StatusBadRequest)
			return
		}
	}
	if b.CloseOn != nil && !slices.Contains(closeOnValues, *b.CloseOn) {
		http.Error(w, "close_on must be merge, deploy or manual", http.StatusBadRequest)
		return
	}
	uid := userID(r.Context())
	var p store.Project
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		if b.Name != nil {
			if p, err = q.RenameProject(r.Context(), store.RenameProjectParams{ID: id, OwnerID: uid, Name: name}); err != nil {
				return err
			}
			if err = record(r, q, id, noTask, "project.rename", map[string]any{"name": name}); err != nil {
				return err
			}
		}
		if b.CloseOn != nil {
			old, err := q.GetProject(r.Context(), store.GetProjectParams{ID: id, UserID: uid})
			if err != nil {
				return err
			}
			if p, err = q.SetCloseOn(r.Context(), store.SetCloseOnParams{ID: id, OwnerID: uid, CloseOn: *b.CloseOn}); err != nil {
				return err
			}
			return record(r, q, id, noTask, "project.close_on", map[string]any{"old": old.CloseOn, "new": p.CloseOn})
		}
		return nil
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// setProtectedPaths: {"paths": [...]} (owner). A refined task touching one of
// these waits for a person's approval (pipeline.md). Replaces the list.
func (s *Server) setProtectedPaths(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b struct {
		Paths []string `json:"paths"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	paths := []string{}
	for _, p := range b.Paths {
		if p = strings.TrimSpace(p); p == "" || slices.Contains(paths, p) {
			continue
		}
		if utf8.RuneCountInString(p) > 300 || strings.HasPrefix(p, "/") {
			http.Error(w, "paths must be repo-relative and at most 300 characters", http.StatusBadRequest)
			return
		}
		paths = append(paths, p)
	}
	if len(paths) > 50 {
		http.Error(w, "at most 50 protected paths", http.StatusBadRequest)
		return
	}
	var p store.Project
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		if p, err = q.SetProtectedPaths(r.Context(), store.SetProtectedPathsParams{ID: id, OwnerID: userID(r.Context()), ProtectedPaths: paths}); err != nil {
			return err
		}
		return record(r, q, id, noTask, "project.protected_paths", map[string]any{"paths": paths})
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// setCheckCategories: {"categories": {"check run name": "static" | "dynamic"
// | "other"}} (owner). Overrides the name-keyword default the quality stage
// sorts CI check runs by (pipeline.md section 5). Replaces the map.
func (s *Server) setCheckCategories(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b struct {
		Categories map[string]string `json:"categories"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	cats := map[string]string{}
	for name, c := range b.Categories {
		if name = strings.ToLower(strings.TrimSpace(name)); name == "" || utf8.RuneCountInString(name) > 200 {
			http.Error(w, "check names must be 1-200 characters", http.StatusBadRequest)
			return
		}
		if c != "static" && c != "dynamic" && c != "other" {
			http.Error(w, "category must be static, dynamic or other", http.StatusBadRequest)
			return
		}
		cats[name] = c
	}
	if len(cats) > 100 {
		http.Error(w, "at most 100 check categories", http.StatusBadRequest)
		return
	}
	raw, _ := json.Marshal(cats)
	var p store.Project
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		if p, err = q.SetCheckCategories(r.Context(), store.SetCheckCategoriesParams{ID: id, OwnerID: userID(r.Context()), CheckCategories: raw}); err != nil {
			return err
		}
		return record(r, q, id, noTask, "project.check_categories", map[string]any{"categories": cats})
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// setAutoApprove: {"enabled"} (owner). With it on, a high-blast refinement the
// independent Jev check finds harmless is approved without a click (OSF-120,
// pipeline.md). Protected paths always need a person.
func (s *Server) setAutoApprove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b struct {
		Enabled *bool `json:"enabled"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || b.Enabled == nil {
		http.Error(w, "need enabled (true | false)", http.StatusBadRequest)
		return
	}
	var p store.Project
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		if p, err = q.SetAutoApprove(r.Context(), store.SetAutoApproveParams{ID: id, OwnerID: userID(r.Context()), AutoApprove: *b.Enabled}); err != nil {
			return err
		}
		return record(r, q, id, noTask, "project.auto_approve", map[string]any{"enabled": p.AutoApprove})
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// setMainGate: {"enabled"} (owner). On by default: code claims pause while
// CI is red on the branch agents start from (OSF-134, pipeline.md ADR-P10).
func (s *Server) setMainGate(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b struct {
		Enabled *bool `json:"enabled"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || b.Enabled == nil {
		http.Error(w, "need enabled (true | false)", http.StatusBadRequest)
		return
	}
	var p store.Project
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		if p, err = q.SetMainGate(r.Context(), store.SetMainGateParams{ID: id, OwnerID: userID(r.Context()), MainGate: *b.Enabled}); err != nil {
			return err
		}
		return record(r, q, id, noTask, "project.main_gate", map[string]any{"enabled": p.MainGate})
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// setAutoMerge: {"enabled", "max_blast_radius", "require_approval", "method"}
// (owner). With it on, the factory merges a task's PR once every criterion
// holds (OSF-30, pipeline.md ADR-P05). All four fields are required.
func (s *Server) setAutoMerge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b struct {
		Enabled         *bool             `json:"enabled"`
		MaxBlastRadius  store.BlastRadius `json:"max_blast_radius"`
		RequireApproval *bool             `json:"require_approval"`
		Method          store.MergeMethod `json:"method"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || b.Enabled == nil || b.RequireApproval == nil || !b.MaxBlastRadius.Valid() || !b.Method.Valid() {
		http.Error(w, "need enabled, require_approval, max_blast_radius (low | medium | high) and method (merge | squash | rebase)", http.StatusBadRequest)
		return
	}
	uid := userID(r.Context())
	var p store.Project
	err := s.tx(r.Context(), func(q *store.Queries) error {
		old, err := q.GetProject(r.Context(), store.GetProjectParams{ID: id, UserID: uid})
		if err != nil {
			return err
		}
		if p, err = q.SetAutoMerge(r.Context(), store.SetAutoMergeParams{ID: id, OwnerID: uid, AutoMergeEnabled: *b.Enabled,
			AutoMergeMaxBlast: b.MaxBlastRadius, AutoMergeRequireApproval: *b.RequireApproval, AutoMergeMethod: b.Method}); err != nil {
			return err
		}
		settings := func(p store.Project) map[string]any {
			return map[string]any{"enabled": p.AutoMergeEnabled, "max_blast_radius": p.AutoMergeMaxBlast,
				"require_approval": p.AutoMergeRequireApproval, "method": p.AutoMergeMethod}
		}
		return record(r, q, id, noTask, "project.auto_merge", map[string]any{"old": settings(old), "new": settings(p)})
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// setFilingCaps: {"per_token", "per_project"} (owner). Follow-ups agents may
// file per 24 hours, per token and across the project (agent-queue.md
// ADR-Q06); 1 <= per_token <= per_project <= 2000.
func (s *Server) setFilingCaps(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b struct {
		PerToken   int32 `json:"per_token"`
		PerProject int32 `json:"per_project"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || b.PerToken < 1 || b.PerToken > b.PerProject || b.PerProject > 2000 {
		http.Error(w, "need per_token and per_project with 1 <= per_token <= per_project <= 2000", http.StatusBadRequest)
		return
	}
	uid := userID(r.Context())
	var p store.Project
	err := s.tx(r.Context(), func(q *store.Queries) error {
		old, err := q.GetProject(r.Context(), store.GetProjectParams{ID: id, UserID: uid})
		if err != nil {
			return err
		}
		if p, err = q.SetFilingCaps(r.Context(), store.SetFilingCapsParams{ID: id, OwnerID: uid, FilingPerToken: b.PerToken, FilingPerProject: b.PerProject}); err != nil {
			return err
		}
		caps := func(p store.Project) map[string]any {
			return map[string]any{"per_token": p.FilingPerToken, "per_project": p.FilingPerProject}
		}
		return record(r, q, id, noTask, "project.filing_caps", map[string]any{"old": caps(old), "new": caps(p)})
	})
	if s.writeErr(w, r, err) {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	n, err := s.recordedRows(r, id, noTask, "project.delete", nil, func(q *store.Queries) (int64, error) {
		return q.DeleteProject(r.Context(), store.DeleteProjectParams{ID: id, OwnerID: userID(r.Context())})
	})
	if err == nil && n > 0 {
		s.removeProjectFiles(r.Context(), id)
	}
	s.writeRows(w, r, n, err)
}

// allocateRepo is idempotent. 404 covers both "no such project" and "repo not
// granted to you", so it doesn't reveal which repos exist.
func (s *Server) allocateRepo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	repoID, ok := pathRepoID(w, r)
	if !ok {
		return
	}
	n, err := s.recordedRows(r, id, noTask, "repo.allocate", map[string]any{"repo_id": repoID}, func(q *store.Queries) (int64, error) {
		return q.AllocateRepo(r.Context(), store.AllocateRepoParams{RepoID: repoID, ProjectID: id, OwnerID: userID(r.Context())})
	})
	s.writeRows(w, r, n, err)
}

func (s *Server) unallocateRepo(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	repoID, ok := pathRepoID(w, r)
	if !ok {
		return
	}
	n, err := s.recordedRows(r, id, noTask, "repo.unallocate", map[string]any{"repo_id": repoID}, func(q *store.Queries) (int64, error) {
		return q.UnallocateRepo(r.Context(), store.UnallocateRepoParams{ID: id, OwnerID: userID(r.Context()), GithubRepoID: repoID})
	})
	s.writeRows(w, r, n, err)
}

// patchRepo changes one setting of an allocated repo per request: either
// {"issues_sync": bool} (setIssuesSync) or {"base_branch": string|null}
// (setBaseBranch). Anything else → 400.
func (s *Server) patchRepo(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	repoID, ok := pathRepoID(w, r)
	if !ok {
		return
	}
	var b map[string]json.RawMessage
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&b) != nil || len(b) != 1 {
		http.Error(w, `need exactly one of "issues_sync" or "base_branch"`, http.StatusBadRequest)
		return
	}
	if raw, ok := b["issues_sync"]; ok {
		s.setIssuesSync(w, r, pid, repoID, raw)
	} else if raw, ok := b["base_branch"]; ok {
		s.setBaseBranch(w, r, pid, repoID, raw)
	} else {
		http.Error(w, `need exactly one of "issues_sync" or "base_branch"`, http.StatusBadRequest)
	}
}

// setBaseBranch: {"base_branch": string|null} (owner). The branch agent PRs
// in this repo target; null or "" → the repo's default branch. 200
// {"repo_id", "base_branch"}; 404 when not the owner or not allocated.
func (s *Server) setBaseBranch(w http.ResponseWriter, r *http.Request, pid pgtype.UUID, repoID int64, raw json.RawMessage) {
	var name *string
	if json.Unmarshal(raw, &name) != nil {
		http.Error(w, "base_branch must be a string or null", http.StatusBadRequest)
		return
	}
	var branch pgtype.Text
	if name != nil {
		if v := strings.TrimSpace(*name); v != "" {
			if !validBranchName(v) {
				http.Error(w, "base_branch is not a valid git branch name", http.StatusBadRequest)
				return
			}
			branch = pgtype.Text{String: v, Valid: true}
		}
	}
	var audited any // nil → JSON null in the audit detail
	if branch.Valid {
		audited = branch.String
	}
	n, err := s.recordedRows(r, pid, noTask, "repo.base_branch", map[string]any{"repo_id": repoID, "base_branch": audited}, func(q *store.Queries) (int64, error) {
		n, err := q.SetProjectRepoBaseBranch(r.Context(), store.SetProjectRepoBaseBranchParams{
			BaseBranch: branch, ProjectID: pid, OwnerID: userID(r.Context()), RepoID: repoID,
		})
		if err != nil || n == 0 {
			return n, err
		}
		return n, q.ForgetMainStatus(r.Context(), store.ForgetMainStatusParams{ProjectID: pid, GithubRepoID: repoID})
	})
	if s.writeErr(w, r, err) {
		return
	}
	if n == 0 {
		http.NotFound(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"repo_id": repoID, "base_branch": branch})
}

// validBranchName applies git check-ref-format's rules to a branch name, at
// most 255 bytes.
func validBranchName(s string) bool {
	if s == "" || len(s) > 255 || s == "@" ||
		strings.HasPrefix(s, "-") || strings.HasPrefix(s, "/") ||
		strings.HasSuffix(s, "/") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, ".lock") ||
		strings.Contains(s, "..") || strings.Contains(s, "@{") || strings.Contains(s, "//") ||
		strings.ContainsAny(s, " ~^:?*[\\") {
		return false
	}
	for _, c := range []byte(s) {
		if c < 0x20 || c == 0x7f {
			return false
		}
	}
	for _, part := range strings.Split(s, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return utf8.ValidString(s)
}

// readName decodes {"name": "..."}; unknown fields → 400.
func readName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Name string `json:"name"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return "", false
	}
	name := strings.TrimSpace(body.Name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 100 {
		http.Error(w, "name must be 1-100 characters", http.StatusBadRequest)
		return "", false
	}
	return name, true
}

func pathUUID(w http.ResponseWriter, r *http.Request) (pgtype.UUID, bool) {
	var id pgtype.UUID
	if id.Scan(r.PathValue("id")) != nil {
		http.NotFound(w, r)
		return id, false
	}
	return id, true
}

func pathRepoID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("repo_id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return 0, false
	}
	return id, true
}

// writeErr maps store errors to responses; reports whether one was written.
func (s *Server) writeErr(w http.ResponseWriter, r *http.Request, err error) bool {
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return false
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
	case errors.As(err, &pgErr) && pgErr.Code == "23505": // unique (owner_id, name)
		http.Error(w, "project name already used", http.StatusConflict)
	default:
		s.fail(w, r, err)
	}
	return true
}

func (s *Server) writeRows(w http.ResponseWriter, r *http.Request, n int64, err error) {
	if s.writeErr(w, r, err) {
		return
	}
	if n == 0 {
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.Error("request failed", "path", r.URL.Path, "err", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
