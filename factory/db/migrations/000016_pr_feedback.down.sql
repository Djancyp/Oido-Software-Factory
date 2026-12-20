DELETE FROM agent_events WHERE kind = 'feedback';
ALTER TABLE agent_events DROP CONSTRAINT agent_events_kind_check;
ALTER TABLE agent_events ADD CONSTRAINT agent_events_kind_check
    CHECK (kind IN ('claim', 'complete', 'release', 'expire', 'file'));
ALTER TABLE task_pull_requests DROP COLUMN IF EXISTS review_state;
DROP TABLE IF EXISTS pr_checks;
