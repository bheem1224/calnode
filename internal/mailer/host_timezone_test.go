package mailer

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestHostNotificationsUseRecipientTimezone(t *testing.T) {
	for _, zone := range []struct {
		name, start, hostZone, attendeeZone, hostClock, attendeeClock, hostAbbr, attendeeAbbr string
	}{
		{"winter", "2026-12-10T18:00:00Z", "America/New_York", "America/Los_Angeles", "1:00 PM", "10:00 AM", "EST", "PST"},
		{"summer", "2026-07-10T17:00:00Z", "America/New_York", "America/Los_Angeles", "1:00 PM", "10:00 AM", "EDT", "PDT"},
		{"London and Arizona", "2026-07-10T17:00:00Z", "Europe/London", "America/Phoenix", "6:00 PM", "10:00 AM", "BST", "MST"},
		{"London winter and Arizona", "2026-12-10T18:00:00Z", "Europe/London", "America/Phoenix", "6:00 PM", "11:00 AM", "GMT", "MST"},
	} {
		for _, notification := range []struct {
			name string
			send func(context.Context, Mailer, BookingData) error
		}{
			{"confirmation", SendConfirmation},
			{"cancellation", SendCancellation},
			{"reschedule", SendReschedule},
		} {
			t.Run(zone.name+"/"+notification.name, func(t *testing.T) {
				d := testBookingData()
				d.StartAt, _ = time.Parse(time.RFC3339, zone.start)
				d.EndAt = d.StartAt.Add(30 * time.Minute)
				d.PreviousStartAt, d.PreviousEndAt = d.StartAt.Add(-24*time.Hour), d.EndAt.Add(-24*time.Hour)
				d.HostTimezone, d.OrganizerTimezone = zone.hostZone, zone.attendeeZone
				d.AttachICS = true
				capture := &captureMailer{}
				if err := notification.send(context.Background(), capture, d); err != nil {
					t.Fatal(err)
				}
				messages := capture.all()
				if len(messages) != 2 {
					t.Fatalf("got %d messages, want attendee and host", len(messages))
				}
				for i, want := range []struct{ clock, abbr, wrong, recipient string }{
					{zone.attendeeClock, zone.attendeeAbbr, zone.hostAbbr, d.OrganizerEmail},
					{zone.hostClock, zone.hostAbbr, zone.attendeeAbbr, d.HostEmail},
				} {
					msg := messages[i]
					if len(msg.To) != 1 || msg.To[0] != want.recipient {
						t.Fatalf("unexpected notification recipient: %v", msg.To)
					}
					for format, body := range map[string]string{"text": msg.Text, "HTML": msg.HTML} {
						if !strings.Contains(body, want.clock) || !strings.Contains(body, " "+want.abbr) || strings.Contains(body, " "+want.wrong) {
							t.Errorf("%s recipient %d has wrong timezone: %s", format, i, body)
						}
					}
					if len(msg.Attachments) != 1 || !strings.Contains(string(msg.Attachments[0].Content), "DTSTART:"+d.StartAt.UTC().Format("20060102T150405Z")) {
						t.Errorf("recipient %d calendar attachment changed its UTC instant", i)
					}
				}
				if d.OrganizerTimezone != zone.attendeeZone {
					t.Fatal("host notification mutated the attendee timezone")
				}
			})
		}
	}
}

func TestHostNotificationConvertsLocalDateAcrossMidnight(t *testing.T) {
	d := testBookingData()
	d.StartAt = time.Date(2026, 12, 11, 5, 30, 0, 0, time.UTC)
	d.EndAt = d.StartAt.Add(30 * time.Minute)
	d.HostTimezone, d.OrganizerTimezone = "America/New_York", "America/Los_Angeles"
	capture := &captureMailer{}
	if err := SendConfirmation(context.Background(), capture, d); err != nil {
		t.Fatal(err)
	}
	messages := capture.all()
	for i, want := range []string{"Thu 10 Dec 2026, 9:30 PM", "Fri 11 Dec 2026, 12:30 AM"} {
		if !strings.Contains(messages[i].Text, want) || !strings.Contains(messages[i].HTML, want) {
			t.Errorf("recipient %d has the wrong local date/time", i)
		}
	}
}

func TestHostNotificationMissingTimezoneDoesNotUseAttendeeTimezone(t *testing.T) {
	for _, zone := range []string{"", "Invalid/Zone"} {
		d := testBookingData()
		d.OrganizerTimezone, d.HostTimezone = "America/Los_Angeles", zone
		capture := &captureMailer{}
		if err := SendConfirmationToHost(context.Background(), capture, d); err != nil {
			t.Fatal(err)
		}
		if body := capture.all()[0].Text; !strings.Contains(body, "9:00 AM UTC") || strings.Contains(body, "PDT") {
			t.Errorf("unknown host timezone should fall back to UTC: %s", body)
		}
	}
}
