-- Task dependencies (docs/architecture/agent-queue.md, ADR-Q01): task_id is
-- blocked by blocker_id. Same project via composite FKs; cycles are refused
-- by the API under the project lock (WouldCycle).
CREATE TABLE task_dependencies (
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    blocker_id  UUID NOT NULL,
    source      TEXT NOT NULL DEFAULT 'user' CHECK (source IN ('user', 'github', 'triage')),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, blocker_id),
    CHECK (task_id <> blocker_id),
    FOREIGN KEY (project_id, task_id)    REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, blocker_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX task_dependencies_blocker_idx ON task_dependencies(blocker_id);
CREATE INDEX task_dependencies_project_idx ON task_dependencies(project_id);
