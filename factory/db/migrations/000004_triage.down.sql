DROP TRIGGER triage_enqueue ON tasks;
DROP FUNCTION triage_enqueue();
DROP TABLE triage_runs;
DROP TABLE triage_jobs;
ALTER TABLE tags DROP COLUMN triage_hint;
ALTER TABLE board_statuses DROP COLUMN triage_hint;
DROP TABLE project_triage;
