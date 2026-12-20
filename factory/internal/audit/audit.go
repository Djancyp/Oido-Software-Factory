// Package audit writes the project audit trail (docs/architecture/audit.md).
// Call Record with the transaction's queries, so the record commits or rolls
// back together with the change it describes.
package audit

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Djancyp/Oido-Software-Factory/factory/internal/store"
)

// Actor is who did it. Agent and User carry an id; the store fills in the
// name (and an agent's owner). GitHub, Triage and System name themselves.
type Actor struct {
	Kind store.AuditActor
	ID   pgtype.UUID
	Name string
}

func Agent(token pgtype.UUID) Actor { return Actor{Kind: store.AuditActorAgent, ID: token, Name: "a revoked agent"} }
func User(id pgtype.UUID) Actor     { return Actor{Kind: store.AuditActorUser, ID: id, Name: "a deleted user"} }

var (
	GitHub = Actor{Kind: store.AuditActorGithub, Name: "GitHub"}
	Triage = Actor{Kind: store.AuditActorTriage, Name: "Triage"}
	System = Actor{Kind: store.AuditActorSystem, Name: "Factory"}
)

// Record appends one event. action is "area.verb" (agent.claim, pr.feedback);
// task may be invalid for project-level events. detail must be small: no
// secrets, no transcripts.
func Record(ctx context.Context, q *store.Queries, project, task pgtype.UUID, who Actor, action string, detail any) error {
	if detail == nil {
		detail = map[string]any{}
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	return q.RecordAudit(ctx, store.RecordAuditParams{
		ProjectID: project, TaskID: task, ActorKind: who.Kind, ActorID: who.ID, ActorName: who.Name, Action: action, Detail: b,
	})
}
