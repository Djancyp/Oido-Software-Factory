-- Assignees and watchers (docs/architecture/board.md phase 3). The composite
-- FK to project_members makes the DB reject non-members, and removing a
-- member clears their assignments and watches. Assignment is not a claim:
-- the agent queue ignores it.
CREATE TABLE task_assignees (
    project_id UUID NOT NULL,
    task_id    UUID NOT NULL,
    user_id    UUID NOT NULL,
    PRIMARY KEY (task_id, user_id),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, user_id) REFERENCES project_members(project_id, user_id) ON DELETE CASCADE
);
CREATE INDEX task_assignees_member_idx ON task_assignees(project_id, user_id);

CREATE TABLE task_watchers (
    project_id UUID NOT NULL,
    task_id    UUID NOT NULL,
    user_id    UUID NOT NULL,
    PRIMARY KEY (task_id, user_id),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, user_id) REFERENCES project_members(project_id, user_id) ON DELETE CASCADE
);
CREATE INDEX task_watchers_member_idx ON task_watchers(project_id, user_id);

CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON task_assignees
    FOR EACH ROW EXECUTE FUNCTION board_notify();
CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON task_watchers
    FOR EACH ROW EXECUTE FUNCTION board_notify();
