DROP TRIGGER board_notify_update ON task_claims;

CREATE TRIGGER board_notify_update AFTER UPDATE ON task_claims
    FOR EACH ROW
    WHEN (to_jsonb(OLD) - 'lease_until' IS DISTINCT FROM to_jsonb(NEW) - 'lease_until')
    EXECUTE FUNCTION board_notify();

DROP TABLE agent_worktrees;

ALTER TABLE task_claims DROP COLUMN worktree;
