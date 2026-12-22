-- In-app notifications (one persisted row per recipient). The composite
-- recipient FK keeps rows only while the user remains a project member.
CREATE TABLE notifications (
    id           BIGSERIAL PRIMARY KEY,
    recipient_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    project_id   UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    task_id      UUID,
    kind         TEXT NOT NULL CHECK (kind ~ '^[a-z][a-z0-9_.-]{0,63}$'),
    payload      JSONB NOT NULL DEFAULT '{}',
    read_at      TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (project_id, recipient_id)
        REFERENCES project_members(project_id, user_id) ON DELETE CASCADE,
    FOREIGN KEY (project_id, task_id)
        REFERENCES tasks(project_id, id) ON DELETE CASCADE
);

CREATE INDEX notifications_recipient_recent
    ON notifications (recipient_id, created_at DESC, id DESC);
CREATE INDEX notifications_recipient_unread
    ON notifications (recipient_id, created_at DESC, id DESC)
    WHERE read_at IS NULL;
CREATE INDEX notifications_project_task
    ON notifications (project_id, task_id, created_at DESC);
