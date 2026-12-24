-- A token may change tasks by key (PATCH /agent/tasks/{key}, MCP update_task)
-- only when its holder granted it (OSF-114). Existing tokens can't.
ALTER TABLE agent_tokens ADD COLUMN tasks_write BOOLEAN NOT NULL DEFAULT false;
-- The approval's choice, carried to the poll that mints the token.
ALTER TABLE agent_logins ADD COLUMN tasks_write BOOLEAN NOT NULL DEFAULT false;
