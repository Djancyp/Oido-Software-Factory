DROP TRIGGER IF EXISTS board_notify_update ON task_claims;
DROP TRIGGER IF EXISTS board_notify ON task_claims;

CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON task_claims
    FOR EACH ROW EXECUTE FUNCTION board_notify();
