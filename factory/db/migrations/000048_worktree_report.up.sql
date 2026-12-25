-- Worktree report (agent-runner.md): the factory never reads repos (ADR-P02),
-- so osf run reports the state of each ticket's worktree itself.

-- The claim's worktree as of the last heartbeat that carried one:
-- {path, branch, head_sha, ahead, behind, dirty, updated_at}. NULL = never
-- reported (old daemons, osf heartbeat, MCP). Goes with the claim row.
ALTER TABLE task_claims ADD COLUMN worktree JSONB;

-- Worktrees osf run kept after a failure ("unpushed work, kept"), reported at
-- its start so the Work view can list them as orphaned. One per token and
-- task; removed when the daemon cleans the worktree up or the same token
-- claims the task again (it then works in that worktree).
CREATE TABLE agent_worktrees (
    token_id    UUID NOT NULL REFERENCES agent_tokens(id) ON DELETE CASCADE,
    task_id     UUID NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    project_id  UUID NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    path        TEXT NOT NULL,
    branch      TEXT NOT NULL,
    ahead       INT NOT NULL,
    dirty       BOOLEAN NOT NULL,
    reason      TEXT NOT NULL,
    reported_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (token_id, task_id)
);

CREATE INDEX agent_worktrees_project ON agent_worktrees (project_id);

CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON agent_worktrees
    FOR EACH ROW EXECUTE FUNCTION board_notify();

-- A heartbeat's worktree report always carries a new updated_at: like the
-- lease, that alone must not make every open board re-read itself
-- (000034). A change of branch, head, ahead/behind or dirty still notifies.
DROP TRIGGER board_notify_update ON task_claims;

CREATE TRIGGER board_notify_update AFTER UPDATE ON task_claims
    FOR EACH ROW
    WHEN ((to_jsonb(OLD) - 'lease_until') #- '{worktree,updated_at}' IS DISTINCT FROM (to_jsonb(NEW) - 'lease_until') #- '{worktree,updated_at}')
    EXECUTE FUNCTION board_notify();
