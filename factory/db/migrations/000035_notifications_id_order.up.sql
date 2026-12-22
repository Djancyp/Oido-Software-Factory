-- ListNotifications pages by id (ORDER BY n.id DESC, cursor n.id < before_id).
-- The 000032 indexes led with created_at, so Postgres had to sort all of a
-- recipient's rows on every page. Key them on (recipient_id, id DESC) so the
-- planner reads a page straight off the index with no Sort node.
DROP INDEX notifications_recipient_recent;
DROP INDEX notifications_recipient_unread;

CREATE INDEX notifications_recipient_recent
    ON notifications (recipient_id, id DESC);
CREATE INDEX notifications_recipient_unread
    ON notifications (recipient_id, id DESC)
    WHERE read_at IS NULL;
