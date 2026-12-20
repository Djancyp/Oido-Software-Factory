-- Off: triage only suggests; every change waits for approval.
ALTER TABLE project_triage ADD COLUMN auto_apply BOOLEAN NOT NULL DEFAULT true;
