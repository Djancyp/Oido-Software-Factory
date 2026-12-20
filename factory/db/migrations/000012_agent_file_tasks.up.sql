-- POST /agent/tasks: agents file follow-up tasks; 'file' events record who
-- filed what (and cap how many per token per day).
ALTER TABLE agent_events DROP CONSTRAINT agent_events_kind_check;
ALTER TABLE agent_events ADD CONSTRAINT agent_events_kind_check
    CHECK (kind IN ('claim', 'complete', 'release', 'expire', 'file'));
CREATE INDEX agent_events_token_kind ON agent_events (token_id, kind, created_at);
