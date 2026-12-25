-- Manual QA gate (OSF-129, board.md ADR-B12).
--
-- qa: the column a task moves to when a person passes its QA. At most one per
-- project, a work-in-flight column (active) like on_merge.
ALTER TABLE board_statuses ADD COLUMN qa BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT board_statuses_qa_active CHECK (NOT qa OR category = 'active');
CREATE UNIQUE INDEX board_statuses_qa_one ON board_statuses(project_id) WHERE qa;

-- Projects seeded with the release lifecycle (000046) have the column already.
UPDATE board_statuses s SET qa = true
WHERE s.name = 'QA passed' AND s.category = 'active'
  AND EXISTS (SELECT 1 FROM board_statuses m WHERE m.project_id = s.project_id AND m.on_merge AND m.position < s.position);

-- Definition of done: the acceptance criteria of the last refine hand-back,
-- ticked off by a person before QA passes. Replaced when refined again.
CREATE TABLE task_acceptance (
    task_id    UUID NOT NULL,
    project_id UUID NOT NULL,
    ord        INT  NOT NULL, -- 1-based, the refiner's order
    text       TEXT NOT NULL CHECK (length(text) BETWEEN 1 AND 500),
    done       BOOL NOT NULL DEFAULT false,
    PRIMARY KEY (task_id, ord),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);

-- Live board, as migration 000011.
CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON task_acceptance
    FOR EACH ROW EXECUTE FUNCTION board_notify();
