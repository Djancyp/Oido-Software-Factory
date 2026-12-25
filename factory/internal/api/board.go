package api

// Board endpoints (docs/architecture/board.md). Writes that touch ordering
// or numbering run in a tx that first locks the project row (owner check +
// serialises them per project, ADR-B02); everything after is scoped by that
// project id. Reads and single-row writes join projects for owner_id.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/board"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/notify"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/queue"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

func (s *Server) boardRoutes(mux *http.ServeMux) {
	mux.Handle("GET /projects/{id}/board", requireUser(s.getBoard))
	mux.Handle("GET /projects/{id}/events", requireUser(s.boardEvents))
	mux.Handle("GET /projects/{id}/activity", requireUser(s.getActivity))
	mux.Handle("GET /projects/{id}/flow", requireUser(s.getFlow))
	mux.Handle("GET /projects/{id}/metrics", requireUser(s.getMetrics))   // metrics.go
	mux.Handle("GET /projects/{id}/work", requireUser(s.getWork))         // work.go
	mux.Handle("GET /projects/{id}/releases", requireUser(s.getReleases)) // releases.go

	mux.Handle("POST /projects/{id}/statuses", requireUser(s.createStatus))
	mux.Handle("PATCH /projects/{id}/statuses/{sid}", requireUser(s.updateStatus))
	mux.Handle("POST /projects/{id}/statuses/{sid}/move", requireUser(s.moveStatus))
	mux.Handle("DELETE /projects/{id}/statuses/{sid}", requireUser(s.deleteStatus))

	mux.Handle("GET /projects/{id}/tasks", requireUser(s.listTasks))
	mux.Handle("POST /projects/{id}/tasks", requireUser(s.createTask))
	mux.Handle("POST /projects/{id}/tasks/bulk", requireUser(s.bulkTasks))
	mux.Handle("GET /projects/{id}/tasks/{tid}", requireUser(s.getTask))
	mux.Handle("PATCH /projects/{id}/tasks/{tid}", requireUser(s.updateTask))
	mux.Handle("POST /projects/{id}/tasks/{tid}/move", requireUser(s.moveTask))
	mux.Handle("DELETE /projects/{id}/tasks/{tid}", requireUser(s.deleteTask))
	mux.Handle("PUT /projects/{id}/tasks/{tid}/tags/{tag_id}", requireUser(s.attachTag))
	mux.Handle("DELETE /projects/{id}/tasks/{tid}/tags/{tag_id}", requireUser(s.detachTag))
	mux.Handle("POST /projects/{id}/tasks/{tid}/approve", requireUser(s.approveTask))
	mux.Handle("POST /projects/{id}/tasks/{tid}/qa", requireUser(s.qaTask)) // qa.go
	mux.Handle("POST /projects/{id}/tasks/{tid}/release", requireUser(s.releaseTask))
	mux.Handle("PUT /projects/{id}/tasks/{tid}/acceptance/{ord}", requireUser(s.tickAcceptance))
	mux.Handle("PUT /projects/{id}/tasks/{tid}/assignees/{uid}", requireUser(s.taskPerson("task.assign", func(q *store.Queries, ctx context.Context, pid, tid, uid pgtype.UUID) (bool, error) {
		n, err := q.AddAssignee(ctx, store.AddAssigneeParams{ProjectID: pid, TaskID: tid, UserID: uid})
		if err != nil {
			return false, err
		}
		// assigning also watches
		return n > 0, q.AddWatcher(ctx, store.AddWatcherParams{ProjectID: pid, TaskID: tid, UserID: uid})
	})))
	mux.Handle("DELETE /projects/{id}/tasks/{tid}/assignees/{uid}", requireUser(s.taskPerson("task.unassign", func(q *store.Queries, ctx context.Context, pid, tid, uid pgtype.UUID) (bool, error) {
		return true, q.RemoveAssignee(ctx, store.RemoveAssigneeParams{ProjectID: pid, TaskID: tid, UserID: uid})
	})))
	mux.Handle("PUT /projects/{id}/tasks/{tid}/watchers/{uid}", requireUser(s.taskPerson("task.watch", func(q *store.Queries, ctx context.Context, pid, tid, uid pgtype.UUID) (bool, error) {
		return true, q.AddWatcher(ctx, store.AddWatcherParams{ProjectID: pid, TaskID: tid, UserID: uid})
	})))
	mux.Handle("DELETE /projects/{id}/tasks/{tid}/watchers/{uid}", requireUser(s.taskPerson("task.unwatch", func(q *store.Queries, ctx context.Context, pid, tid, uid pgtype.UUID) (bool, error) {
		return true, q.RemoveWatcher(ctx, store.RemoveWatcherParams{ProjectID: pid, TaskID: tid, UserID: uid})
	})))
	mux.Handle("PUT /projects/{id}/tasks/{tid}/blockers/{bid}", requireUser(s.addBlocker))
	mux.Handle("DELETE /projects/{id}/tasks/{tid}/blockers/{bid}", requireUser(s.removeBlocker))
	mux.Handle("POST /projects/{id}/tasks/{tid}/comments", requireUser(s.createComment))
	mux.Handle("GET /projects/{id}/ready", requireUser(s.getReady))

	mux.Handle("POST /projects/{id}/tasks/{tid}/checklist", requireUser(s.addChecklistItem))
	mux.Handle("PATCH /projects/{id}/tasks/{tid}/checklist/{item_id}", requireUser(s.updateChecklistItem))
	mux.Handle("POST /projects/{id}/tasks/{tid}/checklist/{item_id}/move", requireUser(s.moveChecklistItem))
	mux.Handle("DELETE /projects/{id}/tasks/{tid}/checklist/{item_id}", requireUser(s.deleteChecklistItem))

	mux.Handle("POST /projects/{id}/tags", requireUser(s.createTag))
	mux.Handle("PATCH /projects/{id}/tags/{tag_id}", requireUser(s.updateTag))
	mux.Handle("DELETE /projects/{id}/tags/{tag_id}", requireUser(s.deleteTag))
}

// ---------- board ----------

