DROP INDEX IF EXISTS agent_events_token_kind;
DELETE FROM agent_events WHERE kind = 'file';
ALTER TABLE agent_events DROP CONSTRAINT agent_events_kind_check;
ALTER TABLE agent_events ADD CONSTRAINT agent_events_kind_check
    CHECK (kind IN ('claim', 'complete', 'release', 'expire'));
