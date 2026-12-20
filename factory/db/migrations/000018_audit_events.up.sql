-- Audit trail (docs/architecture/audit.md): one append-only history of what
-- happened on a project, by whom. No foreign keys: it outlives the tasks,
-- tokens and projects it mentions, so names and keys are copied in.
CREATE TYPE audit_actor AS ENUM ('user', 'agent', 'github', 'triage', 'system');

CREATE TABLE audit_events (
    id          BIGSERIAL,
    project_id  UUID NOT NULL,
    task_id     UUID,
    task_key    TEXT,                 -- snapshot, e.g. "OE-1"
    actor_kind  audit_actor NOT NULL,
    actor_id    UUID,                 -- user id or agent token id
    actor_user  UUID,                 -- the person: the user, or the agent token's owner
    actor_name  TEXT NOT NULL,        -- snapshot: "alice", "laptop · alice", "GitHub"
    action      TEXT NOT NULL CHECK (action ~ '^[a-z_]+\.[a-z_]+$'), -- e.g. agent.claim, pr.feedback
    detail      JSONB NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (created_at, id)
) PARTITION BY RANGE (created_at);
CREATE INDEX audit_events_project ON audit_events (project_id, id);
CREATE INDEX audit_events_task ON audit_events (task_id, id) WHERE task_id IS NOT NULL;
CREATE INDEX audit_events_actor ON audit_events (actor_id, action, created_at) WHERE actor_id IS NOT NULL;
-- Catches rows if a month's partition is ever missing; it should stay empty
-- (a row in it would block creating that month's partition).
CREATE TABLE audit_events_default PARTITION OF audit_events DEFAULT;

-- Monthly partitions from this month to `ahead` months on; the reaper calls
-- it hourly. Retention (later) is DROP TABLE of an old month.
CREATE FUNCTION audit_ensure_partitions(ahead int DEFAULT 2) RETURNS void LANGUAGE plpgsql AS $$
DECLARE m date;
BEGIN
    FOR i IN 0..ahead LOOP
        m := date_trunc('month', now() AT TIME ZONE 'UTC')::date + make_interval(months => i);
        EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF audit_events FOR VALUES FROM (%L) TO (%L)',
                       'audit_events_' || to_char(m, 'YYYY_MM'), m::timestamptz AT TIME ZONE 'UTC',
                       (m + interval '1 month')::timestamp AT TIME ZONE 'UTC');
    END LOOP;
END $$;

-- Append-only. The one escape is an operator session that sets
-- audit.maintenance = on (pseudonymising a deleted account, test cleanup).
CREATE FUNCTION audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('audit.maintenance', true) = 'on' THEN
        RETURN COALESCE(NEW, OLD);
    END IF;
    RAISE EXCEPTION 'audit_events is append-only';
END $$;
CREATE TRIGGER audit_append_only BEFORE UPDATE OR DELETE ON audit_events
    FOR EACH ROW EXECUTE FUNCTION audit_append_only();

-- Fold agent_events in: one history, one place.
SELECT audit_ensure_partitions();
DO $$
DECLARE m date;
BEGIN -- partitions for the months agent_events already spans
    FOR m IN SELECT DISTINCT date_trunc('month', created_at AT TIME ZONE 'UTC')::date FROM agent_events LOOP
        EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF audit_events FOR VALUES FROM (%L) TO (%L)',
                       'audit_events_' || to_char(m, 'YYYY_MM'), m::timestamp AT TIME ZONE 'UTC',
                       (m + interval '1 month')::timestamp AT TIME ZONE 'UTC');
    END LOOP;
END $$;
INSERT INTO audit_events (project_id, task_id, task_key, actor_kind, actor_id, actor_user, actor_name, action, detail, created_at)
SELECT e.project_id, e.task_id, p.key || '-' || t.number,
       CASE WHEN e.kind = 'feedback' THEN 'github' ELSE 'agent' END::audit_actor,
       e.token_id, k.user_id,
       CASE WHEN e.kind = 'feedback' THEN 'GitHub' ELSE COALESCE(k.name || ' · ' || u.name, 'a revoked agent') END,
       CASE WHEN e.kind = 'feedback' THEN 'pr.feedback' ELSE 'agent.' || e.kind END,
       e.detail, e.created_at
FROM agent_events e
JOIN tasks t ON t.id = e.task_id
JOIN projects p ON p.id = e.project_id
LEFT JOIN agent_tokens k ON k.id = e.token_id
LEFT JOIN users u ON u.id = k.user_id
ORDER BY e.id;
DROP TABLE agent_events;