func (s *Server) getBoard(w http.ResponseWriter, r *http.Request) {
	id, ok := pathUUID(w, r)
	if !ok {
		return
	}
	limit, msg := pageLimit(r)
	if badRequest(w, msg) {
		return
	}
	ctx, uid := r.Context(), userID(r.Context())
	p, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: id, UserID: uid})
	if s.boardErr(w, r, err, "") {
		return
	}
	statuses, err := s.Q.ListStatuses(ctx, store.ListStatusesParams{ProjectID: id, UserID: uid})
	if s.boardErr(w, r, err, "") {
		return
	}
	tags, err := s.Q.ListTags(ctx, store.ListTagsParams{ProjectID: id, UserID: uid})
	if s.boardErr(w, r, err, "") {
		return
	}
	// tasks: the first page of every status (ADR-B08); task_pages says where
	// each continues via GET /projects/{id}/tasks.
	archived := r.URL.Query().Get("archived") == "1"
	tasks, taskCounts, taskPages, err := s.boardTasks(ctx, id, uid, statuses, archived, limit)
	if s.boardErr(w, r, err, "") {
		return
	}
	links, err := s.Q.ListTaskLinks(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	github := map[string]*linkJSON{}
	for _, l := range links {
		github[l.TaskID.String()] = toLink(l.FullName, l.IssueNumber, l.PushError)
	}
	triageOn, err := s.Q.TriageEnabled(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	badges, err := s.Q.TriageBadges(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	triaged := map[string]int32{} // task id → open suggestions
	for _, b := range badges {
		triaged[b.TaskID.String()] = b.OpenSuggestions
	}
	deps, err := s.Q.ListDependencies(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	facts, err := s.Q.QueueFacts(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	claimRows, err := s.Q.ListClaims(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	claims := map[string]any{} // task id → {agent, user, lease_until}
	for _, c := range claimRows {
		claims[c.TaskID.String()] = map[string]any{"agent": c.Agent, "user": c.UserName, "role": c.Role, "lease_until": c.LeaseUntil,
			"claimed_at": c.ClaimedAt, "client": c.Client, "note": c.Note.String, "note_at": c.NoteAt,
			"worktree": c.Worktree} // osf run's report, null if none (agent-runner.md, Worktree report)
	}
	orphans, err := s.Q.ListProjectWorktrees(ctx, id) // worktrees kept after a failure
	if s.boardErr(w, r, err, "") {
		return
	}
	prRows, err := s.Q.ListProjectPRs(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	prs := map[string][]store.ListProjectPRsRow{} // task id → PRs naming its key
	for _, p := range prRows {
		prs[p.TaskID.String()] = append(prs[p.TaskID.String()], p)
	}
	deployRows, err := s.Q.TaskDeploys(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	deploys := map[string][]map[string]any{} // task id → newest deploy event per environment (release chips, OSF-130)
	for _, d := range deployRows {
		state := "success"
		if d.Action == "deploy.failed" {
			state = "failure"
		}
		deploys[d.TaskID.String()] = append(deploys[d.TaskID.String()], map[string]any{"environment": d.Environment, "state": state, "at": d.CreatedAt})
	}
	regressed, err := s.Q.RegressedTasks(ctx, id) // task ids blamed by a regression ticket that is still open (OSF-135)
	if s.boardErr(w, r, err, "") {
		return
	}
	flagRows, err := s.Q.ListTaskFlags(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	flags := map[string][]store.ListTaskFlagsRow{} // task id → why it needs attention (watchdog.go)
	for _, f := range flagRows {
		flags[f.TaskID.String()] = append(flags[f.TaskID.String()], f)
	}
	countRows, err := s.Q.ChecklistCounts(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	checklist := map[string]checklistCount{} // task id → {done, total}, tasks with items only
	for _, c := range countRows {
		checklist[c.TaskID.String()] = checklistCount{Done: c.Done, Total: c.Total}
	}
	busy, err := s.Q.BusyTouches(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	mains, err := s.Q.ProjectMains(ctx, id)
	if s.boardErr(w, r, err, "") {
		return
	}
	mainRed := []map[string]any{} // the banner: repos whose base branch CI is red
	for _, m := range mains {
		if m.State == "failure" {
			mainRed = append(mainRed, map[string]any{"repo": m.FullName, "branch": m.Branch, "sha": m.Sha, "url": m.Url, "since": m.Since})
		}
	}
	ready := map[string]any{} // task id → {role, rank, reasons}, tasks in agent columns only
	for _, e := range queue.Rank(facts, busy, mains, today()) {
		ready[e.ID.String()] = map[string]any{"role": e.Role, "rank": e.Rank, "reasons": e.Reasons}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project":     map[string]any{"id": p.ID, "name": p.Name, "key": p.Key, "close_on": p.CloseOn},
		"statuses":    orEmpty(statuses),
		"tags":        orEmpty(tags),
		"tasks":       tasks,
		"task_counts": taskCounts, // status id → {total, live}; live = not archived
		"task_pages":  taskPages,  // status id → {next_cursor, has_more}
		"github":      github,     // task id → issue link
		"deps":        orEmpty(deps),
		"ready":       ready,
		"claims":      claims,
		"worktrees":   orEmpty(orphans), // orphaned: [{task_id, key, path, branch, ahead, dirty, reason, reported_at, agent, user_name}]
		"prs":         prs,
		"deploys":     deploys,            // task id → [{environment, state, at}]
		"flags":       flags,              // task id → [{task_id, kind, since, status_id}]
		"regressed":   orEmpty(regressed), // task ids
		"checklist":   checklist,
		"main_gate":   p.MainGate,
		"main_red":    mainRed, // [{repo, branch, sha, url, since}], shown whether or not the gate is on
		"triage":      map[string]any{"enabled": triageOn && s.Triage != nil, "tasks": triaged},
	})
}

// ---------- statuses ----------

type statusBody struct {
	Name       opt[string]               `json:"name"`
	Color      opt[string]               `json:"color"`
	Category   opt[store.StatusCategory] `json:"category"`
	WipLimit   opt[int32]                `json:"wip_limit"`
	WipEnforce opt[bool]                 `json:"wip_enforce"` // needs a wip_limit; clearing the limit drops it
	TriageHint opt[string]               `json:"triage_hint"` // PATCH only; "" / null clears
	AgentRole  opt[store.AgentRole]      `json:"agent_role"`  // refine | code | null; todo columns only
	OnMerge    opt[bool]                 `json:"on_merge"`    // PATCH only; active columns only, one per project
	DeployEnv  opt[string]               `json:"deploy_env"`  // PATCH only; "" / null clears; not on todo columns, one column per env
	QA         opt[bool]                 `json:"qa"`          // PATCH only; active columns only, one per project
}

// apply merges b onto st and validates the result.
func (b statusBody) apply(st *store.BoardStatus) string {
	if b.Name.set {
		st.Name = strings.TrimSpace(b.Name.or(""))
	}
	if b.Color.set {
		st.Color = strings.ToLower(b.Color.or(""))
	}
	if b.Category.set {
		st.Category = b.Category.or("")
	}
	if b.WipLimit.set {
		st.WipLimit = int4(b.WipLimit)
	}
	if b.WipEnforce.set {
		st.WipEnforce = b.WipEnforce.or(false)
	} else if !st.WipLimit.Valid {
		st.WipEnforce = false // no limit left to enforce
	}
	if b.AgentRole.set {
		st.AgentRole = store.NullAgentRole{}
		if v := b.AgentRole.or(""); v != "" {
			st.AgentRole = store.NullAgentRole{AgentRole: v, Valid: true}
		}
	} else if b.Category.set && st.Category != store.StatusCategoryTodo {
		st.AgentRole = store.NullAgentRole{} // a column that stops being "not started" stops feeding agents
	}
	if b.OnMerge.set {
		st.OnMerge = b.OnMerge.or(false)
	} else if b.Category.set && st.Category != store.StatusCategoryActive {
		st.OnMerge = false // a column that stops being in flight stops receiving merges
	}
	if b.QA.set {
		st.Qa = b.QA.or(false)
	} else if b.Category.set && st.Category != store.StatusCategoryActive {
		st.Qa = false
	}
	if b.DeployEnv.set {
		st.DeployEnv = pgtype.Text{}
		if v := strings.TrimSpace(b.DeployEnv.or("")); v != "" {
			st.DeployEnv = pgtype.Text{String: v, Valid: true}
		}
	} else if b.Category.set && st.Category == store.StatusCategoryTodo {
		st.DeployEnv = pgtype.Text{} // a not-started column receives no deployments
	}
	switch {
	case !runeLen(st.Name, 1, 50):
		return "name must be 1-50 characters"
	case !colorRe.MatchString(st.Color):
		return "color must be #rrggbb"
	case !st.Category.Valid():
		return "category must be todo, active or done"
	case st.WipLimit.Valid && st.WipLimit.Int32 <= 0:
		return "wip_limit must be positive or null"
	case st.WipEnforce && !st.WipLimit.Valid:
		return "wip_enforce needs a wip_limit"
	case st.AgentRole.Valid && !st.AgentRole.AgentRole.Valid():
		return "agent_role must be refine, code or null"
	case st.AgentRole.Valid && st.Category != store.StatusCategoryTodo:
		return "agent_role needs a not-started (todo) column"
	case st.OnMerge && st.Category != store.StatusCategoryActive:
		return "on_merge needs an in-progress (active) column"
	case st.Qa && st.Category != store.StatusCategoryActive:
		return "qa needs an in-progress (active) column"
	case st.DeployEnv.Valid && !runeLen(st.DeployEnv.String, 1, 100):
		return "deploy_env must be 1-100 characters"
	case st.DeployEnv.Valid && st.Category == store.StatusCategoryTodo:
		return "deploy_env needs an in-progress (active) or done column"
	}
	return ""
}

func (s *Server) createStatus(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b statusBody
	if !decode(w, r, &b) {
		return
	}
	if b.TriageHint.set || b.AgentRole.set || b.OnMerge.set || b.DeployEnv.set || b.QA.set {
		http.Error(w, "set triage_hint, agent_role, on_merge, deploy_env and qa with PATCH", http.StatusBadRequest)
		return
	}
	st := store.BoardStatus{}
	if !b.Category.set {
		st.Category = store.StatusCategoryActive
	}
	if !b.Color.set {
		st.Color = "#87909e"
	}
	if msg := b.apply(&st); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		last, err := q.LastStatusPosition(r.Context(), pid)
		if err != nil {
			return err
		}
		pos, err := board.KeyBetween(last, "")
		if err != nil {
			return err
		}
		st, err = q.CreateStatus(r.Context(), store.CreateStatusParams{
			ProjectID: pid, Name: st.Name, Color: st.Color, Category: st.Category, WipLimit: st.WipLimit, Position: pos, WipEnforce: st.WipEnforce,
		})
		if err != nil {
			return err
		}
		return record(r, q, pid, noTask, "status.create", map[string]any{"status_id": st.ID, "name": st.Name})
	})
	if s.boardErr(w, r, err, "status name already used") {
		return
	}
	writeJSON(w, http.StatusCreated, st)
}

func (s *Server) updateStatus(w http.ResponseWriter, r *http.Request) {
	pid, sid, ok := pathIDs(w, r, "sid")
	if !ok {
		return
	}
	var b statusBody
	if !decode(w, r, &b) {
		return
	}
	var st store.BoardStatus
	var invalid string
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		if st, err = q.GetStatus(r.Context(), store.GetStatusParams{ID: sid, ProjectID: pid}); err != nil {
			return err
		}
		oldCategory := st.Category
		if invalid = b.apply(&st); invalid != "" {
			return errRollback
		}
		if b.TriageHint.set {
			if st.TriageHint, invalid = readHint(b.TriageHint); invalid != "" {
				return errRollback
			}
			if _, err = q.SetStatusHint(r.Context(), store.SetStatusHintParams{Hint: st.TriageHint, ID: sid, ProjectID: pid, UserID: userID(r.Context())}); err != nil {
				return err
			}
		}
		if st.OnMerge { // the flag moves here: one on_merge column per project
			if err = q.ClearOnMerge(r.Context(), store.ClearOnMergeParams{ProjectID: pid, ID: sid}); err != nil {
				return err
			}
		}
		if st.Qa { // likewise
			if err = q.ClearQA(r.Context(), store.ClearQAParams{ProjectID: pid, ID: sid}); err != nil {
				return err
			}
		}
		if st.DeployEnv.Valid { // the environment moves here: one column per env
			if err = q.ClearDeployEnv(r.Context(), store.ClearDeployEnvParams{ProjectID: pid, ID: sid, Env: st.DeployEnv.String}); err != nil {
				return err
			}
		}
		st, err = q.UpdateStatus(r.Context(), store.UpdateStatusParams{
			ID: sid, ProjectID: pid, Name: st.Name, Color: st.Color, Category: st.Category, WipLimit: st.WipLimit, AgentRole: st.AgentRole, OnMerge: st.OnMerge,
			DeployEnv: st.DeployEnv, Qa: st.Qa, WipEnforce: st.WipEnforce,
		})
		if err == nil && st.Category != oldCategory {
			err = q.SyncCompleted(r.Context(), store.SyncCompletedParams{Category: st.Category, StatusID: sid})
		}
		if err != nil {
			return err
		}
		meta := map[string]any{"status_id": sid, "name": st.Name, "fields": setFields(b)}
		if b.OnMerge.set {
			meta["on_merge"] = st.OnMerge
		}
		if b.DeployEnv.set {
			meta["deploy_env"] = st.DeployEnv.String
		}
		if b.QA.set {
			meta["qa"] = st.Qa
		}
		return record(r, q, pid, noTask, "status.update", meta)
	})
	if s.boardErr(w, r, err, "status name already used") || badRequest(w, invalid) {
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// moveStatus: {"after_id": uuid|null}; null = first column.
func (s *Server) moveStatus(w http.ResponseWriter, r *http.Request) {
	pid, sid, ok := pathIDs(w, r, "sid")
	if !ok {
		return
	}
	var b struct {
		AfterID pgtype.UUID `json:"after_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	var st store.BoardStatus
	var invalid string
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		ctx := r.Context()
		if _, err = q.GetStatus(ctx, store.GetStatusParams{ID: sid, ProjectID: pid}); err != nil {
			return err
		}
		after := ""
		if b.AfterID.Valid {
			if b.AfterID == sid {
				invalid = "after_id is the status itself"
				return errRollback
			}
			after, err = q.StatusPosition(ctx, store.StatusPositionParams{ID: b.AfterID, ProjectID: pid})
			if errors.Is(err, pgx.ErrNoRows) {
				invalid = "after_id is not a status of this project"
				return errRollback
			} else if err != nil {
				return err
			}
		}
		next, err := q.NextStatusPosition(ctx, store.NextStatusPositionParams{ProjectID: pid, After: after, MovingID: sid})
		if err != nil {
			return err
		}
		pos, err := board.KeyBetween(after, next)
		if err != nil {
			return err
		}
		if st, err = q.MoveStatus(ctx, store.MoveStatusParams{ID: sid, ProjectID: pid, Position: pos}); err != nil {
			return err
		}
		return record(r, q, pid, noTask, "status.move", map[string]any{"status_id": sid, "name": st.Name})
	})
	if s.boardErr(w, r, err, "") || badRequest(w, invalid) {
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) deleteStatus(w http.ResponseWriter, r *http.Request) {
	pid, sid, ok := pathIDs(w, r, "sid")
	if !ok {
		return
	}
	var n int64
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		count, err := q.CountStatuses(r.Context(), pid)
		if err != nil {
			return err
		}
		if count <= 1 {
			return errLastStatus
		}
		st, err := q.GetStatus(r.Context(), store.GetStatusParams{ID: sid, ProjectID: pid})
		if err != nil {
			return err
		}
		if err = record(r, q, pid, noTask, "status.delete", map[string]any{"status_id": sid, "name": st.Name}); err != nil {
			return err
		}
		if n, err = q.DeleteStatus(r.Context(), store.DeleteStatusParams{ID: sid, ProjectID: pid}); err == nil && n == 0 {
			return pgx.ErrNoRows
		}
		return err
	})
	if errors.Is(err, errLastStatus) {
		http.Error(w, "a board needs at least one status", http.StatusConflict)
		return
	}
	// 23503: FK RESTRICT, the status still holds tasks (archived included)
	if s.boardErr(w, r, err, "status still has tasks: move them first") {
		return
	}
	s.writeRows(w, r, n, nil)
}

var errLastStatus = errors.New("last status")

// ---------- tasks ----------

type taskBody struct {
	StatusID    opt[pgtype.UUID]        `json:"status_id"` // create only
	Title       opt[string]             `json:"title"`
	Description opt[string]             `json:"description"`
	Priority    opt[store.TaskPriority] `json:"priority"`
	StartAt     opt[string]             `json:"start_at"`
	DueAt       opt[string]             `json:"due_at"`
	EstimateMin opt[int32]              `json:"estimate_min"`
	Archived    opt[bool]               `json:"archived"`   // update only
	Actionable  opt[bool]               `json:"actionable"` // update only; null = not judged
	ParentID    opt[pgtype.UUID]        `json:"parent_id"`
}

func (b taskBody) apply(t *store.Task) string {
	var ok bool
	if b.Title.set {
		t.Title = strings.TrimSpace(b.Title.or(""))
	}
	if b.Description.set {
		t.Description = b.Description.or("")
	}
	if b.Priority.set {
		t.Priority = b.Priority.or(store.TaskPriorityNone)
	}
	if b.StartAt.set {
		if t.StartAt, ok = date(b.StartAt); !ok {
			return "start_at must be YYYY-MM-DD or null"
		}
	}
	if b.DueAt.set {
		if t.DueAt, ok = date(b.DueAt); !ok {
			return "due_at must be YYYY-MM-DD or null"
		}
	}
	if b.EstimateMin.set {
		t.EstimateMin = int4(b.EstimateMin)
	}
	if b.Actionable.set {
		t.Actionable = pgtype.Bool{Bool: b.Actionable.or(false), Valid: b.Actionable.v != nil}
	}
	if b.ParentID.set {
		t.ParentID = b.ParentID.or(pgtype.UUID{})
	}
	if b.Archived.set {
		switch archived := b.Archived.or(false); {
		case archived && !t.ArchivedAt.Valid:
			t.ArchivedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
		case !archived:
			t.ArchivedAt = pgtype.Timestamptz{}
		}
	}
	switch {
	case !runeLen(t.Title, 1, 500):
		return "title must be 1-500 characters"
	case utf8.RuneCountInString(t.Description) > 100_000:
		return "description must be at most 100000 characters"
	case !t.Priority.Valid():
		return "priority must be urgent, high, normal, low or none"
	case t.StartAt.Valid && t.DueAt.Valid && t.DueAt.Time.Before(t.StartAt.Time):
		return "due_at must not be before start_at"
	case t.EstimateMin.Valid && t.EstimateMin.Int32 <= 0:
		return "estimate_min must be positive or null"
	}
	return ""
}

// checkParent enforces one subtask level under the caller's project-row lock.
// A parent from another project is rejected like a foreign status_id.
func checkParent(ctx context.Context, q *store.Queries, pid, taskID, parentID pgtype.UUID) (string, error) {
	if !parentID.Valid {
		return "", nil
	}
	if taskID.Valid && parentID == taskID {
		return "a task cannot be its own parent", nil
	}
	parent, err := q.GetTask(ctx, store.GetTaskParams{ID: parentID, ProjectID: pid})
	if errors.Is(err, pgx.ErrNoRows) {
		return "parent_id is not a task of this project", nil
	} else if err != nil {
		return "", err
	}
	if parent.ParentID.Valid {
		return "a subtask cannot have subtasks (one level only)", nil
	}
	if taskID.Valid {
		hasChildren, err := q.TaskHasChildren(ctx, store.TaskHasChildrenParams{ProjectID: pid, ParentID: taskID})
		if err != nil {
			return "", err
		}
		if hasChildren {
			return "a task with subtasks cannot become a subtask", nil
		}
	}
	return "", nil
}

func (s *Server) createTask(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b taskBody
	if !decode(w, r, &b) {
		return
	}
	statusID := b.StatusID.or(pgtype.UUID{})
	if !statusID.Valid || b.Archived.set || b.Actionable.set {
		http.Error(w, "status_id required; archived and actionable not allowed on create", http.StatusBadRequest)
		return
	}
	t := store.Task{Priority: store.TaskPriorityNone}
	if msg := b.apply(&t); badRequest(w, msg) {
		return
	}
	var invalid string
	// NextTaskNumber is the owner check and takes the project row lock.
	err := s.tx(r.Context(), func(q *store.Queries) error {
		ctx := r.Context()
		num, err := q.NextTaskNumber(ctx, store.NextTaskNumberParams{ID: pid, UserID: userID(ctx)})
		if err != nil {
			return err
		}
		st, err := q.GetStatus(ctx, store.GetStatusParams{ID: statusID, ProjectID: pid})
		if errors.Is(err, pgx.ErrNoRows) {
			invalid = "status_id is not a status of this project"
			return errRollback
		} else if err != nil {
			return err
		}
		if err = q.WipRoom(ctx, st, 1); err != nil {
			return err
		}
		if msg, err := checkParent(ctx, q, pid, pgtype.UUID{}, t.ParentID); err != nil {
			return err
		} else if msg != "" {
			invalid = msg
			return errRollback
		}
		pos, err := topPosition(ctx, q, statusID) // newest first (ADR-B08)
		if err != nil {
			return err
		}
		t, err = q.CreateTask(ctx, store.CreateTaskParams{
			ProjectID: pid, Number: num, StatusID: statusID, Position: pos,
			Title: t.Title, Description: t.Description, Priority: t.Priority,
			StartAt: t.StartAt, DueAt: t.DueAt, EstimateMin: t.EstimateMin, ParentID: t.ParentID,
		})
		if err != nil {
			return err
		}
		return record(r, q, pid, t.ID, "task.create", map[string]any{"title": t.Title})
	})
	if badRequest(w, invalid) || s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusCreated, taskJSON{TagIDs: []pgtype.UUID{}, Task: t})
}

type parentJSON struct {
	Number int32  `json:"number"`
	Title  string `json:"title"`
}

type taskJSON struct {
	store.Task
	TagIDs      []pgtype.UUID                  `json:"tag_ids"`
	GitHub      *linkJSON                      `json:"github,omitempty"`       // only in GET responses
	BlockerIDs  []pgtype.UUID                  `json:"blocker_ids,omitempty"`  // only in GET responses
	Agent       []store.ListTaskAgentEventsRow `json:"agent_events,omitempty"` // only in GET responses, newest first
	Attachments []attachmentJSON               `json:"attachments"`            // GET responses: [] none, null = no file storage
	Checklist   []store.ChecklistItem          `json:"checklist,omitzero"`     // only in GET responses, in order; [] none
	Comments    []store.ListTaskCommentsRow    `json:"comments,omitempty"`     // only in GET responses, oldest first
	AssigneeIDs []pgtype.UUID                  `json:"assignee_ids,omitzero"`  // only in GET responses; [] none
	WatcherIDs  []pgtype.UUID                  `json:"watcher_ids,omitzero"`   // only in GET responses; [] none
	Subtasks    []store.ListSubtasksRow        `json:"subtasks,omitzero"`      // only in GET responses; [] none
	Parent      *parentJSON                    `json:"parent,omitempty"`       // only in GET responses, when a subtask
	Release     *store.TaskReleaseRow          `json:"release,omitempty"`      // only in GET responses, once a production deployment shipped it
	Acceptance  []store.ListAcceptanceRow      `json:"acceptance,omitempty"`   // only in GET responses: the refiner's done criteria (qa.go)
}

// getTask accepts the task number, bare ("42") or keyed ("OSF-42"), so the
// UI can deep-link by key.
func (s *Server) getTask(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	ref := r.PathValue("tid")
	num, err := strconv.ParseInt(ref[strings.LastIndexByte(ref, '-')+1:], 10, 32)
	if err != nil || num <= 0 {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	t, err := s.Q.GetTaskByNumber(ctx, store.GetTaskByNumberParams{ProjectID: pid, UserID: userID(ctx), Number: int32(num)})
	if s.boardErr(w, r, err, "") {
		return
	}
	tags, err := s.Q.ListTaskTagIDs(ctx, t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	link, err := s.taskLink(r, t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	blockers, err := s.Q.ListTaskBlockers(ctx, t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	events, err := s.Q.ListTaskAgentEvents(ctx, t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	att, err := s.attachments(ctx, pid.String(), t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	checklist, err := s.Q.ListChecklist(ctx, t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	discussion, err := comments(ctx, s.Q, t.ID, sheetComments)
	if s.boardErr(w, r, err, "") {
		return
	}
	assignees, err := s.Q.ListTaskAssigneeIDs(ctx, t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	watchers, err := s.Q.ListTaskWatcherIDs(ctx, t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	subtasks, err := s.Q.ListSubtasks(ctx, store.ListSubtasksParams{ProjectID: pid, ParentID: t.ID})
	if s.boardErr(w, r, err, "") {
		return
	}
	var parent *parentJSON
	if t.ParentID.Valid {
		// ErrNoRows: the parent was deleted since; the FK has already promoted t.
		if p, err := s.Q.GetTask(ctx, store.GetTaskParams{ID: t.ParentID, ProjectID: pid}); err == nil {
			parent = &parentJSON{Number: p.Number, Title: p.Title}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			s.boardErr(w, r, err, "")
			return
		}
	}
	var release *store.TaskReleaseRow
	if rel, err := s.Q.TaskRelease(ctx, t.ID); err == nil {
		release = &rel
	} else if !errors.Is(err, pgx.ErrNoRows) {
		s.boardErr(w, r, err, "")
		return
	}
	acceptance, err := s.Q.ListAcceptance(ctx, t.ID)
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, taskJSON{t, orEmpty(tags), link, orEmpty(blockers), events, att, orEmpty(checklist), discussion, orEmpty(assignees), orEmpty(watchers), orEmpty(subtasks), parent, release, acceptance})
}

// updateTask: partial; absent fields kept, null clears.
func (s *Server) updateTask(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	var b taskBody
	if !decode(w, r, &b) {
		return
	}
	if b.StatusID.set {
		http.Error(w, "use POST …/move to change status", http.StatusBadRequest)
		return
	}
	var t store.Task
	var tags []pgtype.UUID
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		ctx := r.Context()
		if t, err = updateTaskTx(ctx, q, pid, tid, b, audit.User(userID(ctx))); err != nil {
			return err
		}
		tags, err = q.ListTaskTagIDs(ctx, tid)
		return err
	})
	if invalidResp(w, err) || s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, taskJSON{Task: t, TagIDs: orEmpty(tags)})
}

// updateTaskTx applies b (all but status_id) to task tid of pid and records
// task.update as actor: the board's PATCH and the agent's (PATCH
// /agent/tasks/{key}) share one validation. The caller holds the project
// lock. A rejected value is an invalidErr (400); no such task, ErrNoRows.
func updateTaskTx(ctx context.Context, q *store.Queries, pid, tid pgtype.UUID, b taskBody, actor audit.Actor) (store.Task, error) {
	t, err := q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid})
	if err != nil {
		return t, err
	}
	wasArchived := t.ArchivedAt.Valid
	if msg := b.apply(&t); msg != "" {
		return t, invalidErr(msg)
	}
	if wasArchived && !t.ArchivedAt.Valid { // a restored task takes up a slot of its column again
		st, err := q.GetStatus(ctx, store.GetStatusParams{ID: t.StatusID, ProjectID: pid})
		if err != nil {
			return t, err
		}
		if err = q.WipRoom(ctx, st, 1); err != nil {
			return t, err
		}
	}
	if b.ParentID.set && t.ParentID.Valid {
		if msg, err := checkParent(ctx, q, pid, tid, t.ParentID); err != nil {
			return t, err
		} else if msg != "" {
			return t, invalidErr(msg)
		}
	}
	if linked, err := q.TaskLinked(ctx, tid); err != nil {
		return t, err
	} else if linked && (utf8.RuneCountInString(t.Title) > 256 || utf8.RuneCountInString(t.Description) > 65536) {
		return t, invalidErr("linked to a GitHub issue: title up to 256, description up to 65536 characters")
	}
	t, err = q.UpdateTask(ctx, store.UpdateTaskParams{
		ID: tid, ProjectID: pid, Title: t.Title, Description: t.Description, Priority: t.Priority,
		StartAt: t.StartAt, DueAt: t.DueAt, EstimateMin: t.EstimateMin, ArchivedAt: t.ArchivedAt, Actionable: t.Actionable,
		ParentID: t.ParentID,
	})
	if err != nil {
		return t, err
	}
	b.StatusID = opt[pgtype.UUID]{} // a status change is recorded by its own task.move
	detail := map[string]any{"fields": setFields(b)}
	if b.Archived.set {
		detail["archived"] = t.ArchivedAt.Valid
	}
	return t, audit.Record(ctx, q, pid, tid, actor, "task.update", detail)
}

// invalidResp writes 400 for an invalidErr in err.
func invalidResp(w http.ResponseWriter, err error) bool {
	var bad invalidErr
	return errors.As(err, &bad) && badRequest(w, string(bad))
}

// moveTask: {"status_id": uuid, "after_id": uuid|null}; null = top of column.
// The server finds the following neighbour itself, so a stale client can't
// send an inconsistent pair.
func (s *Server) moveTask(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	var b struct {
		StatusID pgtype.UUID `json:"status_id"`
		AfterID  pgtype.UUID `json:"after_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	if !b.StatusID.Valid || b.AfterID == tid {
		http.Error(w, "status_id required; after_id can't be the task itself", http.StatusBadRequest)
		return
	}
	var t store.Task
	var tags []pgtype.UUID
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		ctx := r.Context()
		if t, err = moveTaskTx(ctx, q, pid, tid, b.StatusID, b.AfterID, audit.User(userID(ctx))); err != nil {
			return err
		}
		tags, err = q.ListTaskTagIDs(ctx, tid)
		return err
	})
	if invalidResp(w, err) || s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, taskJSON{Task: t, TagIDs: orEmpty(tags)})
}

// moveTaskTx moves task tid of pid into status sid after afterID (invalid =
// top of the column) and records task.move as actor: the board's move and an
// agent's status change share it. The caller holds the project lock. A bad
// status or neighbour is an invalidErr (400); no such task, ErrNoRows; a
// column that enforces its WIP limit and is full, *store.WipLimitErr (409).
// Reordering inside a full column is fine, and archived tasks take no slot.
func moveTaskTx(ctx context.Context, q *store.Queries, pid, tid, sid, afterID pgtype.UUID, actor audit.Actor) (store.Task, error) {
	var t store.Task
	old, err := q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid})
	if err != nil {
		return t, err
	}
	from, err := q.GetStatus(ctx, store.GetStatusParams{ID: old.StatusID, ProjectID: pid})
	if err != nil {
		return t, err
	}
	to, err := q.GetStatus(ctx, store.GetStatusParams{ID: sid, ProjectID: pid})
	if errors.Is(err, pgx.ErrNoRows) {
		return t, invalidErr("status_id is not a status of this project")
	} else if err != nil {
		return t, err
	}
	if from.ID != to.ID && !old.ArchivedAt.Valid {
		if err = q.WipRoom(ctx, to, 1); err != nil {
			return t, err
		}
	}
	// Neighbours are re-read if the column gets rebalanced: a repeated
	// drop between the same two cards would otherwise grow the key
	// until its page cursor passes decodeCursor's 512-byte cap.
	pos, err := keyBetweenOrRebalance(ctx, q, sid, func() (string, string, error) {
		after := ""
		if afterID.Valid {
			after, err = q.TaskPosition(ctx, store.TaskPositionParams{ID: afterID, ProjectID: pid, StatusID: sid})
			if errors.Is(err, pgx.ErrNoRows) {
				return "", "", invalidErr("after_id is not a task in that status")
			} else if err != nil {
				return "", "", err
			}
		}
		next, err := q.NextTaskPosition(ctx, store.NextTaskPositionParams{StatusID: sid, After: after, MovingID: tid})
		return after, next, err
	})
	if err != nil {
		return t, err
	}
	if t, err = q.MoveTask(ctx, store.MoveTaskParams{Position: pos, ID: tid, ProjectID: pid, StatusID: sid}); err != nil {
		return t, err
	}
	return t, audit.Record(ctx, q, pid, tid, actor, "task.move", map[string]any{"from": from.Name, "to": to.Name})
}

func (s *Server) deleteTask(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	// A linked task leaves a tombstone, so the next issue event or reconcile
	// doesn't re-import it (ADR-I07). The issue stays open on GitHub. Another
	// user's task: DeleteTask hits 0 rows and the tx (tombstone, audit) rolls back.
	ctx := r.Context()
	var n int64
	err := s.tx(ctx, func(q *store.Queries) (err error) {
		var detail any
		if link, err := q.GetLinkByTask(ctx, tid); err == nil {
			detail = map[string]any{"issue": link.IssueNumber}
		} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err = q.IgnoreTaskIssue(ctx, store.IgnoreTaskIssueParams{TaskID: tid, ProjectID: pid}); err != nil {
			return err
		}
		if n, err = q.DeleteTask(ctx, store.DeleteTaskParams{ID: tid, ID_2: pid, UserID: userID(ctx)}); err == nil && n == 0 {
			return pgx.ErrNoRows
		} else if err != nil {
			return err
		}
		return record(r, q, pid, tid, "task.delete", detail)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	s.writeRows(w, r, n, err)
}

// approveTask: a member OKs a refined task the policy held (high blast radius
// or a protected path), so coding agents may take it. 409 if nothing to approve.
func (s *Server) approveTask(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	var t store.Task
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		t, err = q.ApproveTask(r.Context(), store.ApproveTaskParams{UserID: userID(r.Context()), ID: tid, ProjectID: pid})
		if errors.Is(err, pgx.ErrNoRows) {
			if _, err = q.GetTask(r.Context(), store.GetTaskParams{ID: tid, ProjectID: pid}); err == nil {
				return errNothing
			}
		}
		if err != nil {
			return err
		}
		if err = record(r, q, pid, tid, "task.approve", nil); err != nil {
			return err
		}
		return notify.Fanout(r.Context(), q, pid, tid, "task.approve", nil, audit.User(userID(r.Context())))
	})
	if errors.Is(err, errNothing) {
		http.Error(w, "this task doesn't need approval, or is already approved", http.StatusConflict)
		return
	}
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, t)
}

var errNothing = errors.New("nothing to do")

// attachTag is idempotent; a task or tag of another project → 404 (composite FK).
func (s *Server) attachTag(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	tagID, ok := pathID(w, r, "tag_id")
	if !ok {
		return
	}
	n, err := s.recordedRows(r, pid, tid, "task.tag", map[string]any{"tag_id": tagID}, func(q *store.Queries) (int64, error) {
		return q.AttachTag(r.Context(), store.AttachTagParams{TaskID: tid, TagID: tagID, ProjectID: pid, UserID: userID(r.Context())})
	})
	if isPg(err, "23503") {
		http.NotFound(w, r)
		return
	}
	s.writeRows(w, r, n, err)
}

func (s *Server) detachTag(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	tagID, ok := pathID(w, r, "tag_id")
	if !ok {
		return
	}
	n, err := s.recordedRows(r, pid, tid, "task.untag", map[string]any{"tag_id": tagID}, func(q *store.Queries) (int64, error) {
		return q.DetachTag(r.Context(), store.DetachTagParams{TaskID: tid, TagID: tagID, ID: pid, UserID: userID(r.Context())})
	})
	s.writeRows(w, r, n, err)
}

// taskPerson: PUT/DELETE of an assignee or watcher (board.md phase 3).
// Idempotent, one audit row per call; a task of another project → 404, a
// uid that isn't a member → 422 (composite FK to project_members).
// write reports whether it changed anything; notifications fan out only
// then, so a repeated PUT doesn't re-notify (the audit row still records
// every call).
func (s *Server) taskPerson(action string, write func(q *store.Queries, ctx context.Context, pid, tid, uid pgtype.UUID) (bool, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pid, tid, ok := pathIDs(w, r, "tid")
		if !ok {
			return
		}
		uid, ok := pathID(w, r, "uid")
		if !ok {
			return
		}
		err := s.inProject(r, pid, func(q *store.Queries) error {
			ctx := r.Context()
			if _, err := q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); err != nil {
				return err
			}
			changed, err := write(q, ctx, pid, tid, uid)
			if err != nil {
				return err
			}
			detail := map[string]any{"user_id": uid}
			if err := record(r, q, pid, tid, action, detail); err != nil {
				return err
			}
			if !changed {
				return nil
			}
			return notify.Fanout(ctx, q, pid, tid, action, detail, audit.User(userID(ctx)))
		})
		if isPg(err, "23503") {
			http.Error(w, "not a member of this project", http.StatusUnprocessableEntity)
			return
		}
		if s.boardErr(w, r, err, "") {
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// ---------- dependencies (agent-queue.md) ----------

// addBlocker: tid is blocked by bid. Idempotent; both must be tasks of the
// project (else 404); a cycle → 409. Under the project lock, so two
// concurrent adds can't close a cycle together.
func (s *Server) addBlocker(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	bid, ok := pathID(w, r, "bid")
	if !ok {
		return
	}
	if bid == tid {
		http.Error(w, "a task can't block itself", http.StatusBadRequest)
		return
	}
	err := s.inProject(r, pid, func(q *store.Queries) error {
		ctx := r.Context()
		for _, id := range []pgtype.UUID{tid, bid} {
			if _, err := q.GetTask(ctx, store.GetTaskParams{ID: id, ProjectID: pid}); err != nil {
				return err
			}
		}
		if cycle, err := q.WouldCycle(ctx, store.WouldCycleParams{TaskID: tid, BlockerID: bid}); err != nil {
			return err
		} else if cycle {
			return errCycle
		}
		n, err := q.AddDependency(ctx, store.AddDependencyParams{ProjectID: pid, TaskID: tid, BlockerID: bid, Source: "user"})
		if err != nil || n == 0 { // already there: nothing changed
			return err
		}
		return record(r, q, pid, tid, "task.block", map[string]any{"blocker_id": bid})
	})
	if errors.Is(err, errCycle) {
		http.Error(w, "that would make a dependency cycle", http.StatusConflict)
		return
	}
	if s.boardErr(w, r, err, "") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errCycle = errors.New("dependency cycle")

func (s *Server) removeBlocker(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	bid, ok := pathID(w, r, "bid")
	if !ok {
		return
	}
	n, err := s.recordedRows(r, pid, tid, "task.unblock", map[string]any{"blocker_id": bid}, func(q *store.Queries) (int64, error) {
		return q.RemoveDependency(r.Context(), store.RemoveDependencyParams{TaskID: tid, BlockerID: bid, ID: pid, UserID: userID(r.Context())})
	})
	s.writeRows(w, r, n, err)
}

// getReady: tasks in agent columns, ready ones ranked first (rank 1 per role
// = what an agent of that role gets next), then held-back ones with their reasons.
func (s *Server) getReady(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if _, err := s.Q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)}); s.boardErr(w, r, err, "") {
		return
	}
	facts, err := s.Q.QueueFacts(ctx, pid)
	if s.boardErr(w, r, err, "") {
		return
	}
	busy, err := s.Q.BusyTouches(ctx, pid)
	if s.boardErr(w, r, err, "") {
		return
	}
	mains, err := s.Q.ProjectMains(ctx, pid)
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": orEmpty(queue.Rank(facts, busy, mains, today()))})
}

// today in UTC, like due_at dates.
func today() time.Time { return time.Now().UTC().Truncate(24 * time.Hour) }

// ---------- tags ----------

type tagBody struct {
	Name       opt[string] `json:"name"`
	Color      opt[string] `json:"color"`
	TriageHint opt[string] `json:"triage_hint"` // PATCH only; "" / null clears
}

func (b tagBody) validate() (name, color pgtype.Text, msg string) {
	if b.Name.set {
		name = pgtype.Text{String: strings.TrimSpace(b.Name.or("")), Valid: true}
		if !runeLen(name.String, 1, 50) { // GitHub label limit (migration 000003)
			return name, color, "name must be 1-50 characters"
		}
	}
	if b.Color.set {
		color = pgtype.Text{String: strings.ToLower(b.Color.or("")), Valid: true}
		if !colorRe.MatchString(color.String) {
			return name, color, "color must be #rrggbb"
		}
	}
	return name, color, ""
}

func (s *Server) createTag(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b tagBody
	if !decode(w, r, &b) {
		return
	}
	if b.TriageHint.set {
		http.Error(w, "set triage_hint with PATCH", http.StatusBadRequest)
		return
	}
	if !b.Color.set {
		b.Color = opt[string]{set: true, v: ptr("#87909e")}
	}
	name, color, msg := b.validate()
	if !name.Valid {
		msg = "name required"
	}
	if badRequest(w, msg) {
		return
	}
	var tag store.Tag
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		if tag, err = q.CreateTag(r.Context(), store.CreateTagParams{Name: name.String, Color: color.String, ProjectID: pid, UserID: userID(r.Context())}); err != nil {
			return err
		}
		return record(r, q, pid, noTask, "tag.create", map[string]any{"tag_id": tag.ID, "name": tag.Name})
	})
	if s.boardErr(w, r, err, "tag name already used") {
		return
	}
	writeJSON(w, http.StatusCreated, tag)
}

