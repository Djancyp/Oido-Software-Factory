-- OSF-101: every column reads newest first. Until now bulk moves and the
-- agent, syncer and triage moves appended at the bottom, so columns that fill
-- by moves (Done most visibly) read oldest → latest. Those paths now put the
-- task on top; this re-keys the existing columns created_at DESC, id DESC
-- (rewrite_task_positions, migration 000033).
SELECT rewrite_task_positions(id, true) FROM board_statuses;
