-- Lossy by nature: agent_events has foreign keys, so history of deleted
-- tasks and projects (and, later, non-agent actions) is not carried back.
CREATE TABLE agent_events (
    id          BIGSERIAL PRIMARY KEY,
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    token_id    UUID,
    kind        TEXT NOT NULL CHECK (kind IN ('claim', 'complete', 'release', 'expire', 'file', 'feedback')),
    detail      JSONB NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (project_id, task_id)  REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, token_id) REFERENCES agent_tokens(project_id, id) ON DELETE SET NULL (token_id)
);
CREATE INDEX agent_events_task_idx ON agent_events(task_id, created_at DESC);
CREATE INDEX agent_events_token_kind ON agent_events (token_id, kind, created_at);
INSERT INTO agent_events (project_id, task_id, token_id, kind, detail, created_at)
SELECT a.project_id, a.task_id, k.id, split_part(a.action, '.', 2), a.detail, a.created_at
FROM audit_events a
JOIN tasks t ON t.id = a.task_id AND t.project_id = a.project_id
LEFT JOIN agent_tokens k ON k.id = a.actor_id AND k.project_id = a.project_id
WHERE a.action IN ('agent.claim', 'agent.complete', 'agent.release', 'agent.expire', 'agent.file', 'pr.feedback')
ORDER BY a.id;
DROP TABLE audit_events;
DROP FUNCTION audit_append_only();
DROP FUNCTION audit_ensure_partitions(int);
DROP TYPE audit_actor;