func (s *Server) updateTag(w http.ResponseWriter, r *http.Request) {
	pid, tagID, ok := pathIDs(w, r, "tag_id")
	if !ok {
		return
	}
	var b tagBody
	if !decode(w, r, &b) {
		return
	}
	name, color, msg := b.validate()
	hint, hmsg := readHint(b.TriageHint)
	if badRequest(w, msg) || badRequest(w, hmsg) {
		return
	}
	var tag store.Tag
	err := s.tx(r.Context(), func(q *store.Queries) (err error) {
		ctx := r.Context()
		if tag, err = q.UpdateTag(ctx, store.UpdateTagParams{Name: name, Color: color, ID: tagID, ProjectID: pid, UserID: userID(ctx)}); err != nil {
			return err
		}
		if b.TriageHint.set {
			tag.TriageHint = hint
			if _, err = q.SetTagHint(ctx, store.SetTagHintParams{Hint: hint, ID: tagID, ProjectID: pid, UserID: userID(ctx)}); err != nil {
				return err
			}
		}
		return record(r, q, pid, noTask, "tag.update", map[string]any{"tag_id": tagID, "name": tag.Name, "fields": setFields(b)})
	})
	if s.boardErr(w, r, err, "tag name already used") {
		return
	}
	writeJSON(w, http.StatusOK, tag)
}

