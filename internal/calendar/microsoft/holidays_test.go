package microsoft

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/calendar"
)

func TestHolidayMicrosoftFreeEntriesDatesPaginationAndSelection(t *testing.T) {
	c := newTestClient(t)
	connect(t, c, "u1")
	_, err := c.db.Exec(`INSERT INTO connection_calendars(id,user_id,provider,account_email,calendar_id,name,check_conflicts,is_destination,is_holiday) VALUES ('h','u1','microsoft','','holidays','Holidays',1,0,1)`)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if r.Method != "GET" || r.URL.Path != "/me/calendars/holidays/calendarView" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Prefer") != `outlook.timezone="UTC"` {
			t.Error("missing UTC normalization")
		}
		if r.URL.Query().Get("page") == "2" {
			fmt.Fprint(w, `{"value":[{"isCancelled":true},{"showAs":"free","originalStartTimeZone":"GMT Standard Time","start":{"dateTime":"2027-03-28T09:00:00","timeZone":"UTC"},"end":{"dateTime":"2027-03-28T10:00:00","timeZone":"UTC"}}]}`)
			return
		}
		fmt.Fprintf(w, `{"value":[{"showAs":"free","isAllDay":true,"originalStartTimeZone":"GMT Standard Time","start":{"dateTime":"2027-03-28T00:00:00","timeZone":"UTC"},"end":{"dateTime":"2027-03-28T23:00:00","timeZone":"UTC"}}],"@odata.nextLink":%q}`, c.apiBase+"/me/calendars/holidays/calendarView?page=2")
	}))
	defer srv.Close()
	c.apiBase = srv.URL
	loc, _ := time.LoadLocation("America/Phoenix")
	ctx := calendar.WithHolidayLocation(context.Background(), loc)
	from := time.Date(2027, 3, 28, 0, 0, 0, 0, loc)
	d, err := c.FreeBusyDetails(ctx, "u1", from, from.AddDate(0, 0, 1))
	if err != nil || len(d.Busy) != 0 || len(d.Holidays) != 2 || calls != 3 {
		t.Fatal(d, calls, err)
	}
	for _, iv := range d.Holidays {
		if !iv.Start.Equal(from) || !iv.End.Equal(from.AddDate(0, 0, 1)) {
			t.Fatal(iv)
		}
	}
	if _, err := c.db.Exec(`UPDATE connection_calendars SET check_conflicts=0`); err != nil {
		t.Fatal(err)
	}
	d, err = c.FreeBusyDetails(ctx, "u1", from, from.AddDate(0, 0, 1))
	if err != nil || len(d.All()) != 0 || calls != 3 {
		t.Fatal(d, calls, err)
	}
	// Clearing holiday classification restores ordinary free/busy behavior.
	if _, err := c.db.Exec(`UPDATE connection_calendars SET check_conflicts=1,is_holiday=0`); err != nil {
		t.Fatal(err)
	}
	d, err = c.FreeBusyDetails(ctx, "u1", from, from.AddDate(0, 0, 1))
	if err != nil || len(d.All()) != 0 || calls != 5 {
		t.Fatal(d, calls, err)
	}
}

func TestHolidayMicrosoftFailsClosed(t *testing.T) {
	for _, body := range []string{`{}`, `{"value":[{"start":{"dateTime":"bad"}}]}`, `{"value":[{"originalStartTimeZone":"unknown","start":{"dateTime":"2027-01-01T00:00:00"},"end":{"dateTime":"2027-01-02T00:00:00"}}]}`} {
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
