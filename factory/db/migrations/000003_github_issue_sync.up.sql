-- GitHub issue sync (docs/architecture/github-issues.md).

ALTER TABLE project_repos
    ADD COLUMN issues_sync       BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN issues_synced_at  TIMESTAMPTZ,  -- last full reconcile (ADR-I06)
    ADD COLUMN issues_sync_error TEXT;          -- e.g. Issues permission not accepted yet

-- ADR-I04: a repo's issues sync into one project at most.
CREATE UNIQUE INDEX project_repos_issues_sync_one ON project_repos(github_repo_id) WHERE issues_sync;

-- 1:1 task ↔ issue link, with the last values both sides agreed on (ADR-I03).
CREATE TABLE task_github (
    task_id            UUID PRIMARY KEY,
    project_id         UUID   NOT NULL,
    github_repo_id     BIGINT NOT NULL,
    issue_number       INT    NOT NULL,
    issue_node_id      TEXT   NOT NULL,
    snapshot           JSONB  NOT NULL,       -- ghsync.Fields
    remote_updated_at  TIMESTAMPTZ NOT NULL,  -- events older than this are dropped
    push_error         TEXT,
    UNIQUE (github_repo_id, issue_number),
    FOREIGN KEY (project_id, task_id) REFERENCES tasks(project_id, id) ON DELETE CASCADE,
    -- repo unallocated or revoked: links go, tasks stay
    FOREIGN KEY (project_id, github_repo_id) REFERENCES project_repos(project_id, github_repo_id) ON DELETE CASCADE
);
CREATE INDEX task_github_repo_idx ON task_github(project_id, github_repo_id);

-- Transactional outbox: one row per task with unpushed changes (edits coalesce).
CREATE TABLE github_outbox (
    task_id       UUID PRIMARY KEY REFERENCES task_github(task_id) ON DELETE CASCADE,
    enqueued_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    attempts      INT NOT NULL DEFAULT 0,
    next_attempt  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX github_outbox_due_idx ON github_outbox(next_attempt);

-- Tags mirror GitHub labels (names up to 50 chars).
ALTER TABLE tags DROP CONSTRAINT tags_name_check,
    ADD CONSTRAINT tags_name_check CHECK (length(name) BETWEEN 1 AND 50);

-- Board edits to synced fields of a linked task queue a push (ADR-I03).
-- A trigger, so every write path (API today, anything later) is covered.
-- The sync worker sets factory.github_sync = 'on' for its own writes,
-- which mirror GitHub and must not echo back.
CREATE FUNCTION github_enqueue(task UUID) RETURNS void LANGUAGE sql AS $$
    INSERT INTO github_outbox (task_id)
    SELECT task_id FROM task_github WHERE task_id = task
    ON CONFLICT (task_id) DO UPDATE SET next_attempt = now(), attempts = 0, enqueued_at = now();
$$;

CREATE FUNCTION github_outbox_trigger() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF current_setting('factory.github_sync', true) = 'on' THEN
        RETURN NULL;
    END IF;
    IF TG_TABLE_NAME = 'tasks' THEN
        -- status moves matter only when they cross done ⇄ not done (issue state)
        IF NEW.title IS DISTINCT FROM OLD.title
           OR NEW.description IS DISTINCT FROM OLD.description
           OR (SELECT category = 'done' FROM board_statuses WHERE id = NEW.status_id)
              IS DISTINCT FROM (SELECT category = 'done' FROM board_statuses WHERE id = OLD.status_id) THEN
            PERFORM github_enqueue(NEW.id);
        END IF;
    ELSIF TG_TABLE_NAME = 'task_tags' THEN
        IF TG_OP = 'DELETE' THEN
            PERFORM github_enqueue(OLD.task_id);
        ELSE
            PERFORM github_enqueue(NEW.task_id);
        END IF;
    ELSIF TG_TABLE_NAME = 'tags' THEN -- renamed: label name changes on every linked task
        PERFORM github_enqueue(tt.task_id) FROM task_tags tt WHERE tt.tag_id = NEW.id;
    ELSIF TG_TABLE_NAME = 'board_statuses' THEN -- category crossed done ⇄ not done
        IF (NEW.category = 'done') <> (OLD.category = 'done') THEN
            PERFORM github_enqueue(t.id) FROM tasks t WHERE t.status_id = NEW.id;
        END IF;
    END IF;
    RETURN NULL;
END $$;

CREATE TRIGGER github_outbox AFTER UPDATE OF title, description, status_id ON tasks
    FOR EACH ROW EXECUTE FUNCTION github_outbox_trigger();
CREATE TRIGGER github_outbox AFTER INSERT OR DELETE ON task_tags
    FOR EACH ROW EXECUTE FUNCTION github_outbox_trigger();
CREATE TRIGGER github_outbox AFTER UPDATE OF name ON tags
    FOR EACH ROW EXECUTE FUNCTION github_outbox_trigger();
CREATE TRIGGER github_outbox AFTER UPDATE OF category ON board_statuses
    FOR EACH ROW EXECUTE FUNCTION github_outbox_trigger();
