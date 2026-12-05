package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/booking"
	"github.com/calnode/calnode/internal/mailer"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type rescheduleNotificationProbe struct{ calls chan struct{} }

func (p rescheduleNotificationProbe) Send(context.Context, mailer.Message) error {
	p.calls <- struct{}{}
	return nil
}

func TestRescheduleLimit_noopAcrossTransportsDoesNotDispatchInvites(t *testing.T) {
	for _, transport := range []string{"REST", "MCP", "manage"} {
		t.Run(transport, func(t *testing.T) {
			h, database, key, owner := setupWorkspaceWithDB(t)
			_, etID := seedEventTypeHTTP(t, h, key)
			start := futureAt(4, 10, 0)
			// Seed through the service, so there are no initial confirmation goroutines.
			b, err := booking.New(database).Create(context.Background(), booking.CreateParams{EventTypeID: etID, HostIDs: []string{owner}, StartAt: start, EndAt: start.Add(30 * time.Minute), Organizer: booking.Attendee{Name: "Test", Email: "test@example.test", IANATimezone: "UTC"}})
			if err != nil {
				t.Fatal(err)
			}
			token := issueTestToken(t, database, b.ID)
			notifications := make(chan struct{}, 8)
			h.SetMailer(rescheduleNotificationProbe{notifications}, "https://local.example.test")
			if transport == "MCP" {
				client := connectMCP(t, h)
				res, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "reschedule_booking", Arguments: map[string]any{"booking_id": b.ID, "new_slot_start": start.Format(time.RFC3339)}})
				if err != nil || res.IsError {
					t.Fatalf("%v %+v", err, res)
				}
			} else if transport == "REST" {
				rec := patchReschedule(t, h, b.ID, start.Format(time.RFC3339), key)
				if rec.Code != 200 {
					t.Fatal(rec.Code, rec.Body.String())
				}
			} else {
				req := httptest.NewRequest("POST", "/manage/"+token+"/reschedule", strings.NewReader(fmt.Sprintf(`{"start_at":%q}`, start.Format(time.RFC3339))))
				req.SetPathValue("token", token)
				rec := httptest.NewRecorder()
				h.RescheduleByToken(rec, req)
				if rec.Code != 200 {
					t.Fatal(rec.Code, rec.Body.String())
				}
			}
			select {
			case <-notifications:
				t.Fatal("no-op resent a notification/invitation")
			case <-time.After(100 * time.Millisecond):
			}
			if _, err := booking.New(database).ValidateManageToken(context.Background(), token); err != nil {
				t.Fatalf("no-op rotated token: %v", err)
			}
			var count int
			if err := database.QueryRow(`SELECT attendee_reschedule_count FROM bookings WHERE id=?`, b.ID).Scan(&count); err != nil || count != 0 {
				t.Fatal(count, err)
			}
		})
	}
}

