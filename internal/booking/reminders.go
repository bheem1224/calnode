package booking

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"
)

// Reminder replacement is committed with the new booking time, not deferred to
// a goroutine that might never run after a restart.
func replaceReminders(ctx context.Context, tx *sql.Tx, b *Booking, start time.Time) error {
	rows, err := tx.QueryContext(ctx, `SELECT hours_before FROM event_type_reminders WHERE event_type_id=?`, b.EventTypeID)
	if err != nil {
		return err
	}
	var hours []int
	for rows.Next() {
		var n int
		if err = rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		hours = append(hours, n)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if len(hours) == 0 {
		hours = []int{24}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM jobs WHERE type='reminder.send' AND json_extract(payload,'$.booking_id')=? AND status<>'running'`, b.ID); err != nil {
		return err
	}
	for _, n := range hours {
		at := start.Add(-time.Duration(n) * time.Hour)
		if at.Before(time.Now()) {
			at = time.Now()
		}
		payload, _ := json.Marshal(map[string]any{"booking_id": b.ID, "hours_before": n, "expected_start": start.UTC().Format(time.RFC3339Nano)})
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO jobs(id,type,payload,run_at,max_attempts)VALUES(?,'reminder.send',?,?,3)`, fmt.Sprintf("reminder:%s:%d:%d", b.ID, n, start.Unix()), string(payload), at.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return nil
}
