-- Paginated board columns (board.md, ADR-B08): a column reads newest first,
-- so the backfill orders every status by created_at DESC, then id DESC (a
-- deterministic tie-break for tasks created in the same instant).
--
-- rewrite_task_positions(sid, newest_first) gives every task of one status a
-- fresh fixed-width key 'a' || 10 digits || 'V': base-62 digits only, never
-- ending in '0' (the board.KeyBetween invariant), unique, and byte-ordered
-- like the row number. newest_first = false keeps the current order: that is
-- the rebalance the API runs once a column's keys grow past board.RebalanceLen.
--
-- UNIQUE (status_id, position) is checked row by row, so the rewrite first
-- moves every key under a '~' prefix ('~' sorts after base 62 and no valid key
-- uses it), keeping the old order, then writes the new keys, which can't
-- collide with the parked ones.
CREATE FUNCTION rewrite_task_positions(sid UUID, newest_first BOOLEAN) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    UPDATE tasks SET position = '~' || position WHERE status_id = sid;
    UPDATE tasks t SET position = 'a' || lpad(r.n::text, 10, '0') || 'V'
    FROM (
        SELECT id, row_number() OVER (ORDER BY
            CASE WHEN newest_first THEN created_at END DESC,
            CASE WHEN newest_first THEN id END DESC,
            position, id) AS n
        FROM tasks WHERE status_id = sid
    ) r
    WHERE t.id = r.id;
END $$;

SELECT rewrite_task_positions(id, true) FROM board_statuses;

-- Pages read one status: status_id = $1 AND position > cursor [AND archived_at
-- IS NULL] ORDER BY position LIMIT n. Live pages use tasks_board_idx
-- (000002, partial); archived-inclusive pages and per-status counts use this.
CREATE INDEX tasks_status_page_idx ON tasks(project_id, status_id, position);
