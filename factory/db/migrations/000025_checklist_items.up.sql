-- Checklists on tasks (docs/architecture/board.md, phase 2). position is a
-- fractional key like tasks.position (ADR-B02), ordering items in their task.
CREATE TABLE checklist_items (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    text        TEXT NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    done        BOOL NOT NULL DEFAULT false,
    position    TEXT COLLATE "C" NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (task_id, position),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX checklist_items_project_idx ON checklist_items(project_id, task_id);

-- Live board, as migration 000011.
CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON checklist_items
    FOR EACH ROW EXECUTE FUNCTION board_notify();