func (s *Server) deleteTag(w http.ResponseWriter, r *http.Request) {
	pid, tagID, ok := pathIDs(w, r, "tag_id")
	if !ok {
		return
	}
	n, err := s.recordedRows(r, pid, noTask, "tag.delete", map[string]any{"tag_id": tagID}, func(q *store.Queries) (int64, error) {
		return q.DeleteTag(r.Context(), store.DeleteTagParams{ID: tagID, ID_2: pid, UserID: userID(r.Context())})
	})
	s.writeRows(w, r, n, err)
}

// ---------- helpers ----------

// errRollback aborts a tx after fn recorded a 400 message.
var errRollback = errors.New("rollback")

func (s *Server) tx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := fn(s.Q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// inProject runs fn in a tx holding the project row lock; not the user's → ErrNoRows.
func (s *Server) inProject(r *http.Request, pid pgtype.UUID, fn func(q *store.Queries) error) error {
	return s.tx(r.Context(), func(q *store.Queries) error {
		if _, err := q.LockProject(r.Context(), store.LockProjectParams{ID: pid, UserID: userID(r.Context())}); err != nil {
			return err
		}
		return fn(q)
	})
}

// boardErr: ErrNoRows → 404, unique/FK violation → 409 conflict (when
// conflict != ""), a full column → 409 wip_limit, CHECK violation → 400,
// errRollback → nothing (caller writes 400), else 500.
func (s *Server) boardErr(w http.ResponseWriter, r *http.Request, err error, conflict string) bool {
	var full *store.WipLimitErr
	switch {
	case err == nil:
		return false
	case errors.As(err, &full):
		http.Error(w, full.Error(), http.StatusConflict)
	case errors.Is(err, errRollback):
		return false
	case errors.Is(err, pgx.ErrNoRows):
		http.NotFound(w, r)
	case conflict != "" && (isPg(err, "23505") || isPg(err, "23503")):
		http.Error(w, conflict, http.StatusConflict)
	case isPg(err, "23514"):
		http.Error(w, "invalid value", http.StatusBadRequest)
	default:
		s.fail(w, r, err)
	}
	return true
}

func badRequest(w http.ResponseWriter, msg string) bool {
	if msg == "" {
		return false
	}
	http.Error(w, msg, http.StatusBadRequest)
	return true
}

func isPg(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)) // 100k-char description, 4 B/rune worst case
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		http.Error(w, "invalid JSON body", http.StatusBadRequest)
		return false
	}
	return true
}

