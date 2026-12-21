DROP TRIGGER tasks_one_level ON tasks;
DROP FUNCTION tasks_one_level();
ALTER TABLE tasks DROP COLUMN parent_id; -- takes its FK and index with it
