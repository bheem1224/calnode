-- +goose Up
ALTER TABLE connection_calendars ADD COLUMN is_holiday INTEGER NOT NULL DEFAULT 0 CHECK (is_holiday IN (0, 1));

-- +goose Down
ALTER TABLE connection_calendars DROP COLUMN is_holiday;