func pathID(w http.ResponseWriter, r *http.Request, name string) (pgtype.UUID, bool) {
	var id pgtype.UUID
	if id.Scan(r.PathValue(name)) != nil {
		http.NotFound(w, r)
		return id, false
	}
	return id, true
}

func pathIDs(w http.ResponseWriter, r *http.Request, child string) (pgtype.UUID, pgtype.UUID, bool) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return pid, pid, false
	}
	cid, ok := pathID(w, r, child)
	return pid, cid, ok
}

// opt distinguishes an absent JSON field (set=false) from null (set, v=nil).
type opt[T any] struct {
	set bool
	v   *T
}

func (o *opt[T]) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		o.v = nil
		return nil
	}
	o.v = new(T)
	return json.Unmarshal(b, o.v)
}

func (o opt[T]) or(def T) T {
	if o.v == nil {
		return def
	}
	return *o.v
}

func int4(o opt[int32]) pgtype.Int4 {
	if o.v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: *o.v, Valid: true}
}

func date(o opt[string]) (pgtype.Date, bool) {
	if o.v == nil {
		return pgtype.Date{}, true
	}
	t, err := time.Parse(time.DateOnly, *o.v)
	return pgtype.Date{Time: t, Valid: true}, err == nil
}

var colorRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func runeLen(s string, lo, hi int) bool {
	n := utf8.RuneCountInString(s)
	return n >= lo && n <= hi
}

func orEmpty[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

func ptr[T any](v T) *T { return &v }