func TestRescheduleLimit_publicPageSlotsAndMutationAgree(t *testing.T) {
	h, database, key, owner := setupWorkspaceWithDB(t)
	slug, etID := seedEventTypeHTTP(t, h, key)
	seedFullAvailabilityDB(t, database, owner)
	id := createBookingViaHTTP(t, h, slug, futureAt(4, 10, 0).Format(time.RFC3339))
	mustExec(t, database, `UPDATE bookings SET attendee_reschedule_count=2 WHERE id=?`, id)
	token := issueTestToken(t, database, id)
	page := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/manage/"+token, nil)
	req.SetPathValue("token", token)
	h.ManagePage(page, req)
	if page.Code != 200 || strings.Contains(page.Body.String(), `id="reschedule-btn"`) || !strings.Contains(page.Body.String(), "Reschedule limit reached") {
		t.Fatal(page.Code, page.Body.String())
	}
	rec := httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/manage/"+token+"/slots", nil)
	req.SetPathValue("token", token)
	h.ManageSlots(rec, req)
	if rec.Code != 403 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("POST", "/manage/"+token+"/reschedule", strings.NewReader(fmt.Sprintf(`{"start_at":%q}`, futureAt(5, 10, 0).Format(time.RFC3339))))
	req.SetPathValue("token", token)
	h.RescheduleByToken(rec, req)
	if rec.Code != 403 || !strings.Contains(rec.Body.String(), "limit reached") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var count int
	if err := database.QueryRow(`SELECT attendee_reschedule_count FROM bookings WHERE id=?`, id).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	// Changing the event's policy is the same authorized PATCH used by UI and agents.
	rec = httptest.NewRecorder()
	req = authReq(http.MethodPatch, "/v1/event-types/"+slug, `{"max_reschedules":3}`, key)
	req.SetPathValue("slug", slug)
	h.RequireAuth(h.PatchEventType)(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"max_reschedules":3`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var maximum int
	if err := database.QueryRow(`SELECT max_reschedules FROM event_types WHERE id=?`, etID).Scan(&maximum); err != nil || maximum != 3 {
		t.Fatal(maximum, err)
	}
	// An event copy keeps the policy; it does not silently regain the default.
	copyRec := duplicate(t, h, key, slug)
	if copyRec.Code != 201 || !strings.Contains(copyRec.Body.String(), `"max_reschedules":3`) {
		t.Fatal(copyRec.Code, copyRec.Body.String())
	}
}

func TestRescheduleLimit_hostOverridePreservesQuotaAcrossTransports(t *testing.T) {
	for _, transport := range []string{"REST", "MCP"} {
		t.Run(transport, func(t *testing.T) {
			h, database, key, owner := setupWorkspaceWithDB(t)
			slug, _ := seedEventTypeHTTP(t, h, key)
			seedFullAvailabilityDB(t, database, owner)
			id := createBookingViaHTTP(t, h, slug, futureAt(4, 10, 0).Format(time.RFC3339))
			mustExec(t, database, `UPDATE bookings SET attendee_reschedule_count=2 WHERE id=?`, id)
			next := futureAt(5, 10, 0).Format(time.RFC3339)
			if transport == "REST" {
				rec := patchReschedule(t, h, id, next, key)
				if rec.Code != 200 {
					t.Fatal(rec.Code, rec.Body.String())
				}
			} else {
				client := connectMCP(t, h)
				result, err := client.CallTool(context.Background(), &mcp.CallToolParams{Name: "reschedule_booking", Arguments: map[string]any{"booking_id": id, "new_slot_start": next}})
				if err != nil || result.IsError {
					t.Fatalf("%v %+v", err, result)
				}
			}
			var count int
			var start string
			if err := database.QueryRow(`SELECT attendee_reschedule_count,start_at FROM bookings WHERE id=?`, id).Scan(&count, &start); err != nil || count != 2 || start != next {
				t.Fatal(count, start, err)
			}
		})
	}
}

func TestRescheduleLimit_validatesAndPreservesUnspecifiedPolicy(t *testing.T) {
	h, _, key, _ := setupWorkspaceWithDB(t)
	slug, _ := seedEventTypeHTTP(t, h, key)
	for _, tc := range []struct {
		body          string
		code, maximum int
	}{
		{`{"max_reschedules":0}`, 200, 0}, {`{"max_reschedules":-1}`, 400, 0}, {`{"max_reschedules":2.5}`, 400, 0},
		{`{"max_reschedules":1001}`, 400, 0}, {`{"name":"Renamed"}`, 200, 0}, {`{"max_reschedules":2}`, 200, 2},
	} {
		rec := httptest.NewRecorder()
		req := authReq("PATCH", "/v1/event-types/"+slug, tc.body, key)
		req.SetPathValue("slug", slug)
		h.RequireAuth(h.PatchEventType)(rec, req)
		if rec.Code != tc.code {
			t.Fatal(tc.body, rec.Code, rec.Body.String())
		}
		if tc.code == 200 {
			var result struct {
				Maximum int `json:"max_reschedules"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Maximum != tc.maximum {
				t.Fatal(result, err)
			}
		}
	}
}

func TestRescheduleLimit_creationUsesSamePolicy(t *testing.T) {
	h, _, key, _ := setupWorkspaceWithDB(t)
	for index, tc := range []struct {
		field         string
		code, maximum int
	}{
		{"", 201, 2}, {`,"max_reschedules":0`, 201, 0}, {`,"max_reschedules":3`, 201, 3}, {`,"max_reschedules":-1`, 400, 0}, {`,"max_reschedules":1.5`, 400, 0},
	} {
		body := fmt.Sprintf(`{"slug":"reschedule-policy-%d","name":"Policy","duration_minutes":30%s}`, index, tc.field)
		rec := httptest.NewRecorder()
		req := authReq("POST", "/v1/event-types", body, key)
		h.RequireAuth(h.CreateEventType)(rec, req)
		if rec.Code != tc.code {
			t.Fatal(body, rec.Code, rec.Body.String())
		}
		if tc.code == 201 {
			var result struct {
				Maximum int `json:"max_reschedules"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.Maximum != tc.maximum {
				t.Fatal(result, err)
			}
		}
	}
}
