-- Webhook deliveries whose non-idempotent effects (PR feedback: audit row,
-- notifications, a round counted) already ran, per task: GitHub redeliveries
-- and the retry queue replay events. A short-lived ledger, pruned after 7 days.
CREATE TABLE processed_deliveries (
    delivery_id  TEXT        NOT NULL,
    task_id      UUID        NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (delivery_id, task_id)
);
CREATE INDEX processed_deliveries_processed_at_idx ON processed_deliveries (processed_at);
