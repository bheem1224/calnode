package mailer

import (
	"context"
	"database/sql"
	"fmt"
)

// SendBookingOnce records each recipient/version separately. SMTP has no
// exactly-once primitive: an interrupted/ambiguous send requires review instead
// of risking another invitation. Successful recipients are never replayed.
func SendBookingOnce(ctx context.Context, db *sql.DB, bookingID, key string, send func() error) error {
	result, err := db.ExecContext(ctx, `INSERT OR IGNORE INTO booking_notifications(notification_key,booking_id,state)VALUES(?,?,'sending')`, key, bookingID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		var state string
		if err = db.QueryRowContext(ctx, `SELECT state FROM booking_notifications WHERE notification_key=?`, key).Scan(&state); err != nil {
			return err
		}
		if state == "sent" {
			return nil
		}
		return fmt.Errorf("notification requires delivery review")
	}
	err = send()
	state := "sent"
	if err != nil {
		state = "review"
	}
	if _, saveErr := db.ExecContext(context.WithoutCancel(ctx), `UPDATE booking_notifications SET state=? WHERE notification_key=?`, state, key); saveErr != nil {
		return saveErr
	}
	if err != nil {
		return fmt.Errorf("notification delivery uncertain; review before resending: %w", err)
	}
	return nil
}
