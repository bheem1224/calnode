package handler

import (
	"context"
	"time"

	"github.com/calnode/calnode/internal/slots"
)

func (h *Handler) eventConferencingHost(ctx context.Context, event, fallback string) string {
	var user string
	if h.db.QueryRowContext(ctx, `SELECT eh.user_id FROM event_type_hosts eh JOIN event_types et ON et.id=eh.event_type_id JOIN users u ON u.id=eh.user_id WHERE et.id=? AND et.routing_mode='collective' AND eh.role='required' AND u.archived_at IS NULL ORDER BY eh.priority,eh.user_id LIMIT 1`, event).Scan(&user) == nil {
		return user
	}
	return fallback
}

func (h *Handler) awayWindows(ctx context.Context, user, eventID string) ([]slots.Interval, error) {
	loc, _, _, err := h.loadHostSchedule(ctx, user, eventID)
	if err != nil {
		return nil, err
	}
	return h.awayWindowsInLocation(ctx, user, loc)
}
func (h *Handler) awayWindowsInLocation(ctx context.Context, user string, loc *time.Location) ([]slots.Interval, error) {
	dates, err := h.loadUserOOODates(ctx, user)
	if err != nil {
		return nil, err
	}

	var out []slots.Interval
	for _, d := range dates {
		start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
		out = append(out, slots.Interval{Start: start.UTC(), End: start.AddDate(0, 0, 1).UTC()})
	}
	return out, nil
}
func (h *Handler) hostAwayAt(ctx context.Context, user, eventID string, start, end time.Time) (bool, error) {
	windows, err := h.awayWindows(ctx, user, eventID)
	if err != nil {
		return false, err
	}
	for _, w := range windows {
		if start.Before(w.End) && end.After(w.Start) {
			return true, nil
		}
	}
	return false, nil
}
func (h *Handler) collectiveHostsAt(ctx context.Context, et *bookableEventType, ids []string, start, end time.Time) ([]string, error) {
	if et.RoutingMode != "collective" {
		return ids, nil
	}
	var out []string
	for i, id := range ids {
		away, err := h.hostAwayAt(ctx, id, et.ID, start, end)
		if err != nil {
			return nil, err
		}
		if away {
			if i == 0 {
				return nil, errSlotUnavailable
			}
			continue
		}
		out = append(out, id)
	}
	return out, nil
}

// Called before the booking transaction; external reads never hold SQLite's
// single write connection. Atomic overlap checks remain inside that transaction.
func (h *Handler) rescheduleExclusions(ctx context.Context, id string, start, end time.Time) (map[string]bool, error) {
	rows, err := h.db.QueryContext(ctx, `SELECT bh.user_id,bh.attendance_role,bh.is_primary,b.event_type_id,et.routing_mode FROM booking_hosts bh JOIN bookings b ON b.id=bh.booking_id JOIN event_types et ON et.id=b.event_type_id WHERE b.id=?`, id)
	if err != nil {
		return nil, err
	}
	type seat struct {
		user, role, event, mode string
		primary                 bool
	}
	var seats []seat
	for rows.Next() {
		var s seat
		if err = rows.Scan(&s.user, &s.role, &s.primary, &s.event, &s.mode); err != nil {
			rows.Close()
			return nil, err
		}
		seats = append(seats, s)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	excluded := map[string]bool{}
	for _, s := range seats {
		if s.primary {
			continue
		}
		if s.mode == "collective" {
			away, e := h.hostAwayAt(ctx, s.user, s.event, start, end)
			if e != nil {
				return nil, e
			}
			if away {
				excluded[s.user] = true
				continue
			}
		}
		if s.role == "optional" {
			okay, e := h.hostAvailableAt(ctx, s.user, s.event, start, end)
			if e != nil {
				return nil, e
			}
			if !okay {
				excluded[s.user] = true
				continue
			}
			_, optional, e := h.calendarFreeHosts(ctx, &bookableEventType{ID: s.event, RoutingMode: "fixed"}, []string{s.user}, nil, []string{s.user}, start, end)
			if e != nil || len(optional) == 0 {
				excluded[s.user] = true
			}
		}
	}
	return excluded, nil
}
