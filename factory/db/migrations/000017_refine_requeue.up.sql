-- A refined ticket whose title or description changes goes back to be
-- refined (docs/architecture/pipeline.md step 7): the spec no longer matches
-- the ticket. A trigger, so board edits and GitHub issue edits are both covered.
-- Only while it waits in a code column and nobody holds it: once someone is
-- working on it, the edit is theirs to handle.
CREATE FUNCTION refine_requeue() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE target UUID;
BEGIN
    IF OLD.refined_at IS NULL
       OR (NEW.title IS NOT DISTINCT FROM OLD.title AND NEW.description IS NOT DISTINCT FROM OLD.description)
       OR NEW.status_id IS DISTINCT FROM OLD.status_id
       OR NOT EXISTS (SELECT 1 FROM board_statuses WHERE id = NEW.status_id AND agent_role = 'code')
       OR EXISTS (SELECT 1 FROM task_claims WHERE task_id = NEW.id) THEN
        RETURN NEW;
    END IF;
    NEW.refined_at := NULL;
    NEW.blast_radius := NULL;
    NEW.touches := '{}';
    NEW.approval_required := false;
    NEW.approved_at := NULL;
    NEW.approved_by := NULL;
    SELECT id INTO target FROM board_statuses
    WHERE project_id = NEW.project_id AND agent_role = 'refine' ORDER BY position LIMIT 1;
    IF target IS NULL THEN
        NEW.actionable := NULL; -- no refine column: hold it from coding agents for a person
    ELSE
        NEW.status_id := target;
        -- end of the column. ponytail: max || 'V' grows a key by one char per
        -- requeue (valid: not ending in '0'); fine until board rebalancing exists.
        SELECT COALESCE(max(position) || 'V', 'V') INTO NEW.position FROM tasks WHERE status_id = target;
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER refine_requeue BEFORE UPDATE OF title, description ON tasks
    FOR EACH ROW EXECUTE FUNCTION refine_requeue();
