// Package notify creates in-app notifications for audited project events.
package notify

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/audit"
	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Rules maps audited actions to recipient families. Unlisted actions have no
// notification fan-out. The "detail" family notifies the user named by
// detail.user_id; the "task" family notifies the task's assignees and watchers;
// the "stuck" family also the developer whose agent holds it, and the project
// owner when there is nobody else.
var Rules = map[string]string{
	"task.flag":     "stuck",
	"member.add":    "detail",
	"task.assign":   "detail",
	"task.approve":  "task",
	"agent.release": "task",
	"pr.feedback":   "task",
}

// Dedupe removes duplicate and invalid recipient IDs.
func Dedupe(ids []pgtype.UUID) []pgtype.UUID {
	seen := make(map[[16]byte]struct{}, len(ids))
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if !id.Valid {
			continue
		}
		if _, exists := seen[id.Bytes]; exists {
			continue
		}
		seen[id.Bytes] = struct{}{}
		out = append(out, id)
	}
	return out
}

func detailID(detail any) pgtype.UUID {
	var id pgtype.UUID
	m, ok := detail.(map[string]any)
	if !ok {
		return id
	}
	value, ok := m["user_id"]
	if !ok {
		return id
	}
	switch v := value.(type) {
	case pgtype.UUID:
		return v
	case string:
		_ = id.Scan(v)
	}
	return id
}

// Resolve returns the deduplicated recipients for an audited action.
func Resolve(ctx context.Context, q *store.Queries, project, task pgtype.UUID, action string, detail any, actor audit.Actor) ([]pgtype.UUID, error) {
	rule, listed := Rules[action]
	if !listed {
		return nil, nil
	}

	var ids []pgtype.UUID
	switch rule {
	case "detail":
		if id := detailID(detail); id.Valid {
			ids = append(ids, id)
		}
	case "task":
		assignees, err := q.ListTaskAssigneeIDs(ctx, task)
		if err != nil {
			return nil, err
		}
		watchers, err := q.ListTaskWatcherIDs(ctx, task)
		if err != nil {
			return nil, err
		}
		ids = append(ids, assignees...)
		ids = append(ids, watchers...)
	case "stuck":
		var err error
		if ids, err = q.FlagRecipients(ctx, store.FlagRecipientsParams{TaskID: task, ProjectID: project}); err != nil {
			return nil, err
		}
	}

	ids = Dedupe(ids)
	excluded := pgtype.UUID{}
	switch actor.Kind {
	case store.AuditActorUser:
		excluded = actor.ID
	case store.AuditActorAgent:
		owner, err := q.GetAgentTokenOwner(ctx, store.GetAgentTokenOwnerParams{ID: actor.ID, ProjectID: project})
		if err != nil {
			return nil, err
		}
		excluded = owner
	}

	if excluded.Valid {
		filtered := ids[:0]
		for _, id := range ids {
			if id != excluded {
				filtered = append(filtered, id)
			}
		}
		ids = filtered
	}
	return ids, nil
}

// Subject names the task and project a notification is about so the bell can
// show it without a lookup per row.
type Subject struct {
	TaskTitle   string
	TaskKey     string
	ProjectName string
}

// Enrich returns detail as a JSON object with title/key (when a task is set)
// and project (for member.add) added. Non-object details are kept under
// "detail" so the subject fields are always present.
func Enrich(detail any, action string, c Subject) (json.RawMessage, error) {
	m := map[string]any{}
	if detail != nil {
		raw, err := json.Marshal(detail)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			m = map[string]any{"detail": json.RawMessage(raw)}
		} else if m == nil {
			m = map[string]any{}
		}
	}
	if c.TaskKey != "" {
		m["key"] = c.TaskKey
		m["title"] = c.TaskTitle
	}
	if action == "member.add" && c.ProjectName != "" {
		m["project"] = c.ProjectName
	}
	return json.Marshal(m)
}

func buildPayload(ctx context.Context, q *store.Queries, project, task pgtype.UUID, action string, detail any) (json.RawMessage, error) {
	var c Subject
	if task.Valid || action == "member.add" {
		p, err := q.ProjectBrief(ctx, project)
		if err != nil {
			return nil, err
		}
		c.ProjectName = p.Name
		if task.Valid {
			t, err := q.GetTask(ctx, store.GetTaskParams{ID: task, ProjectID: project})
			if err != nil {
				return nil, err
			}
			c.TaskTitle = t.Title
			c.TaskKey = fmt.Sprintf("%s-%d", p.Key, t.Number)
		}
	}
	return Enrich(detail, action, c)
}

// Fanout inserts one notification per resolved recipient in the caller's
// transaction. A notification insert error therefore rolls back the mutation.
func Fanout(ctx context.Context, q *store.Queries, project, task pgtype.UUID, action string, detail any, actor audit.Actor) error {
	ids, err := Resolve(ctx, q, project, task, action, detail, actor)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	payload, err := buildPayload(ctx, q, project, task, action, detail)
	if err != nil {
		return err
	}
	for _, id := range ids {
		_, err = q.CreateNotification(ctx, store.CreateNotificationParams{
			RecipientID: id,
			ProjectID:   project,
			TaskID:      task,
			Kind:        action,
			Payload:     payload,
		})
		if err != nil {
			return err
		}
	}
	return nil
}
