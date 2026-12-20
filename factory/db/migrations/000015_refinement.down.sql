DELETE FROM task_dependencies WHERE source = 'agent';
ALTER TABLE task_dependencies DROP CONSTRAINT task_dependencies_source_check;
ALTER TABLE task_dependencies ADD CONSTRAINT task_dependencies_source_check
    CHECK (source IN ('user', 'github', 'triage'));
ALTER TABLE projects DROP COLUMN IF EXISTS protected_paths;
ALTER TABLE tasks DROP COLUMN IF EXISTS blast_radius, DROP COLUMN IF EXISTS touches,
    DROP COLUMN IF EXISTS refined_at, DROP COLUMN IF EXISTS approval_required,
    DROP COLUMN IF EXISTS approved_at, DROP COLUMN IF EXISTS approved_by;
DROP TYPE IF EXISTS blast_radius;
