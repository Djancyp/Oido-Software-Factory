DROP TRIGGER IF EXISTS audit_forget_user ON users;
DROP FUNCTION IF EXISTS audit_forget_deleted_user();
DROP FUNCTION IF EXISTS audit_forget_user(uuid);
DROP FUNCTION IF EXISTS audit_drop_partitions(int);
