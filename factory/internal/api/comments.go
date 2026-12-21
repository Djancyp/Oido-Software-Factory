package api

// Task comments (docs/architecture/board.md): markdown from members and from
// the agent holding the task. Stored as written; the storefront renders it
// with raw HTML off. A claim carries them, so agents read the discussion.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

const (
	maxComment = 10_000 // characters, as the table checks
	// claimComments and sheetComments: the newest N go out; older ones stay stored.
	claimComments = 50
	sheetComments = 500
	// maxCommentsPerDay caps one agent token: a looping agent can't flood a ticket.
	maxCommentsPerDay = 100
)

var errCommentCap = errors.New("daily comment cap")

// readComment decodes {"body": "markdown"}.
func readComment(w http.ResponseWriter, r *http.Request) (string, bool) {
	var b struct {
		Body string `json:"body"`
	}
	if !decode(w, r, &b) {
		return "", false
	}
	// only blank lines and trailing space go: leading spaces are markdown
	body := strings.TrimRight(strings.TrimLeft(b.Body, "\r\n"), " \t\r\n")
	if !runeLen(body, 1, maxComment) || strings.ContainsRune(body, 0) {
		badRequest(w, fmt.Sprintf("comment must be 1-%d characters", maxComment))
		return "", false
	}
	return body, true
}

// addComment stores the comment and records it in the audit feed, in q's tx.
// The record keeps only an excerpt: the trail is append-only and its detail small.
func addComment(ctx context.Context, q *store.Queries, pid, tid pgtype.UUID, who audit.Actor, body string) (store.AddCommentRow, error) {
	c, err := q.AddComment(ctx, store.AddCommentParams{ProjectID: pid, TaskID: tid, AuthorKind: who.Kind, AuthorID: who.ID, Body: body})
	if err != nil {
		return c, err
	}
	excerpt := []rune(strings.Join(strings.Fields(body), " "))
	if len(excerpt) > 200 {
		excerpt = append(excerpt[:199], '…')
	}
	return c, audit.Record(ctx, q, pid, tid, who, "task.comment", map[string]any{"comment_id": c.ID, "excerpt": string(excerpt)})
}

// comments lists a task's newest n comments, oldest first.
func comments(ctx context.Context, q *store.Queries, tid pgtype.UUID, n int32) ([]store.ListTaskCommentsRow, error) {
	rows, err := q.ListTaskComments(ctx, store.ListTaskCommentsParams{TaskID: tid, Lim: n})
	slices.Reverse(rows)
	return orEmpty(rows), err
}

// createComment: a member comments on a task.
func (s *Server) createComment(w http.ResponseWriter, r *http.Request) {
	pid, tid, ok := pathIDs(w, r, "tid")
	if !ok {
		return
	}
	body, ok := readComment(w, r)
	if !ok {
		return
	}
	var c store.AddCommentRow
	err := s.inProject(r, pid, func(q *store.Queries) (err error) {
		if _, err = q.GetTask(r.Context(), store.GetTaskParams{ID: tid, ProjectID: pid}); err != nil {
			return err
		}
		c, err = addComment(r.Context(), q, pid, tid, audit.User(userID(r.Context())), body)
		return err
	})
	if s.boardErr(w, r, err, "") {
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

// claimComment: the agent holding the task comments on it (204; 410 without a
// live claim).
func (s *Server) claimComment(w http.ResponseWriter, r *http.Request) {
	tid, ok := pathID(w, r, "tid")
	if !ok {
		return
	}
	body, ok := readComment(w, r)
	if !ok {
		return
	}
	s.withClaim(w, r, tid, func(ctx context.Context, q *store.Queries, c store.TaskClaim) error {
		if n, err := q.CountRecentComments(ctx, c.TokenID); err != nil {
			return err
		} else if n >= maxCommentsPerDay {
			return errCommentCap
		}
		_, err := addComment(ctx, q, c.ProjectID, tid, audit.Agent(c.TokenID), body)
		return err
	})
}
