package microsoft

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/calnode/calnode/internal/calendar"
)

// A provider can commit PATCH and lose the acknowledgement. A stale subsequent
// read must be rejected by its version precondition, never invite anyone twice.
func TestParticipantUpdateLostResponseAndStaleRead(t *testing.T) {
	c := newTestClient(t)
	connect(t, c, "host")
	var mu sync.Mutex
	reads, patches, accepted := 0, 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "GET":
			reads++
			if reads <= 2 {
				_, _ = w.Write([]byte(`{"@odata.etag":"v1","attendees":[{"emailAddress":{"address":"founder@example.test"},"type":"required"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"@odata.etag":"v2","attendees":[{"emailAddress":{"address":"founder@example.test"},"type":"required"},{"emailAddress":{"address":"optional@example.test"},"type":"optional"}]}`))
			}
		case "PATCH":
			patches++
			if r.Header.Get("If-Match") != "v1" {
				t.Error("missing concurrency precondition")
			}
			var body struct{ Attendees []graphAttendee }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if len(body.Attendees) != 2 || body.Attendees[0].Type != "required" || body.Attendees[1].Type != "optional" {
				t.Errorf("wrong participant roles: %+v", body)
			}
			if accepted > 0 {
				w.WriteHeader(412)
				return
			}
			accepted++
			w.WriteHeader(503)
		default:
			t.Errorf("unexpected request: %s", r.Method)
		}
	}))
	defer srv.Close()
	c.apiBase = srv.URL
	for i := 0; i < 3; i++ {
		err := c.UpdateParticipants(context.Background(), "host", "", "event-one", []string{"founder@example.test"}, []string{"optional@example.test", "OPTIONAL@example.test"})
		if (i < 2) != (err != nil) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if accepted != 1 || patches != 2 || reads != 3 {
		t.Fatalf("reads=%d patches=%d accepted=%d", reads, patches, accepted)
	}
}

func TestParticipantUpdateWithoutVersionNeverWrites(t *testing.T) {
	c := newTestClient(t)
	connect(t, c, "host")
	var patches int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" {
			patches++
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(`{"attendees":[]}`))
	}))
	defer srv.Close()
	c.apiBase = srv.URL
	if err := c.UpdateParticipants(context.Background(), "host", "", "event", []string{"founder@example.test"}, nil); err == nil {
		t.Fatal("unversioned attendee mutation accepted")
	}
	if patches != 0 {
		t.Fatal("wrote without a concurrency precondition")
	}
}

func TestCreateSharedEventWritesNativeRequiredAndOptionalRoles(t *testing.T) {
	c := newTestClient(t)
	connect(t, c, "host")
	var body graphEventReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Error("unexpected request", r.Method)
			w.WriteHeader(400)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.WriteHeader(201)
		_, _ = w.Write([]byte(`{"id":"shared-event"}`))
	}))
	defer srv.Close()
	c.apiBase = srv.URL
	_, _, _, err := c.CreateEvent(context.Background(), "host", calendar.CreateEventParams{OrganizerEmail: "founder@example.test", Guests: []string{"optional@example.test"}, RequiredGuests: []string{"colleague@example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, a := range body.Attendees {
		roles[a.EmailAddress.Address] = a.Type
	}
	if len(body.Attendees) != 3 || len(roles) != 3 || roles["founder@example.test"] != "required" || roles["colleague@example.test"] != "required" || roles["optional@example.test"] != "optional" {
		t.Fatalf("wrong invitation roles: %+v", body.Attendees)
	}
}
