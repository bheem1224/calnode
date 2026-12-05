package gcal

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/calendar"
)

func TestHolidayGoogleTransparentEntriesBypassFreeBusy(t *testing.T) {
	c := newTestClient(t)
	saveAndConnectClient(t, c, "u1", "primary", "token")
	_, err := c.db.Exec(`INSERT INTO connection_calendars(id,user_id,provider,account_email,calendar_id,name,check_conflicts,is_destination,is_holiday) VALUES ('h','u1','google','','holidays','Holidays',1,0,1),('p','u1','google','','primary','Calendar',1,1,0)`)
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	busyReads := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/freeBusy" {
			busyReads++
			body, _ := io.ReadAll(r.Body)
			if string(body) == "" || !strings.Contains(string(body), "primary") || strings.Contains(string(body), "holidays") {
				t.Errorf("holiday sent to freeBusy: %s", body)
			}
			fmt.Fprint(w, `{"calendars":{"primary":{"busy":[]}}}`)
			return
		}
		reads++
		if reads == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if r.Method != "GET" || r.URL.Path != "/calendars/holidays/events" || r.URL.Query().Get("singleEvents") != "true" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		if r.URL.Query().Get("pageToken") == "next" {
			fmt.Fprint(w, `{"kind":"calendar#events","timeZone":"Europe/London","items":[{"status":"cancelled"},{"transparency":"transparent","start":{"dateTime":"2027-03-28T10:00:00+01:00","timeZone":"Europe/London"},"end":{"dateTime":"2027-03-28T11:00:00+01:00","timeZone":"Europe/London"}}]}`)
			return
		}
		fmt.Fprint(w, `{"kind":"calendar#events","nextPageToken":"next","items":[{"transparency":"transparent","start":{"date":"2027-03-28"},"end":{"date":"2027-03-29"}}]}`)
	}))
	defer srv.Close()
	c.apiBase = srv.URL
	loc, _ := time.LoadLocation("America/Phoenix")
	from := time.Date(2027, 3, 28, 0, 0, 0, 0, loc)
	ctx := calendar.WithHolidayLocation(context.Background(), loc)
	d, err := c.FreeBusyDetails(ctx, "u1", from, from.AddDate(0, 0, 1))
	if err != nil || len(d.Busy) != 0 || len(d.Holidays) != 2 || reads != 3 || busyReads != 1 {
		t.Fatal(d, reads, busyReads, err)
	}
	for _, iv := range d.Holidays {
		if !iv.Start.Equal(from) || !iv.End.Equal(from.AddDate(0, 0, 1)) {
			t.Fatal(iv)
		}
	}
	if _, err := c.db.Exec(`UPDATE connection_calendars SET check_conflicts=0 WHERE is_holiday=1`); err != nil {
		t.Fatal(err)
	}
	d, err = c.FreeBusyDetails(ctx, "u1", from, from.AddDate(0, 0, 1))
	if err != nil || len(d.Holidays) != 0 || reads != 3 {
		t.Fatal(d, err)
	}
}

func TestHolidayGoogleFailsClosed(t *testing.T) {
	for _, body := range []string{`{}`, `{"kind":"calendar#events","items":[{"start":{"date":"bad"},"end":{"date":"2027-01-02"}}]}`, `{"kind":"calendar#events","timeZone":"unknown","items":[{"start":{"dateTime":"2027-01-01T00:00:00Z"},"end":{"dateTime":"2027-01-02T00:00:00Z"}}]}`} {
		t.Run(body, func(t *testing.T) {
			c := newTestClient(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
			defer srv.Close()
			c.apiBase = srv.URL
			_, err := c.holidayEvents(context.Background(), srv.Client(), "h", time.Now(), time.Now().AddDate(0, 0, 1), time.UTC)
			if err == nil {
				t.Fatal("unreadable holiday feed treated as free")
			}
		})
	}
}
