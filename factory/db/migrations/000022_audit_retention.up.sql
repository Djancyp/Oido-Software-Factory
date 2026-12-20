-- Audit retention and forgetting a person (docs/architecture/audit.md step 6).

-- Drops monthly partitions that ended more than keep_months ago: the only way
-- rows leave the trail in normal operation (DROP bypasses the append-only
-- row trigger by design; no vacuum, no long DELETE). The default partition is
-- never dropped. Returns the dropped tables.
CREATE FUNCTION audit_drop_partitions(keep_months int) RETURNS SETOF text LANGUAGE plpgsql AS $$
DECLARE part text; cutoff date;
BEGIN
    IF keep_months < 1 THEN
        RAISE EXCEPTION 'keep_months must be at least 1';
    END IF;
    cutoff := date_trunc('month', now() AT TIME ZONE 'UTC')::date - make_interval(months => keep_months);
    FOR part IN
        SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
        WHERE i.inhparent = 'audit_events'::regclass AND c.relname ~ '^audit_events_\d{4}_\d{2}$'
          AND to_date(substr(c.relname, 14), 'YYYY_MM') + interval '1 month' <= cutoff
    LOOP
        EXECUTE format('DROP TABLE %I', part);
        RETURN NEXT part;
    END LOOP;
END $$;

-- When a person's account is deleted, their name leaves the trail: actor
-- names on their own and their agents' events, the login in member.add, and
-- the machine name their agents reported. actor_user keeps the (now
-- meaningless) id, so counts still add up. Free text agents wrote (notes,
-- summaries) is not scanned.
CREATE FUNCTION audit_forget_user(uid uuid) RETURNS bigint LANGUAGE plpgsql AS $$
DECLARE n bigint; m bigint;
BEGIN
    PERFORM set_config('audit.maintenance', 'on', true);
    UPDATE audit_events SET
        actor_name = CASE actor_kind WHEN 'user' THEN 'a deleted user' ELSE 'an agent of a deleted user' END,
        detail = CASE WHEN detail ? 'client' THEN detail #- '{client,host}' ELSE detail END
    WHERE actor_user = uid;
    GET DIAGNOSTICS n = ROW_COUNT;
    UPDATE audit_events SET detail = detail - 'login'
    WHERE action = 'member.add' AND detail->>'user_id' = uid::text;
    GET DIAGNOSTICS m = ROW_COUNT;
    PERFORM set_config('audit.maintenance', 'off', true);
    RETURN n + m;
END $$;

CREATE FUNCTION audit_forget_deleted_user() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM audit_forget_user(OLD.id);
    RETURN NULL;
END $$;
CREATE TRIGGER audit_forget_user AFTER DELETE ON users
    FOR EACH ROW EXECUTE FUNCTION audit_forget_deleted_user();
