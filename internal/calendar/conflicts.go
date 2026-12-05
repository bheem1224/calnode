package calendar

import (
	"context"
	"database/sql"
)

// ConflictCalendarIDs resolves which calendar IDs of one connected account must be checked for
// conflicts, honouring the user's per-account sub-calendar selection (connection_calendars).
//
// Semantics, so accounts connected before (or without) using the picker keep working:
//   - The account has saved selections (>=1 connection_calendars row): return the calendar_ids
//     marked check_conflicts=1. This may be EMPTY, meaning the user deliberately opted the whole
//     account out of conflict checking.
//   - No saved selections at all: return []ConflictCalendar{{ID:fallbackCalID}} — the account's bound calendar —
//     reproducing the pre-picker "every connected calendar is its one bound calendar" behaviour.
//
// The caller must have no open rows cursor on the shared DB pool when calling this (the pool is
// single-connection): drain and Close() any cursor first.
type ConflictCalendar struct {
	ID      string
	Holiday bool
}

func ConflictCalendars(ctx context.Context, db *sql.DB, provider, userID, accountEmail, fallbackCalID string) ([]ConflictCalendar, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT calendar_id, check_conflicts, is_holiday FROM connection_calendars
		 WHERE user_id = ? AND provider = ? AND account_email = ?`,
		userID, provider, accountEmail)
	if err != nil {
		return nil, err
	}
	var selected []ConflictCalendar
	configured := false
	for rows.Next() {
		var calID string
		var checkConflicts int
		var holiday bool
		if err := rows.Scan(&calID, &checkConflicts, &holiday); err != nil {
			rows.Close() // #nosec G104 -- already returning the scan error; nothing more actionable
			return nil, err
		}
		configured = true
		if checkConflicts != 0 {
			selected = append(selected, ConflictCalendar{calID, holiday})
		}
	}
	rows.Close() // #nosec G104 -- rows already fully consumed above; nothing actionable on close error
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !configured {
		return []ConflictCalendar{{ID: fallbackCalID}}, nil
	}
	return selected, nil
}

func ConflictCalendarIDs(ctx context.Context, db *sql.DB, provider, userID, accountEmail, fallbackCalID string) ([]string, error) {
	cals, err := ConflictCalendars(ctx, db, provider, userID, accountEmail, fallbackCalID)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, cal := range cals {
		ids = append(ids, cal.ID)
	}
	return ids, nil
}
