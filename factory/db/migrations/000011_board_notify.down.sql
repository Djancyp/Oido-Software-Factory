DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['tasks', 'board_statuses', 'tags', 'task_tags', 'task_dependencies',
                           'task_claims', 'task_pull_requests', 'task_github', 'triage_runs'] LOOP
    EXECUTE format('DROP TRIGGER IF EXISTS board_notify ON %I', t);
  END LOOP;
END $$;
DROP FUNCTION IF EXISTS board_notify();
