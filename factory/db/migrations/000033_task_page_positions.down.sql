-- The old positions are not restored: the backfilled keys stay valid and
-- unique, only the order inside each column stays newest first.
DROP INDEX tasks_status_page_idx;
DROP FUNCTION rewrite_task_positions(UUID, BOOLEAN);
