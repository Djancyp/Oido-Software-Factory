DROP INDEX notifications_recipient_recent;
DROP INDEX notifications_recipient_unread;

CREATE INDEX notifications_recipient_recent
    ON notifications (recipient_id, created_at DESC, id DESC);
CREATE INDEX notifications_recipient_unread
    ON notifications (recipient_id, created_at DESC, id DESC)
    WHERE read_at IS NULL;
