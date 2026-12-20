-- Agent "how" (docs/architecture/audit.md step 3): what is working a claim,
-- as the agent reports it, and its latest progress note.
ALTER TABLE task_claims
    ADD COLUMN client       JSONB NOT NULL DEFAULT '{}', -- {osf, runtime, model, host}, agent-reported
    ADD COLUMN note         TEXT,                        -- latest progress note
    ADD COLUMN note_at      TIMESTAMPTZ,
    ADD COLUMN note_audited TIMESTAMPTZ;                 -- last note written to audit_events (≤ 1/min)
