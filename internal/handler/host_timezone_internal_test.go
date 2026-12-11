package handler

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/booking"
	"github.com/calnode/calnode/internal/mailer"
)

func TestHostNotificationsLoadEachAssignedHostsTimezone(t *testing.T) {
	f := newInviteFixture(t, false)
	var primaryID string
	if err := f.h.db.QueryRow(`SELECT id FROM users WHERE email=?`, inviteHostEmail).Scan(&primaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.db.Exec(`UPDATE users SET iana_timezone='America/New_York' WHERE id=?`, primaryID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.h.db.Exec(`INSERT INTO users(id,email,name,iana_timezone) VALUES('london-host','london@example.test','London host','Europe/London')`); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 7, 10, 17, 0, 0, 0, time.UTC)
	d := mailer.BookingData{
		BookingID: "timezone-notification-test", EventTypeName: "Local test",
		OrganizerName: "Attendee", OrganizerEmail: "guest@example.test", OrganizerTimezone: "America/Los_Angeles",
		StartAt: start, EndAt: start.Add(30 * time.Minute),
	}
	hosts := []assignedHost{
		{UserID: primaryID, Name: "Primary host", Email: inviteHostEmail, IsPrimary: true},
		{UserID: "london-host", Name: "London host", Email: "london@example.test"},
	}
	if rec := f.createEventType(t, "timezone-notice", "calendar"); rec.Code != 201 {
		t.Fatal(rec.Body.String())
	}
	if _, err := f.h.db.Exec(`INSERT INTO bookings(id,event_type_id,host_id,start_at,end_at,status)SELECT ?,id,?, ?,?,'confirmed' FROM event_types WHERE slug='timezone-notice'`, d.BookingID, primaryID, start.Format(time.RFC3339), start.Add(30*time.Minute).Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	b, err := f.h.bookingSvc.Get(context.Background(), d.BookingID)
	if err != nil {
		t.Fatal(err)
	}
	b.InviteDelivery = booking.InviteByCalendar
	if _, failed := f.h.notifyHosts(context.Background(), b, d, hosts, ""); failed {
		t.Fatal("host notifications failed")
	}
	for address, want := range map[string]string{inviteHostEmail: "1:00 PM EDT", "london@example.test": "6:00 PM BST"} {
		msg := f.mail.find(address)
		if msg == nil || !strings.Contains(msg.Text, want) || strings.Contains(msg.Text, "PDT") {
			t.Errorf("host %s did not receive its own timezone: %+v", address, msg)
		}
	}
	if d.OrganizerTimezone != "America/Los_Angeles" {
		t.Fatal("host dispatch mutated the attendee's timezone")
	}
	// Reschedule and reassignment call this same helper directly, rather than
	// notifyHosts. A host copy must resolve the requested host, not the prior host.
	hd := d
	f.h.applyHostInvite(context.Background(), &hd, booking.InviteByNone, "london-host")
	if hd.HostTimezone != "Europe/London" || hd.OrganizerTimezone != d.OrganizerTimezone {
		t.Fatalf("direct host copy has incorrect timezones: host=%q attendee=%q", hd.HostTimezone, hd.OrganizerTimezone)
	}
}
