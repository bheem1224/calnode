package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/booking"
	"github.com/calnode/calnode/internal/calendar"
	"github.com/calnode/calnode/internal/slots"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type holidayCalendarProbe struct {
	blockedHosts []string
	conflictCalendar
	day      string
	wantZone string
	t        *testing.T
}

func (p *holidayCalendarProbe) FreeBusyDetails(ctx context.Context, id string, from, to time.Time) (calendar.BusyDetails, error) {
	if p.blockedHosts != nil && !slices.Contains(p.blockedHosts, id) {
		return calendar.BusyDetails{}, nil
	}
	loc, err := calendar.HolidayLocation(ctx, nil, id)
	if err != nil {
		return calendar.BusyDetails{}, err
	}
	if p.wantZone != "" && loc.String() != p.wantZone {
		p.t.Errorf("holiday zone %s, want %s", loc, p.wantZone)
	}
	d, err := time.Parse(time.DateOnly, p.day)
	if err != nil {
		return calendar.BusyDetails{}, err
	}
	iv, err := calendar.HolidayDates(p.day, d.AddDate(0, 0, 1).Format(time.DateOnly), loc)
	return calendar.BusyDetails{Holidays: []slots.Interval{iv}}, err
}

func TestHolidayCalendarBlocksListingAndDirectBookingsDespiteOwnEvent(t *testing.T) {
	for _, mode := range []string{"fixed", "collective", "round_robin"} {
		t.Run(mode, func(t *testing.T) {
			h, db, key, owner := setupWorkspaceWithDB(t)
			slug, etID := seedEventTypeHTTP(t, h, key)
			seedFullAvailabilityDB(t, db, owner)
			start := futureAt(5, 10, 0)
			calendarCheckExec(t, db, `UPDATE event_types SET routing_mode=? WHERE id=?`, mode, etID)
			// A cancelled Calnode event is normally excluded from provider busy data.
			// It must not punch a bookable hole in a selected holiday calendar.
			calendarCheckExec(t, db, `INSERT INTO bookings(id,event_type_id,host_id,start_at,end_at,status) VALUES('old',?,?,?,?,'cancelled')`, etID, owner, start.Format(time.RFC3339), start.Add(time.Hour).Format(time.RFC3339))
			calendarCheckExec(t, db, `INSERT INTO booking_hosts(booking_id,user_id,external_event_id) VALUES('old',?,'old-external')`, owner)
			svc := calendar.NewService(db)
			svc.Register(&holidayCalendarProbe{conflictCalendar: conflictCalendar{name: "google"}, day: start.Format(time.DateOnly), wantZone: "UTC", t: t})
			h.SetCalendar(svc)
			req := httptest.NewRequest("GET", "/v1/event-types/"+slug+"/slots?from="+start.Format(time.DateOnly)+"&to="+start.Format(time.DateOnly)+"&tz=Asia/Tokyo", nil)
			req.SetPathValue("slug", slug)
			rec := httptest.NewRecorder()
			h.GetSlots(rec, req)
			if rec.Code != 200 {
				t.Fatal(rec.Code, rec.Body.String())
			}
			var body struct {
				Slots    []json.RawMessage `json:"slots"`
				Degraded bool              `json:"degraded"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if len(body.Slots) != 0 || body.Degraded {
				t.Fatal("holiday offered bookable slots", rec.Body.String())
			}
			rec = calendarCheckRequest(h, slug, start)
			if rec.Code != 409 {
				t.Fatal(rec.Code, rec.Body.String())
			}
			var count int
			if err := db.QueryRow(`SELECT COUNT(*) FROM bookings WHERE status!='cancelled'`).Scan(&count); err != nil || count != 0 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestHolidayCalendarBlocksRescheduleAcrossTransports(t *testing.T) {
	for _, transport := range []string{"REST", "MCP", "manage"} {
		t.Run(transport, func(t *testing.T) {
			h, db, key, owner := setupWorkspaceWithDB(t)
			_, etID := seedEventTypeHTTP(t, h, key)
			seedFullAvailabilityDB(t, db, owner)
			start := futureAt(4, 10, 0)
			target := start.AddDate(0, 0, 1)
			b, err := booking.New(db).Create(context.Background(), booking.CreateParams{EventTypeID: etID, HostIDs: []string{owner}, StartAt: start, EndAt: start.Add(30 * time.Minute), Organizer: booking.Attendee{Name: "Local test", Email: "test@example.test", IANATimezone: "UTC"}})
			if err != nil {
				t.Fatal(err)
			}
			svc := calendar.NewService(db)
			svc.Register(&holidayCalendarProbe{conflictCalendar: conflictCalendar{name: "microsoft"}, day: target.Format(time.DateOnly), wantZone: "UTC", t: t})
			h.SetCalendar(svc)
			notifications := make(chan struct{}, 8)
			h.SetMailer(rescheduleNotificationProbe{notifications}, "https://local.example.test")
			if transport == "REST" {
				rec := patchReschedule(t, h, b.ID, target.Format(time.RFC3339), key)
				if rec.Code != 409 {
					t.Fatal(rec.Code, rec.Body.String())
				}
			} else if transport == "MCP" {
				client := connectMCP(t, h)
				res, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "reschedule_booking", Arguments: map[string]any{"booking_id": b.ID, "new_slot_start": target.Format(time.RFC3339)}})
				if err != nil || !res.IsError {
					t.Fatal(res, err)
				}
			} else {
				token := issueTestToken(t, db, b.ID)
				req := httptest.NewRequest(http.MethodPost, "/manage/"+token+"/reschedule", strings.NewReader(fmt.Sprintf(`{"start_at":%q}`, target.Format(time.RFC3339))))
				req.SetPathValue("token", token)
				rec := httptest.NewRecorder()
				h.RescheduleByToken(rec, req)
				if rec.Code != 409 {
					t.Fatal(rec.Code, rec.Body.String())
				}
			}
			var saved string
			var count int
			if err := db.QueryRow(`SELECT start_at,attendee_reschedule_count FROM bookings WHERE id=?`, b.ID).Scan(&saved, &count); err != nil {
				t.Fatal(err)
			}
			got, err := time.Parse(time.RFC3339Nano, saved)
			if err != nil || !got.Equal(start) || count != 0 {
				t.Fatal(saved, count, err)
			}
			select {
			case <-notifications:
				t.Fatal("rejected reschedule sent an invitation")
			default:
			}
		})
	}
}

func TestHolidayCalendarUsesEventScheduleTimezone(t *testing.T) {
	h, db, key, owner := setupWorkspaceWithDB(t)
	slug, etID := seedEventTypeHTTP(t, h, key)
	seedFullAvailabilityDB(t, db, owner)
	calendarCheckExec(t, db, `INSERT INTO availability_schedules(id,user_id,name,timezone) VALUES('holiday-zone',?,'Arizona hours','America/Phoenix')`, owner)
	calendarCheckExec(t, db, `UPDATE availability_rules SET schedule_id='holiday-zone' WHERE user_id=?`, owner)
	calendarCheckExec(t, db, `UPDATE event_types SET schedule_id='holiday-zone' WHERE id=?`, etID)
	loc, _ := time.LoadLocation("America/Phoenix")
	start := futureAt(5, 20, 0).In(loc)
	svc := calendar.NewService(db)
	svc.Register(&holidayCalendarProbe{conflictCalendar: conflictCalendar{name: "google"}, day: start.Format(time.DateOnly), wantZone: "America/Phoenix", t: t})
	h.SetCalendar(svc)
	rec := calendarCheckRequest(h, slug, start)
	if rec.Code != 409 {
		t.Fatal(rec.Code, rec.Body.String())
	}
}

func TestHolidayCalendarRotationSkipsOnlyHolidayHost(t *testing.T) {
	h, db, key, owner := setupWorkspaceWithDB(t)
	slug, etID := seedEventTypeHTTP(t, h, key)
	seedFullAvailabilityDB(t, db, owner)
	calendarCheckExec(t, db, `INSERT INTO users(id,email,name,iana_timezone) VALUES('available-host','available@example.test','Available','UTC')`)
	seedFullAvailabilityDB(t, db, "available-host")
	calendarCheckExec(t, db, `UPDATE event_types SET routing_mode='round_robin' WHERE id=?`, etID)
	calendarCheckExec(t, db, `DELETE FROM event_type_hosts WHERE event_type_id=?`, etID)
	for i, id := range []string{owner, "available-host"} {
		calendarCheckExec(t, db, `INSERT INTO event_type_hosts(id,event_type_id,user_id,role,priority) VALUES(?,?,?,'rotation',?)`, fmt.Sprintf("h-%d", i), etID, id, i)
	}
	start := futureAt(5, 10, 0)
	svc := calendar.NewService(db)
	svc.Register(&holidayCalendarProbe{conflictCalendar: conflictCalendar{name: "google"}, day: start.Format(time.DateOnly), blockedHosts: []string{owner}, wantZone: "UTC", t: t})
	h.SetCalendar(svc)
	rec := calendarCheckRequest(h, slug, start)
	if rec.Code != 201 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var got string
	if err := db.QueryRow(`SELECT user_id FROM booking_hosts`).Scan(&got); err != nil || got != "available-host" {
		t.Fatal(got, err)
	}
}
