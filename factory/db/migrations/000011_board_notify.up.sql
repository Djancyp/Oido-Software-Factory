-- Live board (board.md): any change to a board's rows notifies channel
-- `board` with the project id. Postgres folds identical notifications in one
-- transaction, so a bulk write is one message per project. The payload is
-- only the id: listeners re-read through the owner-checked API.
CREATE FUNCTION board_notify() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_notify('board', COALESCE(NEW.project_id, OLD.project_id)::text);
  RETURN NULL;
END $$;

DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['tasks', 'board_statuses', 'tags', 'task_tags', 'task_dependencies',
                           'task_claims', 'task_pull_requests', 'task_github', 'triage_runs'] LOOP
    EXECUTE format('CREATE TRIGGER board_notify AFTER INSERT OR UPDATE OR DELETE ON %I
                    FOR EACH ROW EXECUTE FUNCTION board_notify()', t);
  END LOOP;
END $$;
