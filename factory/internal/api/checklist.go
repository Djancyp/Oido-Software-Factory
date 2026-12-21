package api

// Checklists on tasks (docs/architecture/board.md, phase 2). Every write runs
// under the project lock (inProject) and addresses items by project, task and
// item id together, so an id from elsewhere is a 404.

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/board"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// MaxChecklistItems caps one task's checklist.
const MaxChecklistItems = 200

const (
	badItemText = "text must be 1-500 characters"
	badAfterID  = "after_id is not an item of this checklist"
)

type checklistCount struct {
	Done  int32 `json:"done"`
	Total int32 `json:"total"`
}

func checklistIDs(w http.ResponseWriter, r *http.Request) (pid, tid, itemID pgtype.UUID, ok bool) {
	if pid, tid, ok = pathIDs(w, r, "tid"); ok {
		itemID, ok = pathID(w, r, "item_id")
	}
	return
}

// checklistKey: a position right after item `after` (NULL = the top), ignoring
// the item being moved (NULL when adding). after not in the list → ErrNoRows.
func checklistKey(r *http.Request, q *store.Queries, pid, tid, after, moving pgtype.UUID) (string, error) {
	prev := ""
	if after.Valid {
		var err error
		if prev, err = q.ChecklistItemPosition(r.Context(), store.ChecklistItemPositionParams{ID: after, TaskID: tid, ProjectID: pid}); err != nil {
			return "", err
		}
	}
	next, err := q.NextChecklistPosition(r.Context(), store.NextChecklistPositionParams{TaskID: tid, After: prev, MovingID: moving})
	if err != nil {
		return "", err
	}
	return board.KeyBetween(prev, next)
}

// addChecklistItem: {"text", "after_id"?}; without after_id it goes last.
func (s *Server) addChecklistItem(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	var b struct {
		Text    string      `json:"text"`
		AfterID pgtype.UUID `json:"after_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	b.Text = strings.TrimSpace(b.Text)
	if !runeLen(b.Text, 1, 500) {
		badRequest(w, badItemText)
		return
	}
	var item store.ChecklistItem
	var invalid string
	err := s.inProject(r, pid, func(q *store.Queries) error {
		ctx := r.Context()
		if _, err := q.GetTask(ctx, store.GetTaskParams{ID: tid, ProjectID: pid}); err != nil {
			return err
		}
		n, err := q.CountChecklist(ctx, tid)
		if err != nil {
			return err
		}
		if n >= MaxChecklistItems {
			invalid = fmt.Sprintf("a checklist holds at most %d items", MaxChecklistItems)
			return errRollback
		}
		var pos string
		if b.AfterID.Valid {
			pos, err = checklistKey(r, q, pid, tid, b.AfterID, pgtype.UUID{})
			if errors.Is(err, pgx.ErrNoRows) {
				invalid = badAfterID
				return errRollback
			}
		} else if pos, err = q.LastChecklistPosition(ctx, tid); err == nil {
			pos, err = board.KeyBetween(pos, "")
		}
		if err != nil {
			return err
		}
		if item, err = q.CreateChecklistItem(ctx, store.CreateChecklistItemParams{ProjectID: pid, TaskID: tid, Text: b.Text, Position: pos}); err != nil {
			return err
		}
		return record(r, q, pid, tid, "task.checklist_add", map[string]any{"item_id": item.ID})
	})
	if badRequest(w, invalid) || s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

type checklistPatch struct {
	Text opt[string] `json:"text"`
	Done opt[bool]   `json:"done"`
}

// updateChecklistItem: partial; absent fields are kept.
func (s *Server) updateChecklistItem(w http.ResponseWriter, r *http.Request) {
	pid, tid, itemID, ok := checklistIDs(w, r)
	if !ok {
		return
	}
	var b checklistPatch
	if !decode(w, r, &b) {
		return
	}
	p := store.UpdateChecklistItemParams{ID: itemID, TaskID: tid, ProjectID: pid}
	detail := map[string]any{"item_id": itemID, "fields": setFields(b)}
	if b.Text.set {
		p.Text = pgtype.Text{String: strings.TrimSpace(b.Text.or("")), Valid: true}
		if !runeLen(p.Text.String, 1, 500) {
			badRequest(w, badItemText)
			return
		}
	}
	if b.Done.set {
		if b.Done.v == nil {
			badRequest(w, "done must be true or false")
			return
		}
		p.Done = pgtype.Bool{Bool: *b.Done.v, Valid: true}
		detail["done"] = *b.Done.v
	}
	if !b.Text.set && !b.Done.set {
		badRequest(w, "send text or done")
		return
	}
	var item store.ChecklistItem
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		if item, err = q.UpdateChecklistItem(r.Context(), p); err != nil {
			return err
		}
		return record(r, q, pid, tid, "task.checklist_update", detail)
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// moveChecklistItem: {"after_id": uuid|null}; null = top. As with moveTask,
// the server finds the following neighbour itself.
func (s *Server) moveChecklistItem(w http.ResponseWriter, r *http.Request) {
	pid, tid, itemID, ok := checklistIDs(w, r)
	if !ok {
		return
	}
	var b struct {
		AfterID pgtype.UUID `json:"after_id"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.AfterID == itemID {
		badRequest(w, "after_id can't be the item itself")
		return
	}
	var item store.ChecklistItem
	var invalid string
	err := s.inProject(r, pid, func(q *store.Queries) error {
		ctx := r.Context()
		if _, err := q.ChecklistItemPosition(ctx, store.ChecklistItemPositionParams{ID: itemID, TaskID: tid, ProjectID: pid}); err != nil {
			return err
		}
		pos, err := checklistKey(r, q, pid, tid, b.AfterID, itemID)
		if errors.Is(err, pgx.ErrNoRows) {
			invalid = badAfterID
			return errRollback
		} else if err != nil {
			return err
		}
		if item, err = q.MoveChecklistItem(ctx, store.MoveChecklistItemParams{Position: pos, ID: itemID, TaskID: tid, ProjectID: pid}); err != nil {
			return err
		}
		return record(r, q, pid, tid, "task.checklist_move", map[string]any{"item_id": itemID})
	})
	if badRequest(w, invalid) || s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) deleteChecklistItem(w http.ResponseWriter, r *http.Request) {
	pid, tid, itemID, ok := checklistIDs(w, r)
	if !ok {
		return
	}
	err := s.inProject(r, pid, func(q *store.Queries) error {
		n, err := q.DeleteChecklistItem(r.Context(), store.DeleteChecklistItemParams{ID: itemID, TaskID: tid, ProjectID: pid})
		if err != nil {
			return err
		}
		if n == 0 {
			return pgx.ErrNoRows
		}
		return record(r, q, pid, tid, "task.checklist_delete", map[string]any{"item_id": itemID})
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
