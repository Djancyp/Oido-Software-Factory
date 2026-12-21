-- Subtasks, one level deep (docs/architecture/board.md, phase 2). The composite
-- FK keeps a parent in the same project (its target, UNIQUE (project_id, id),
-- is from 000002). Deleting a parent promotes its subtasks to top level.
ALTER TABLE tasks
    ADD COLUMN parent_id UUID,
    ADD CONSTRAINT tasks_parent_fkey FOREIGN KEY (project_id, parent_id)
        REFERENCES tasks(project_id, id) ON DELETE SET NULL (parent_id);
CREATE INDEX tasks_parent_idx ON tasks(project_id, parent_id);

-- One level only. Writers hold the project row lock (ADR-B02), so two
-- concurrent edits can't pass this check and nest together. check_violation:
-- the API answers 400 even if its own check is missed.
CREATE FUNCTION tasks_one_level() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.parent_id IS NULL THEN
        RETURN NEW;
    END IF;
    IF NEW.parent_id = NEW.id THEN
        RAISE EXCEPTION 'a task cannot be its own parent' USING ERRCODE = 'check_violation';
    END IF;
    IF EXISTS (SELECT 1 FROM tasks
               WHERE id = NEW.parent_id AND project_id = NEW.project_id AND parent_id IS NOT NULL) THEN
        RAISE EXCEPTION 'the parent is itself a subtask' USING ERRCODE = 'check_violation';
    END IF;
    IF EXISTS (SELECT 1 FROM tasks WHERE project_id = NEW.project_id AND parent_id = NEW.id) THEN
        RAISE EXCEPTION 'a task with subtasks cannot become a subtask' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER tasks_one_level BEFORE INSERT OR UPDATE OF parent_id ON tasks
    FOR EACH ROW EXECUTE FUNCTION tasks_one_level();
