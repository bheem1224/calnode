package calendar

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/calnode/calnode/internal/slots"
)

// BusyDetails keeps whole-day closures separate from ordinary busy events:
// subtracting Calnode's own events must never reopen part of a holiday.
type BusyDetails struct {
	Busy, Holidays []slots.Interval
}

func (d BusyDetails) All() []slots.Interval {
	return append(append([]slots.Interval(nil), d.Busy...), d.Holidays...)
}

type DetailedAvailabilityProvider interface {
	FreeBusyDetails(context.Context, string, time.Time, time.Time) (BusyDetails, error)
}

type holidayLocationKey struct{}
type busyExclusionsKey struct{}

// ProviderLocation accepts IANA names and Microsoft's Windows timezone IDs.
func ProviderLocation(name string) (*time.Location, error) {
	if mapped, ok := windowsZones[name]; ok {
		name = mapped
	}
	if name == "" {
		return nil, fmt.Errorf("calendar: missing holiday source timezone")
	}
	return time.LoadLocation(name)
}

// WithHolidayLocation anchors holiday dates to the host's active schedule zone,
// independently of the visitor's display timezone and the feed's timezone.
func WithHolidayLocation(ctx context.Context, loc *time.Location) context.Context {
	return context.WithValue(ctx, holidayLocationKey{}, loc)
}

func WithBusyExclusions(ctx context.Context, own []slots.Interval) context.Context {
	return context.WithValue(ctx, busyExclusionsKey{}, append([]slots.Interval(nil), own...))
}

func HolidayLocation(ctx context.Context, db *sql.DB, userID string) (*time.Location, error) {
	if loc, ok := ctx.Value(holidayLocationKey{}).(*time.Location); ok && loc != nil {
		return loc, nil
	}
	var name string
	if err := db.QueryRowContext(ctx, `SELECT iana_timezone FROM users WHERE id=?`, userID).Scan(&name); err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(name)
	if name == "" || err != nil {
		return nil, fmt.Errorf("calendar: invalid holiday blocking timezone")
	}
	return loc, nil
}

// HolidayDates uses an exclusive end date, just like provider all-day events.
func HolidayDates(start, end string, loc *time.Location) (slots.Interval, error) {
	s, e1 := time.ParseInLocation(time.DateOnly, start, loc)
	e, e2 := time.ParseInLocation(time.DateOnly, end, loc)
	if e1 != nil || e2 != nil || !e.After(s) {
		return slots.Interval{}, fmt.Errorf("calendar: invalid holiday dates")
	}
	return slots.Interval{Start: s, End: e}, nil
}

// HolidayTimes expands timed feed entries to every touched civil date. Midnight
// at the exclusive end belongs to the following day and must not block it.
func HolidayTimes(start, end time.Time, source, target *time.Location) (slots.Interval, error) {
	if !end.After(start) {
		return slots.Interval{}, fmt.Errorf("calendar: invalid holiday interval")
	}
	s := start.In(source)
	e := end.Add(-time.Nanosecond).In(source)
	last := time.Date(e.Year(), e.Month(), e.Day(), 0, 0, 0, 0, source).AddDate(0, 0, 1)
	return HolidayDates(s.Format(time.DateOnly), last.Format(time.DateOnly), target)
}
