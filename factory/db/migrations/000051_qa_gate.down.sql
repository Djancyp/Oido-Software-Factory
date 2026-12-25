DROP TABLE task_acceptance;
DROP INDEX board_statuses_qa_one;
ALTER TABLE board_statuses DROP CONSTRAINT board_statuses_qa_active,
    DROP COLUMN qa;
