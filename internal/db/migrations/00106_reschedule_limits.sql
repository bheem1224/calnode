-- +goose Up
ALTER TABLE event_types ADD COLUMN max_reschedules INTEGER NOT NULL DEFAULT 2 CHECK (max_reschedules >= 0);
ALTER TABLE bookings ADD COLUMN attendee_reschedule_count INTEGER NOT NULL DEFAULT 0 CHECK (attendee_reschedule_count >= 0);

-- +goose Down
ALTER TABLE bookings DROP COLUMN attendee_reschedule_count;
ALTER TABLE event_types DROP COLUMN max_reschedules;
