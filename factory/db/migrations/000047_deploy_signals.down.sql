DROP TABLE deployments;
ALTER TABLE task_pull_requests DROP COLUMN merge_sha;
DROP INDEX board_statuses_deploy_env_one;
ALTER TABLE board_statuses DROP CONSTRAINT board_statuses_deploy_env_cat,
    DROP CONSTRAINT board_statuses_deploy_env_len,
    DROP COLUMN deploy_env;
