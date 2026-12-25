DROP TRIGGER task_column_changed ON tasks;
DROP TRIGGER task_column_created ON tasks;
DROP FUNCTION task_column_entered();
DROP TABLE task_column_since;
DROP TABLE task_flags;
ALTER TABLE projects DROP COLUMN watchdog;
