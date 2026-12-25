package api

// Bulk actions on the board (docs/architecture/board.md, phase 2).

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// maxBulkTasks bounds one bulk request, like maxBulkTriage.
const maxBulkTasks = 500

type bulkBody struct {
	Action   string             `json:"action"` // move | priority | tag | archive | delete
	TaskIDs  []pgtype.UUID      `json:"task_ids"`
	StatusID pgtype.UUID        `json:"status_id"` // move
	Priority store.TaskPriority `json:"priority"`  // priority
	TagID    pgtype.UUID        `json:"tag_id"`    // tag
}

func (b bulkBody) validate() string {
	switch {
	case len(b.TaskIDs) == 0 || len(b.TaskIDs) > maxBulkTasks:
		return fmt.Sprintf("task_ids must list 1-%d tasks", maxBulkTasks)
	case b.Action == "move":
		if !b.StatusID.Valid {
			return "status_id required"
		}
	case b.Action == "priority":
		if !b.Priority.Valid() {
			return "priority must be urgent, high, normal, low or none"
		}
	case b.Action == "tag":
		if !b.TagID.Valid {
			return "tag_id required"
		}
	case b.Action != "archive" && b.Action != "delete":
		return "action must be move, priority, tag, archive or delete"
	}
	return ""
}

// bulkTasks applies one action to many tasks: all of them, or (any unknown or
// foreign id, any error) none. One audit event per request.
func (s *Server) bulkTasks(w http.ResponseWriter, r *http.Request) {
	pid, ok := pathUUID(w, r)
	if !ok {
		return
	}
	var b bulkBody
	if !decode(w, r, &b) || badRequest(w, b.validate()) {
		return
	}
	var invalid string
	err := s.inProject(r, pid, func(q *store.Queries) error {
		ctx := r.Context()
		p, err := q.GetProject(ctx, store.GetProjectParams{ID: pid, UserID: userID(ctx)})
		if err != nil {
			return err
		}
		detail := map[string]any{}
		var to store.BoardStatus // move: the target column
		var entering int64       // move: tasks that take a new slot there
		switch b.Action {
		case "move":
			to, err = q.GetStatus(ctx, store.GetStatusParams{ID: b.StatusID, ProjectID: pid})
			if errors.Is(err, pgx.ErrNoRows) {
				invalid = "status_id is not a status of this project"
				return errRollback
			} else if err != nil {
				return err
			}
			detail["status_id"], detail["to"] = b.StatusID, to.Name
		case "priority":
			detail["priority"] = b.Priority
		case "tag":
			detail["tag_id"] = b.TagID
		}

		seen := map[pgtype.UUID]bool{}
		ids := []pgtype.UUID{} // selection order, without repeats
		keys := []string{}
		for _, id := range b.TaskIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			t, err := q.GetTask(ctx, store.GetTaskParams{ID: id, ProjectID: pid})
			if err != nil {
				return err // not a task of this project: 404, nothing written
			}
			ids = append(ids, id)
			keys = append(keys, fmt.Sprintf("%s-%d", p.Key, t.Number))

			switch b.Action {
			case "move": // after the loop
				if t.StatusID != to.ID && !t.ArchivedAt.Valid {
					entering++
				}
			case "delete": // archived only; linked tasks leave a tombstone, as single delete (ADR-I07)
				if !t.ArchivedAt.Valid {
					invalid = "only archived tasks can be deleted"
					return errRollback
				}
				if _, err = q.IgnoreTaskIssue(ctx, store.IgnoreTaskIssueParams{TaskID: id, ProjectID: pid}); err != nil {
					return err
				}
				if n, err := q.DeleteTask(ctx, store.DeleteTaskParams{ID: id, ID_2: pid, UserID: userID(ctx)}); err != nil {
					return err
				} else if n == 0 {
					return pgx.ErrNoRows
				}
			case "priority", "archive":
				patch := taskBody{}
				if b.Action == "priority" {
					patch.Priority = opt[store.TaskPriority]{set: true, v: &b.Priority}
				} else {
					patch.Archived = opt[bool]{set: true, v: ptr(true)}
				}
				// apply also validates the whole row; a stored row already passes
				if invalid = patch.apply(&t); invalid != "" {
					return errRollback
				}
				if _, err = q.UpdateTask(ctx, store.UpdateTaskParams{
					ID: id, ProjectID: pid, Title: t.Title, Description: t.Description, Priority: t.Priority,
					StartAt: t.StartAt, DueAt: t.DueAt, EstimateMin: t.EstimateMin, ArchivedAt: t.ArchivedAt, Actionable: t.Actionable,
				}); err != nil {
					return err
				}
			}
		}
		if b.Action == "move" {
			if err = q.WipRoom(ctx, to, entering); err != nil {
				return err // all or nothing: 409 even if some would fit
			}
			// Columns read newest first (OSF-101): the moved tasks go on top of
			// the target column, in selection order. Prepending last to first
			// keeps keys short (one char per ~61 tasks; TopTaskPosition
			// rebalances past board.RebalanceLen).
			for i := len(ids) - 1; i >= 0; i-- {
				if err = q.MoveTaskToTop(ctx, pid, ids[i], b.StatusID); err != nil {
					return err
				}
			}
		}
		if b.Action == "tag" {
			if err = q.AttachTagToTasks(ctx, store.AttachTagToTasksParams{ProjectID: pid, TaskIds: ids, TagID: b.TagID}); err != nil {
				return err
			}
		}
		detail["count"], detail["tasks"] = len(ids), keys
		return record(r, q, pid, noTask, "task.bulk_"+b.Action, detail)
	})
	if isPg(err, "23503") { // tag of another project, or none
		http.NotFound(w, r)
		return
	}
	if badRequest(w, invalid) || s.boardErr(w, r, err, "") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
