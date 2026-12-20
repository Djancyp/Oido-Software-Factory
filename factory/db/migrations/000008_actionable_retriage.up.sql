-- A ticket triage (or a person) judged not actionable gets re-judged once
-- someone adds detail (docs/architecture/agent-queue.md). Only with triage
-- on, and not when the same write sets actionable itself. A trigger, so
-- board edits and GitHub issue edits are both covered.
CREATE FUNCTION actionable_retriage() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.actionable IS FALSE
       AND NEW.actionable IS NOT DISTINCT FROM OLD.actionable
       AND (NEW.title IS DISTINCT FROM OLD.title OR NEW.description IS DISTINCT FROM OLD.description)
       AND EXISTS (SELECT 1 FROM project_triage WHERE project_id = NEW.project_id) THEN
        NEW.actionable := NULL;
        INSERT INTO triage_jobs (task_id) VALUES (NEW.id)
        ON CONFLICT (task_id) DO UPDATE SET next_attempt = now(), attempts = 0, last_error = NULL, enqueued_at = now();
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER actionable_retriage BEFORE UPDATE OF title, description ON tasks
    FOR EACH ROW EXECUTE FUNCTION actionable_retriage();
