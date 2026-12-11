package gcal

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
	saveDestinationConnection(t, c, "host", "primary")
	var mu sync.Mutex
	reads, patches, accepted := 0, 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "GET":
			reads++
			if reads <= 2 {
				_, _ = w.Write([]byte(`{"etag":"v1","attendees":[{"email":"founder@example.test","responseStatus":"accepted"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"etag":"v2","attendees":[{"email":"founder@example.test","responseStatus":"accepted"},{"email":"optional@example.test","optional":true}]}`))
			}
		case "PATCH":
			patches++
			if r.Header.Get("If-Match") != "v1" {
				t.Error("missing concurrency precondition")
			}
			var body struct {
				Attendees []struct {
					Email          string
					Optional       bool
					ResponseStatus string
				}
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if len(body.Attendees) != 2 || body.Attendees[0].ResponseStatus != "accepted" || !body.Attendees[1].Optional {
				t.Errorf("roles or RSVP lost: %+v", body)
			}
			if r.URL.Query().Get("sendUpdates") != "all" {
				t.Error("missing invitation update policy")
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
	saveDestinationConnection(t, c, "host", "primary")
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
	saveDestinationConnection(t, c, "host", "primary")
	srv, body := mockCreateEventServer(t, "shared-event", http.StatusOK)
	c.apiBase = srv.URL
	_, _, _, err := c.CreateEvent(context.Background(), "host", calendar.CreateEventParams{OrganizerEmail: "founder@example.test", Guests: []string{"optional@example.test"}, RequiredGuests: []string{"colleague@example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]bool{}
	for _, a := range body.Attendees {
		roles[a.Email] = a.Optional
	}
	if len(body.Attendees) != 3 || len(roles) != 3 || roles["founder@example.test"] || roles["colleague@example.test"] || !roles["optional@example.test"] {
		t.Fatalf("wrong invitation roles: %+v", body.Attendees)
	}
}
