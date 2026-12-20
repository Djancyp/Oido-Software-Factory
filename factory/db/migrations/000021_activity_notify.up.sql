-- Live activity feed (audit.md step 4): a new audit row wakes the project's
-- streams on channel `activity`. Payload = project id only; clients fetch
-- what's new through the membership-checked API (the cursor, not the
-- notification, is the source of truth). Postgres folds identical
-- notifications in one transaction. On the partitioned parent, so it
-- applies to every partition, present and future.
CREATE FUNCTION activity_notify() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_notify('activity', NEW.project_id::text);
  RETURN NULL;
END $$;
CREATE TRIGGER activity_notify AFTER INSERT ON audit_events
    FOR EACH ROW EXECUTE FUNCTION activity_notify();
