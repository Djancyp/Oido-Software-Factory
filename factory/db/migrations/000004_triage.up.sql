-- Ticket triage with TypeSafe (docs/architecture/triage.md).

-- Owner's TypeSafe API key, AES-256-GCM sealed with the server's master key
-- (TRIAGE_KEY_FILE), project id as associated data. No row = triage off.
-- Own table, not a projects column: projects rows are serialised whole by
-- the API (SELECT *), the sealed key must never ride along.
CREATE TABLE project_triage (
    project_id  UUID PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    key_enc     BYTEA NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Only statuses / tags with a hint are triage targets (ADR-T03).
ALTER TABLE board_statuses ADD COLUMN triage_hint TEXT CHECK (length(triage_hint) BETWEEN 1 AND 500);
ALTER TABLE tags           ADD COLUMN triage_hint TEXT CHECK (length(triage_hint) BETWEEN 1 AND 500);

-- One pending triage per task; same lease/backoff pattern as github_outbox.
CREATE TABLE triage_jobs (
    task_id       UUID PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    enqueued_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts      INT NOT NULL DEFAULT 0,
    next_attempt  TIMESTAMPTZ NOT NULL DEFAULT now(),  -- 'infinity' = gave up, see last_error
    last_error    TEXT
);
CREATE INDEX triage_jobs_due_idx ON triage_jobs(next_attempt);

-- Every answered triage: exact request/response for audit and replay, what
-- was applied (with undo data) and what is only suggested.
CREATE TABLE triage_runs (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    model       TEXT NOT NULL,
    request     JSONB NOT NULL,
    response    JSONB NOT NULL,
    applied     JSONB NOT NULL,  -- []triage.Action
    suggested   JSONB NOT NULL,  -- []triage.Action, each with a state
    undone_at   TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX triage_runs_task_idx ON triage_runs(task_id, created_at DESC);

-- Every new task (board, API or imported issue) is queued when the project
-- has a key. A trigger, so every insert path is covered.
CREATE FUNCTION triage_enqueue() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO triage_jobs (task_id)
    SELECT NEW.id FROM project_triage WHERE project_id = NEW.project_id
    ON CONFLICT (task_id) DO NOTHING;
    RETURN NULL;
END $$;
CREATE TRIGGER triage_enqueue AFTER INSERT ON tasks FOR EACH ROW EXECUTE FUNCTION triage_enqueue();
