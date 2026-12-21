-- Filing caps (agent-queue.md ADR-Q06): follow-ups an agent may file per 24 h,
-- per token and across the project's tokens. Owner-tunable.
ALTER TABLE projects
    ADD COLUMN filing_per_token   INT NOT NULL DEFAULT 20,
    ADD COLUMN filing_per_project INT NOT NULL DEFAULT 100,
    ADD CONSTRAINT projects_filing_caps CHECK (1 <= filing_per_token AND filing_per_token <= filing_per_project AND filing_per_project <= 2000);
CREATE INDEX audit_events_filed ON audit_events (project_id, created_at) WHERE action = 'agent.file';
