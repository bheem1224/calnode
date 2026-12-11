-- +goose Up
-- Existing meetings keep their separate calendar copies. Only new bookings opt
-- into the shared invitation layout; a deployment never re-invites old bookings.
ALTER TABLE bookings ADD COLUMN calendar_layout TEXT NOT NULL DEFAULT 'legacy';
ALTER TABLE booking_hosts ADD COLUMN attendance_role TEXT NOT NULL DEFAULT 'required';
ALTER TABLE booking_hosts ADD COLUMN calendar_error TEXT NOT NULL DEFAULT '';
CREATE TABLE booking_notifications (
 notification_key TEXT PRIMARY KEY,
 booking_id TEXT NOT NULL REFERENCES bookings(id) ON DELETE CASCADE,
 state TEXT NOT NULL CHECK(state IN ('sending','sent','review')),
 created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
-- +goose StatementBegin
CREATE TRIGGER booking_change_outbox AFTER UPDATE OF start_at,end_at,status ON bookings
WHEN (NEW.start_at<>OLD.start_at OR NEW.end_at<>OLD.end_at OR NEW.status<>OLD.status)
BEGIN
 INSERT OR IGNORE INTO jobs(id,type,payload,run_at,max_attempts)
 VALUES('booking.changed:'||NEW.id||':'||NEW.updated_at,'booking.changed',
 json_object('booking_id',NEW.id,'revision',NEW.updated_at,'previous_start',OLD.start_at,'previous_end',OLD.end_at),
 strftime('%Y-%m-%dT%H:%M:%fZ','now'),8);
END;
-- +goose StatementEnd

DROP TRIGGER booking_time_sync;
-- +goose StatementBegin
CREATE TRIGGER booking_time_sync AFTER UPDATE OF start_at,end_at ON bookings
WHEN NEW.status='confirmed' AND (NEW.start_at<>OLD.start_at OR NEW.end_at<>OLD.end_at)
BEGIN
 UPDATE booking_hosts SET needs_sync=1 WHERE booking_id=NEW.id AND (NEW.calendar_layout='legacy' OR is_primary=1);
 UPDATE zoom_meeting_intents SET next_attempt_at='' WHERE booking_id=NEW.id;
END;
-- +goose StatementEnd

-- Correct the obsolete automatic-resend promise only. Preserve other custom copy.
UPDATE event_types SET
 msg_cancellation=replace(msg_cancellation,'We will send a fresh, one-time scheduling link shortly.','To discuss another meeting, contact {Host} at {HostEmail}. A replacement link is issued only after staff review.'),
 html_cancellation=replace(html_cancellation,'We will send a fresh, one-time scheduling link shortly.','To discuss another meeting, contact <a href="mailto:{HostEmail}">{Host}</a>. A replacement link is issued only after staff review.')
 WHERE msg_cancellation LIKE '%We will send a fresh, one-time scheduling link shortly.%' OR html_cancellation LIKE '%We will send a fresh, one-time scheduling link shortly.%';

-- +goose Down
DROP TRIGGER booking_time_sync;
-- +goose StatementBegin
CREATE TRIGGER booking_time_sync AFTER UPDATE OF start_at,end_at ON bookings
WHEN NEW.status='confirmed' AND (NEW.start_at<>OLD.start_at OR NEW.end_at<>OLD.end_at)
BEGIN
 UPDATE booking_hosts SET needs_sync=1 WHERE booking_id=NEW.id;
 UPDATE zoom_meeting_intents SET next_attempt_at='' WHERE booking_id=NEW.id;
END;
-- +goose StatementEnd
DROP TRIGGER booking_change_outbox;
DROP TABLE booking_notifications;
ALTER TABLE booking_hosts DROP COLUMN calendar_error;
ALTER TABLE booking_hosts DROP COLUMN attendance_role;
ALTER TABLE bookings DROP COLUMN calendar_layout;
