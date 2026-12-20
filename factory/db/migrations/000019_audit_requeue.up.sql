-- The refine requeue (000017) is the one change a trigger makes on its
-- own: it records itself in the audit trail as the system.
CREATE OR REPLACE FUNCTION refine_requeue() RETURNS trigger LANGUAGE plpgsql AS $$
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
        -- ponytail: max || 'V' grows a key by one char per requeue; fine until rebalancing exists.
        SELECT COALESCE(max(position) || 'V', 'V') INTO NEW.position FROM tasks WHERE status_id = target;
    END IF;
    INSERT INTO audit_events (project_id, task_id, task_key, actor_kind, actor_name, action, detail)
    SELECT NEW.project_id, NEW.id, p.key || '-' || NEW.number, 'system', 'Factory', 'task.requeue',
           jsonb_build_object('reason', 'edited after refinement', 'to_refine', target IS NOT NULL)
    FROM projects p WHERE p.id = NEW.project_id;
    RETURN NEW;
END $$;
