ALTER TABLE task_claims DROP COLUMN IF EXISTS role;
ALTER TABLE board_statuses ADD COLUMN agent_ready BOOLEAN NOT NULL DEFAULT false;
UPDATE board_statuses SET agent_ready = true WHERE agent_role = 'code';
ALTER TABLE board_statuses DROP CONSTRAINT board_statuses_agent_role_todo,
    DROP COLUMN agent_role,
    ADD CONSTRAINT board_statuses_agent_ready_todo CHECK (NOT agent_ready OR category = 'todo');
DROP TYPE agent_role;
