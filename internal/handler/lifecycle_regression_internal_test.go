package handler

import (
	"context"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/booking"
	"github.com/calnode/calnode/internal/calendar"
)

func TestLifecycleRegressionNamedScheduleDoesNotEraseOtherHostHours(t *testing.T) {
	h := securitySeed(t)
	securityExec(t, h, `INSERT INTO availability_schedules(id,user_id,name,timezone,is_default)VALUES('a-work','member-a','Work','UTC',1)`)
	securityExec(t, h, `UPDATE event_types SET schedule_id='a-work' WHERE id='event-a'`)
	securityExec(t, h, `INSERT INTO availability_rules(id,user_id,day_of_week,start_time,end_time)VALUES('b-hours','member-b',1,'09:00','17:00')`)
	_, rules, _, err := h.loadHostSchedule(context.Background(), "member-b", "event-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 {
		t.Fatalf("Other host's own hours disappeared: got %d rules, want 1", len(rules))
	}
}
func TestLifecycleRegressionDefaultScheduleUsesItsTimezone(t *testing.T) {
	h := securitySeed(t)
	securityExec(t, h, `INSERT INTO availability_schedules(id,user_id,name,timezone,is_default)VALUES('a-work','member-a','Work','America/New_York',1)`)
	securityExec(t, h, `INSERT INTO availability_rules(id,user_id,schedule_id,day_of_week,start_time,end_time)VALUES('a-hours','member-a','a-work',1,'09:00','17:00')`)
	loc, _, _, err := h.loadHostSchedule(context.Background(), "member-a", "event-a")
	if err != nil {
		t.Fatal(err)
	}
	if loc.String() != "America/New_York" {
		t.Fatalf("Default schedule timezone ignored: got %s", loc)
	}
}
func TestLifecycleRegressionOptionalHostRespectsCalnodeVacation(t *testing.T) {
	h := securitySeed(t)
	h.SetCalendar(calendar.NewService(h.db))
	securityExec(t, h, `INSERT INTO ooo_entries(id,user_id,dates_json,reason)VALUES('b-away','member-b','["2027-01-04"]','vacation')`)
	start := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	_, optional, err := h.calendarFreeHosts(context.Background(), &bookableEventType{ID: "event-a", RoutingMode: "collective"}, []string{"member-a"}, nil, []string{"member-b"}, start, start.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(optional) != 0 {
		t.Fatalf("Optional host on Calnode vacation was retained: %v", optional)
	}
}
func TestLifecycleRegressionRescheduleDurablyReplacesReminders(t *testing.T) {
	h := securitySeed(t)
	start := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	b, err := h.bookingSvc.Create(context.Background(), booking.CreateParams{EventTypeID: "event-a", HostIDs: []string{"member-a"}, RoutingMode: "fixed", StartAt: start, EndAt: start.Add(30 * time.Minute), Organizer: booking.Attendee{Name: "Audit Guest", Email: "guest@example.test", IANATimezone: "UTC"}})
	if err != nil {
		t.Fatal(err)
	}
	if err = h.enqueueReminder(context.Background(), b.ID, start, 24); err != nil {
		t.Fatal(err)
	}
	moved := start.Add(24 * time.Hour)
	if _, _, err = h.bookingSvc.RescheduleWithChange(context.Background(), b.ID, moved, moved.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var runAt string
	if err = h.db.QueryRow(`SELECT run_at FROM jobs WHERE type='reminder.send' AND json_extract(payload,'$.booking_id')=?`, b.ID).Scan(&runAt); err != nil {
		t.Fatal(err)
	}
	actual, err := time.Parse(time.RFC3339, runAt)
	if err != nil {
		t.Fatal(err)
	}
	if !actual.Equal(moved.Add(-24 * time.Hour)) {
		t.Fatalf("Committed reschedule left stale reminder: got %s, want %s", actual, moved.Add(-24*time.Hour))
	}
}

type auditMoveRecorder struct {
	*inviteProvider
	lastStart time.Time
}

func (p *auditMoveRecorder) UpdateEvent(_ context.Context, _, _, _ string, start, _ time.Time) error {
	p.lastStart = start
	return nil
}
func TestLifecycleRegressionOlderRescheduleCannotOverwriteLatestCalendarTime(t *testing.T) {
	h := securitySeed(t)
	p := &auditMoveRecorder{inviteProvider: &inviteProvider{}}
	svc := calendar.NewService(h.db)
	svc.Register(p)
	h.SetCalendar(svc)
	start := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	b, err := h.bookingSvc.Create(context.Background(), booking.CreateParams{EventTypeID: "event-a", HostIDs: []string{"member-a"}, RoutingMode: "fixed", StartAt: start, EndAt: start.Add(30 * time.Minute), Organizer: booking.Attendee{Name: "Audit Guest", Email: "guest@example.test", IANATimezone: "UTC"}})
	if err != nil {
		t.Fatal(err)
	}
	securityExec(t, h, `UPDATE booking_hosts SET external_event_id='recorded-event',external_provider='google' WHERE booking_id=?`, b.ID)
	earlier, later := start.Add(24*time.Hour), start.Add(48*time.Hour)
	for _, at := range []time.Time{earlier, later} {
		if _, _, err = h.bookingSvc.RescheduleWithChange(context.Background(), b.ID, at, at.Add(30*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	// Model the older background goroutine reaching the provider after the newer one.
	h.moveCalendarEvents(context.Background(), b.ID, later, later.Add(30*time.Minute))
	h.moveCalendarEvents(context.Background(), b.ID, earlier, earlier.Add(30*time.Minute))
	var dirty int
	if err = h.db.QueryRow(`SELECT needs_sync FROM booking_hosts WHERE booking_id=?`, b.ID).Scan(&dirty); err != nil {
		t.Fatal(err)
	}
	if !p.lastStart.Equal(later) && dirty == 0 {
		t.Fatalf("Older work overwrote latest calendar time and no repair is queued: calendar=%s, latest=%s, needs_sync=%d", p.lastStart, later, dirty)
	}
}

func TestCollectiveLeaveUsesScheduleTimezoneAcrossDST(t *testing.T) {
	h := securitySeed(t)
	securityExec(t, h, `INSERT INTO availability_schedules(id,user_id,name,timezone,is_default)VALUES('ny-work','member-a','Work','America/New_York',1)`)
	securityExec(t, h, `INSERT INTO ooo_entries(id,user_id,dates_json)VALUES('dst-away','member-a','["2027-03-14"]')`)
	windows, err := h.awayWindows(context.Background(), "member-a", "event-a")
	if err != nil || len(windows) != 1 {
		t.Fatal(windows, err)
	}
	if windows[0].End.Sub(windows[0].Start) != 23*time.Hour || windows[0].Start.UTC().Hour() != 5 || windows[0].End.UTC().Hour() != 4 {
		t.Fatal("leave date used profile UTC or a fixed 24-hour day", windows)
	}
}
