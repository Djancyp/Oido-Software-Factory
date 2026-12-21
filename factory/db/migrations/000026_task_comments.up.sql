-- Task comments (docs/architecture/board.md phase 2): markdown, written by
-- members and agents, sent with a claim. The author's name is copied in, so a
-- comment still reads right after a member leaves or a token is revoked.
CREATE TABLE task_comments (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    project_id  UUID NOT NULL,
    task_id     UUID NOT NULL,
    author_kind audit_actor NOT NULL CHECK (author_kind IN ('user', 'agent')),
    author_id   UUID NOT NULL,        -- user id or agent token id
    author_name TEXT NOT NULL,        -- snapshot: "alice", "laptop · alice"
    body        TEXT NOT NULL CHECK (length(body) BETWEEN 1 AND 10000),
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE
);
CREATE INDEX task_comments_task_idx ON task_comments(task_id, created_at);
CREATE INDEX task_comments_author_idx ON task_comments(author_id, created_at);

CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON task_comments
    FOR EACH ROW EXECUTE FUNCTION board_notify();
