-- Stuck-ticket watchdog (OSF-136, agent-queue.md ADR-Q10).

-- Thresholds and the kinds the owner turned off. The default here is the one
-- place defaults live; PUT /projects/{id}/watchdog replaces the object.
ALTER TABLE projects ADD COLUMN watchdog JSONB NOT NULL
    DEFAULT '{"no_pr_hours": 4, "feedback_rounds": 3, "waiting_review_days": 3, "waiting_qa_days": 3, "disabled": []}'
    CHECK (jsonb_typeof(watchdog) = 'object');

-- One row per flag instance: inserted when the condition starts to hold,
-- deleted when it ends. since: when the ticket got stuck (the claim, the
-- lease's end, entering the column), not when the watchdog noticed.
CREATE TABLE task_flags (
    task_id     UUID NOT NULL,
    project_id  UUID NOT NULL,
    kind        TEXT NOT NULL CHECK (kind IN ('lease_stale', 'no_pr', 'feedback_loop', 'waiting_review', 'waiting_qa')),
    since       TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (task_id, kind),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX task_flags_project_idx ON task_flags(project_id);

CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON task_flags
    FOR EACH ROW EXECUTE FUNCTION board_notify();

-- When each task entered the column it is in. A trigger, so every write path
-- (board, bulk, agents, merges, deploys) is covered. Tasks from before this
-- count from now: nobody gets a burst of notifications on deploy.
CREATE TABLE task_column_since (
    task_id  UUID PRIMARY KEY REFERENCES tasks(id) ON DELETE CASCADE,
    since    TIMESTAMPTZ NOT NULL DEFAULT now()
);
INSERT INTO task_column_since (task_id) SELECT id FROM tasks;

CREATE FUNCTION task_column_entered() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO task_column_since (task_id) VALUES (NEW.id)
    ON CONFLICT (task_id) DO UPDATE SET since = now();
    RETURN NULL;
END $$;
CREATE TRIGGER task_column_created AFTER INSERT ON tasks
    FOR EACH ROW EXECUTE FUNCTION task_column_entered();
CREATE TRIGGER task_column_changed AFTER UPDATE OF status_id ON tasks
    FOR EACH ROW WHEN (OLD.status_id IS DISTINCT FROM NEW.status_id)
    EXECUTE FUNCTION task_column_entered();
