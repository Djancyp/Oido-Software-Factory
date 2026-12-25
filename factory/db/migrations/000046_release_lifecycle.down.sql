ALTER TABLE projects DROP COLUMN close_on;
DROP INDEX board_statuses_on_merge_one;
ALTER TABLE board_statuses DROP CONSTRAINT board_statuses_on_merge_active,
    DROP COLUMN on_merge;
