-- Ready gate (docs/architecture/agent-queue.md, ADR-Q03).
-- agent_ready: agents take tasks from this column. Only 'todo' columns: a
-- claim moves the task on to the first 'active' column.
ALTER TABLE board_statuses ADD COLUMN agent_ready BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT board_statuses_agent_ready_todo CHECK (NOT agent_ready OR category = 'todo');
-- actionable: specified well enough to start without questions.
-- NULL = not judged yet (triage or a person sets it).
ALTER TABLE tasks ADD COLUMN actionable BOOLEAN;
