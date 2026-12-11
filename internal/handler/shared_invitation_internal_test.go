package handler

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
	"github.com/calnode/calnode/internal/mailer"
)

func collectiveFixture(t *testing.T) *inviteFixture {
	t.Helper()
	f := newInviteFixture(t, false)
	if rec := f.createEventType(t, "shared", "calendar"); rec.Code != 201 {
		t.Fatal(rec.Body.String())
	}
	securityExec(t, f.h, `UPDATE event_types SET routing_mode='collective' WHERE slug='shared'`)
	for i, role := range []string{"required", "optional"} {
		id := fmt.Sprintf("colleague-%d", i)
		securityExec(t, f.h, `INSERT INTO users(id,email,name,iana_timezone)VALUES(?,?,?,'UTC')`, id, id+"@example.test", id)
		securityExec(t, f.h, `INSERT INTO event_type_hosts(id,event_type_id,user_id,role,priority)SELECT ?,id,?,?,? FROM event_types WHERE slug='shared'`, id, id, role, i+1)
		for day := 0; day < 7; day++ {
			securityExec(t, f.h, `INSERT INTO availability_rules(id,user_id,day_of_week,start_time,end_time)VALUES(?,?,?,'00:00','23:59')`, fmt.Sprintf("%s-%d", id, day), id, day)
		}
	}
	return f
}
func TestSharedInvitationOneOrganizerRequiredAndOptionalAttendees(t *testing.T) {
	f := collectiveFixture(t)
	id, _ := f.book(t, "shared")
	events := f.cal.events()
	if len(events) != 1 {
		t.Fatalf("created %d meetings, want one", len(events))
	}
	e := events[0]
	if e.OrganizerEmail != inviteBookerEmail || !slices.Contains(e.RequiredGuests, "colleague-0@example.test") || !slices.Contains(e.Guests, "colleague-1@example.test") {
		t.Fatalf("wrong invitation recipients: %+v", e)
	}
	var seats, optional int
	_ = f.h.db.QueryRow(`SELECT COUNT(*),SUM(attendance_role='optional') FROM booking_hosts WHERE booking_id=?`, id).Scan(&seats, &optional)
	if seats != 3 || optional != 1 {
		t.Fatalf("lost attendance role: %d seats %d optional", seats, optional)
	}
	for _, email := range []string{inviteHostEmail, "colleague-0@example.test", "colleague-1@example.test"} {
		msg := f.waitFor(t, email, 1)
		if icsOf(msg) != "" {
			t.Fatalf("shared participant %s got a separate ICS invitation", email)
		}
	}
	// Replaying confirmation must neither create a meeting nor resend any mail.
	before := len(f.mail.recipients())
	raw := fmt.Sprintf(`{"booking_id":%q}`, id)
	if err := f.h.JobBookingConfirm(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	if len(f.cal.events()) != 1 || len(f.mail.recipients()) != before {
		t.Fatal("confirmation replay duplicated a meeting or notification")
	}
}
func TestLegacyCollectiveRetainsSeparateCopies(t *testing.T) {
	f := collectiveFixture(t)
	var et, host string
	_ = f.h.db.QueryRow(`SELECT id,user_id FROM event_types WHERE slug='shared'`).Scan(&et, &host)
	start := time.Now().UTC().Add(72 * time.Hour)
	b, err := f.h.bookingSvc.Create(context.Background(), booking.CreateParams{EventTypeID: et, HostIDs: []string{host, "colleague-0"}, RoutingMode: "collective", StartAt: start, EndAt: start.Add(30 * time.Minute), Organizer: booking.Attendee{Name: "Client", Email: inviteBookerEmail}})
	if err != nil {
		t.Fatal(err)
	}
	securityExec(t, f.h, `UPDATE bookings SET calendar_layout='legacy' WHERE id=?`, b.ID)
	securityExec(t, f.h, `INSERT INTO calendar_connections(id,user_id,provider,access_token_enc,calendar_id,is_destination)VALUES('legacy-second','colleague-0','google','x','primary',1)`)
	if err = f.h.JobBookingConfirm(context.Background(), fmt.Sprintf(`{"booking_id":%q}`, b.ID)); err != nil {
		t.Fatal(err)
	}
	if len(f.cal.events()) != 2 {
		t.Fatal("legacy booking was converted to a shared invitation")
	}
}
func TestCollectiveVacationSkipsColleagueButNeverOrganizer(t *testing.T) {
	h := securitySeed(t)
	start := time.Date(2027, 1, 4, 10, 0, 0, 0, time.UTC)
	securityExec(t, h, `INSERT INTO ooo_entries(id,user_id,dates_json)VALUES('away','member-b','["2027-01-04"]')`)
	ids, err := h.collectiveHostsAt(context.Background(), &bookableEventType{RoutingMode: "collective"}, []string{"member-a", "member-b"}, start, start.Add(time.Hour))
	if err != nil || len(ids) != 1 || ids[0] != "member-a" {
		t.Fatal(ids, err)
	}
	_, err = h.collectiveHostsAt(context.Background(), &bookableEventType{RoutingMode: "collective"}, []string{"member-b", "member-a"}, start, start.Add(time.Hour))
	if err != errSlotUnavailable {
		t.Fatal("organizer was silently replaced", err)
	}
}

func createSharedBooking(t *testing.T, f *inviteFixture) *booking.Booking {
	t.Helper()
	var et, host string
	if err := f.h.db.QueryRow(`SELECT id,user_id FROM event_types WHERE slug='shared'`).Scan(&et, &host); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Hour)
	b, err := f.h.bookingSvc.Create(context.Background(), booking.CreateParams{EventTypeID: et, HostIDs: []string{host, "colleague-0"}, OptionalHosts: []string{"colleague-1"}, RoutingMode: "collective", StartAt: start, EndAt: start.Add(30 * time.Minute), Organizer: booking.Attendee{Name: "Client", Email: inviteBookerEmail, IANATimezone: "UTC"}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type recoveringInvitationProvider struct {
	*inviteProvider
	unavailable bool
}

func (p *recoveringInvitationProvider) CreateEvent(ctx context.Context, user string, in calendar.CreateEventParams) (string, string, string, error) {
	if p.unavailable {
		return "", "", "", fmt.Errorf("isolated provider outage")
	}
	return p.inviteProvider.CreateEvent(ctx, user, in)
}
func TestSharedInvitationOutageStaysVisibleAndRecoversOnce(t *testing.T) {
	f := collectiveFixture(t)
	p := &recoveringInvitationProvider{inviteProvider: f.cal, unavailable: true}
	svc := calendar.NewService(f.h.db)
	svc.Register(p)
	f.h.SetCalendar(svc)
	b := createSharedBooking(t, f)
	assertSharedDeliveryLogs(t, f, "pending")
	raw := fmt.Sprintf(`{"booking_id":%q}`, b.ID)
	if err := f.h.JobBookingConfirm(context.Background(), raw); err == nil {
		t.Fatal("outage reported successful delivery")
	}
	if len(f.mail.recipients()) != 0 {
		t.Fatal("sent incomplete meeting during provider outage")
	}
	cookie := securitySession(t, f.h, b.HostID, true, false)
	rec := securityCall(f.h, f.h.GetSecurityOperations, cookie, http.MethodGet, "/v1/settings/security/operations", "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "calendar.delivery") {
		t.Fatalf("failure not visible: %d %s", rec.Code, rec.Body.String())
	}
	assertSharedDeliveryLogs(t, f, "needs_attention")
	p.unavailable = false
	for i := 0; i < 2; i++ {
		if err := f.h.JobBookingConfirm(context.Background(), raw); err != nil {
			t.Fatal(err)
		}
	}
	assertSharedDeliveryLogs(t, f, "delivered")
	if len(f.cal.events()) != 1 || len(f.mail.recipients()) != 4 {
		t.Fatalf("duplicated recovery: events=%d recipients=%v", len(f.cal.events()), f.mail.recipients())
	}
	var pending int
	_ = f.h.db.QueryRow(`SELECT COUNT(*) FROM booking_hosts WHERE booking_id=? AND calendar_error<>''`, b.ID).Scan(&pending)
	if pending != 0 {
		t.Fatal("recovered delivery still reports failed")
	}
}
func TestCollectiveRescheduleDropsUnavailableOptionalAndAwaySeats(t *testing.T) {
	f := collectiveFixture(t)
	b := createSharedBooking(t, f)
	ctx := context.Background()
	next := b.StartAt.Add(24 * time.Hour)
	// Another Calnode booking makes the optional attendee unavailable.
	_, err := f.h.bookingSvc.Create(ctx, booking.CreateParams{EventTypeID: b.EventTypeID, HostIDs: []string{"colleague-1"}, RoutingMode: "fixed", StartAt: next, EndAt: next.Add(30 * time.Minute), Organizer: booking.Attendee{Name: "Other", Email: "other@example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	securityExec(t, f.h, `INSERT INTO ooo_entries(id,user_id,dates_json)VALUES('required-away','colleague-0',?)`, `["`+next.Format("2006-01-02")+`"]`)
	if err = f.h.validateRescheduleTime(ctx, b.ID, b.EventTypeID, b.HostID, next, next.Add(30*time.Minute)); err != nil {
		t.Fatalf("unavailable non-organizer blocked move: %v", err)
	}
	moved, _, err := f.h.bookingSvc.RescheduleWithChange(ctx, b.ID, next, next.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	hosts, err := f.h.assignedHosts(ctx, moved.ID)
	if err != nil || len(hosts) != 1 || !hosts[0].IsPrimary {
		t.Fatalf("wrong resulting participants: %+v %v", hosts, err)
	}
	var queued int
	_ = f.h.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE type='booking.changed' AND json_extract(payload,'$.booking_id')=?`, b.ID).Scan(&queued)
	if queued != 1 {
		t.Fatal("reschedule effects were not committed with booking")
	}
}
func TestSharedRescheduleNotifiesEveryHostAndSkipsObsoleteChanges(t *testing.T) {
	f := collectiveFixture(t)
	b := createSharedBooking(t, f)
	ctx := context.Background()
	if err := f.h.JobBookingConfirm(ctx, fmt.Sprintf(`{"booking_id":%q}`, b.ID)); err != nil {
		t.Fatal(err)
	}
	next := b.StartAt.Add(24 * time.Hour)
	moved, _, err := f.h.bookingSvc.RescheduleWithChange(ctx, b.ID, next, next.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]string{"booking_id": b.ID, "revision": moved.UpdatedAt.Format(time.RFC3339Nano), "previous_start": b.StartAt.Format(time.RFC3339Nano), "previous_end": b.EndAt.Format(time.RFC3339Nano)})
	for i := 0; i < 2; i++ {
		if err = f.h.JobBookingChanged(ctx, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.mail.recipients()) != 8 {
		t.Fatalf("reschedule should notify attendee and each host once: %v", f.mail.recipients())
	}
	// A confirmation replay after rescheduling must not send confirmations again.
	if err = f.h.JobBookingConfirm(ctx, fmt.Sprintf(`{"booking_id":%q}`, b.ID)); err != nil {
		t.Fatal(err)
	}
	sent := len(f.mail.recipients())
	if sent != 8 {
		t.Fatal("confirmation retry resent delivered recipients")
	}
	old, _ := json.Marshal(map[string]string{"booking_id": b.ID, "revision": b.UpdatedAt.Format(time.RFC3339Nano), "previous_start": b.StartAt.Format(time.RFC3339Nano)})
	if err = f.h.JobBookingChanged(ctx, string(old)); err != nil {
		t.Fatal(err)
	}
	if len(f.mail.recipients()) != sent {
		t.Fatal("obsolete revision sent notifications")
	}
}

type ambiguousInvitationMailer struct{ capture *captureMailer }

func (m ambiguousInvitationMailer) Send(ctx context.Context, msg mailer.Message) error {
	if err := m.capture.Send(ctx, msg); err != nil {
		return err
	}
	if msg.To[0] == inviteBookerEmail {
		return fmt.Errorf("SMTP acknowledgement lost")
	}
	return nil
}
func TestSharedConfirmationUncertainRecipientDoesNotReplayOthers(t *testing.T) {
	f := collectiveFixture(t)
	f.h.SetMailer(ambiguousInvitationMailer{f.mail}, "https://book.team.example")
	b := createSharedBooking(t, f)
	raw := fmt.Sprintf(`{"booking_id":%q}`, b.ID)
	for i := 0; i < 2; i++ {
		if err := f.h.JobBookingConfirm(context.Background(), raw); err == nil {
			t.Fatal("uncertain SMTP send silently treated as delivered")
		}
	}
	if len(f.mail.recipients()) != 4 || len(f.cal.events()) != 1 {
		t.Fatalf("retry duplicated recipients: %v", f.mail.recipients())
	}
	// Only a reviewed, freshly authenticated retry may retry this recipient.
	f.h.SetMailer(f.mail, "https://book.team.example")
	jobID := "booking.confirm:" + b.ID
	securityExec(t, f.h, `UPDATE jobs SET status='failed' WHERE id=?`, jobID)
	cookie := securitySession(t, f.h, b.HostID, true, false)
	rec := securityCall(f.h, f.h.RetrySecurityJob, cookie, "POST", "/v1/settings/security/jobs/"+jobID+"/retry", "{}", map[string]string{"id": jobID})
	if rec.Code != 200 {
		t.Fatal("reviewed retry failed", rec.Code, rec.Body.String())
	}
	if err := f.h.JobBookingConfirm(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
	if len(f.mail.recipients()) != 5 || len(f.cal.events()) != 1 {
		t.Fatal("reviewed retry replayed acknowledged recipients", f.mail.recipients())
	}
}
func TestCancellationContactUsesBookedOrganizerForEitherCancellationPath(t *testing.T) {
	for _, attendee := range []bool{false, true} {
		t.Run(fmt.Sprint(attendee), func(t *testing.T) {
			f := collectiveFixture(t)
			b := createSharedBooking(t, f)
			ctx := context.Background()
			securityExec(t, f.h, `UPDATE event_types SET is_public=0,msg_cancellation='Contact {Host} at {HostEmail}.',html_cancellation='<p>Contact <a href="mailto:{HostEmail}">{Host}</a>.</p>' WHERE id=?`, b.EventTypeID)
			var err error
			if attendee {
				var token string
				token, err = f.h.bookingSvc.IssueManageToken(ctx, b.ID)
				if err == nil {
					_, err = f.h.bookingSvc.CancelByToken(ctx, token, "changed plans")
				}
			} else {
				err = f.h.bookingSvc.CancelByID(ctx, b.ID, "host cancelled")
			}
			if err != nil {
				t.Fatal(err)
			}
			cancelled, err := f.h.bookingSvc.Get(ctx, b.ID)
			if err != nil {
				t.Fatal(err)
			}
			f.h.cancelSideEffects(*cancelled)
			msg := f.mail.find(inviteBookerEmail)
			if msg == nil || !strings.Contains(msg.Text, inviteHostEmail) || !strings.Contains(msg.HTML, "mailto:"+inviteHostEmail) || strings.Contains(msg.Text, "{HostEmail}") || strings.Contains(msg.Text, "/book/shared") {
				t.Fatalf("missing booked-host contact: %+v", msg)
			}
		})
	}
}

func TestSharedCohostCalendarCopyIsRecognizedDuringReschedule(t *testing.T) {
	f := collectiveFixture(t)
	b := createSharedBooking(t, f)
	ctx := context.Background()
	if err := f.h.JobBookingConfirm(ctx, fmt.Sprintf(`{"booking_id":%q}`, b.ID)); err != nil {
		t.Fatal(err)
	}
	own, err := f.h.ownCalendarEvents(ctx, "colleague-0", b.StartAt.Add(-time.Hour).Format(time.RFC3339Nano), b.EndAt.Add(time.Hour).Format(time.RFC3339Nano))
	if err != nil || len(own) != 1 || !own[0].Start.Equal(b.StartAt) {
		t.Fatalf("cohost's invited copy treated as an unrelated busy event: %+v %v", own, err)
	}
}
func TestCollectiveOrganizerOrderAndRequiredRoleAreSaved(t *testing.T) {
	f := collectiveFixture(t)
	var et, owner string
	if err := f.h.db.QueryRow(`SELECT id,user_id FROM event_types WHERE slug='shared'`).Scan(&et, &owner); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"hosts":[{"user_id":"colleague-0","role":"required","priority":99},{"user_id":%q,"role":"required","priority":-5},{"user_id":"colleague-1","role":"optional","priority":-99}]}`, owner)
	rec := f.do(t, f.h.SetEventTypeHosts, "PUT", "/v1/event-types/shared", body)
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	hosts, err := f.h.resolveEventTypeHosts(context.Background(), et)
	if err != nil || len(hosts) != 3 || hosts[0].UserID != "colleague-0" || hosts[0].Priority != 0 {
		t.Fatal("organizer order lost", hosts, err)
	}
	for _, role := range []string{"optional", "rotation"} {
		rec = f.do(t, f.h.SetEventTypeHosts, "PUT", "/v1/event-types/shared", fmt.Sprintf(`{"hosts":[{"user_id":"colleague-0","role":%q},{"user_id":%q,"role":"required"}]}`, role, owner))
		if rec.Code != 400 {
			t.Fatal("invalid collective organizer accepted", role, rec.Code)
		}
	}
}

type nonInvitingSharedProvider struct{ *inviteProvider }

func (*nonInvitingSharedProvider) InvitesGuests() bool { return false }
func TestSharedInvitationCannotSilentlyFallBackToNonInvitingProvider(t *testing.T) {
	f := collectiveFixture(t)
	b := createSharedBooking(t, f)
	svc := calendar.NewService(f.h.db)
	svc.Register(&nonInvitingSharedProvider{f.cal})
	f.h.SetCalendar(svc)
	if err := f.h.JobBookingConfirm(context.Background(), fmt.Sprintf(`{"booking_id":%q}`, b.ID)); err == nil {
		t.Fatal("unsupported shared invitation reported delivered")
	}
	if len(f.mail.recipients()) != 0 || len(f.cal.events()) != 0 {
		t.Fatal("incomplete shared invitation was dispatched")
	}
}

func assertSharedDeliveryLogs(t *testing.T, f *inviteFixture, want string) {
	t.Helper()
	rec := httptest.NewRecorder()
	f.h.agentApplicationLogs(rec, httptest.NewRequest("GET", "/v1/agent/application-logs", nil))
	var body struct {
		Deliveries []struct {
			State string `json:"state"`
		} `json:"calendar_deliveries"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || len(body.Deliveries) != 3 {
		t.Fatal("missing per-host delivery evidence", rec.Code, rec.Body.String())
	}
	for _, item := range body.Deliveries {
		if want == "delivered" {
			if item.State != "provider_accepted" && item.State != "invited_via_organizer" {
				t.Fatal(item.State)
			}
		} else if item.State != want {
			t.Fatalf("cohost delivery reported %s, want %s", item.State, want)
		}
	}
}
func TestExpiredUnpaidHoldDoesNotStartCancellationEmails(t *testing.T) {
	f := collectiveFixture(t)
	b := createSharedBooking(t, f)
	ctx := context.Background()
	securityExec(t, f.h, `UPDATE bookings SET payment_status='pending' WHERE id=?`, b.ID)
	if err := f.h.bookingSvc.CancelByID(ctx, b.ID, "payment not completed"); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := f.h.db.QueryRow(`SELECT payload FROM jobs WHERE type='booking.changed' AND json_extract(payload,'$.booking_id')=?`, b.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if err := f.h.JobBookingChanged(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if len(f.mail.recipients()) != 0 {
		t.Fatal("expired checkout emitted new cancellation mail")
	}
}
