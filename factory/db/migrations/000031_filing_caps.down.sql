DROP INDEX IF EXISTS audit_events_filed;
ALTER TABLE projects
    DROP CONSTRAINT IF EXISTS projects_filing_caps,
    DROP COLUMN IF EXISTS filing_per_token,
    DROP COLUMN IF EXISTS filing_per_project;
