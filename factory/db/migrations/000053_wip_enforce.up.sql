-- Enforced WIP limits (OSF-137, board.md "WIP limits"): opt-in per column.
-- true: people can't move or create tasks past wip_limit (409 wip_limit), and
-- agents claim no new coding work while the column they work in, or hand
-- back to, is full. Off by default: existing boards keep a display-only limit.
ALTER TABLE board_statuses ADD COLUMN wip_enforce BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT board_statuses_wip_enforce_limit CHECK (NOT wip_enforce OR wip_limit IS NOT NULL);
