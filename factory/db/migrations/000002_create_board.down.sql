DROP TABLE task_tags;
DROP TABLE tags;
DROP TABLE tasks;
DROP TABLE board_statuses;
DROP TYPE task_priority;
DROP TYPE status_category;
ALTER TABLE projects DROP COLUMN next_task_number, DROP COLUMN key;
