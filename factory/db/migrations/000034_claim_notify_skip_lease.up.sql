-- Live board (board.md): an agent heartbeat (RenewClaim without a note) only
-- moves task_claims.lease_until. Notifying on that made every open board
-- re-read itself on each heartbeat of every running agent. Lease-only updates
-- no longer notify; a claim, release (delete), note or any other column change
-- still does. The comparison drops lease_until from the whole row, so a column
-- added later notifies without touching this trigger.
DROP TRIGGER board_notify ON task_claims;

CREATE TRIGGER board_notify AFTER INSERT OR DELETE ON task_claims
    FOR EACH ROW EXECUTE FUNCTION board_notify();

CREATE TRIGGER board_notify_update AFTER UPDATE ON task_claims
    FOR EACH ROW
    WHEN (to_jsonb(OLD) - 'lease_until' IS DISTINCT FROM to_jsonb(NEW) - 'lease_until')
    EXECUTE FUNCTION board_notify();
