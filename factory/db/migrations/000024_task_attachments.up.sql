-- Project files attached to tasks (docs/architecture/files.md ADR-F2). An
-- attachment is a path; moves rewrite it and deletes drop it, in the same tx
-- as their audit record. A file removed behind the API's back leaves the row,
-- shown as missing.
CREATE TABLE task_attachments (
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    path        TEXT NOT NULL CHECK (length(path) BETWEEN 1 AND 512),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (task_id, path),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX task_attachments_project_idx ON task_attachments(project_id, path);
