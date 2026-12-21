ALTER TABLE projects
    DROP COLUMN IF EXISTS auto_merge_enabled,
    DROP COLUMN IF EXISTS auto_merge_max_blast,
    DROP COLUMN IF EXISTS auto_merge_require_approval,
    DROP COLUMN IF EXISTS auto_merge_method;
DROP TYPE IF EXISTS merge_method;
