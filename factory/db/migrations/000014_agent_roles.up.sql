-- Agent roles (docs/architecture/pipeline.md, ADR-P01): a column feeds
-- refining agents or coding agents. Replaces the agent_ready flag; flagged
-- columns become 'code' columns. Only 'todo' columns, as before.
CREATE TYPE agent_role AS ENUM ('refine', 'code');
ALTER TABLE board_statuses ADD COLUMN agent_role agent_role;
UPDATE board_statuses SET agent_role = 'code' WHERE agent_ready;
ALTER TABLE board_statuses DROP CONSTRAINT board_statuses_agent_ready_todo,
    DROP COLUMN agent_ready,
    ADD CONSTRAINT board_statuses_agent_role_todo CHECK (agent_role IS NULL OR category = 'todo');

-- What the claim was for: complete moves a refined task to the first code
-- column, a coded one to the next active column.
ALTER TABLE task_claims ADD COLUMN role agent_role NOT NULL DEFAULT 'code';
