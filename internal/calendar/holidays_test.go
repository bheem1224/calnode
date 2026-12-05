package calendar

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/slots"
)

func TestHolidayCivilDates(t *testing.T) {
	for _, tc := range []struct {
		zone, start, end string
		hours            int
	}{
		{"America/New_York", "2027-03-14", "2027-03-15", 23},
		{"America/New_York", "2027-11-07", "2027-11-08", 25},
		{"America/Phoenix", "2027-03-14", "2027-03-15", 24},
		{"Europe/London", "2027-03-28", "2027-03-29", 23},
		{"Europe/London", "2027-10-31", "2027-11-01", 25},
		{"Asia/Kolkata", "2027-01-26", "2027-01-28", 48},
	} {
		t.Run(tc.zone+tc.start, func(t *testing.T) {
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			iv, err := HolidayDates(tc.start, tc.end, loc)
			if err != nil || iv.Start.In(loc).Hour() != 0 || iv.End.Sub(iv.Start) != time.Duration(tc.hours)*time.Hour {
				t.Fatal(iv, err)
			}
		})
	}
	loc, _ := time.LoadLocation("Pacific/Auckland")
	start := time.Date(2027, 1, 1, 12, 0, 0, 0, loc)
	iv, err := HolidayTimes(start, start.Add(12*time.Hour), loc, time.UTC)
	if err != nil || iv.Start.Format(time.DateOnly) != "2027-01-01" || iv.End.Format(time.DateOnly) != "2027-01-02" {
		t.Fatal(iv, err)
	}
	if _, err := HolidayDates("bad", "2027-01-01", loc); err == nil {
		t.Fatal("accepted invalid holiday")
	}
	if _, err := ProviderLocation("GMT Standard Time"); err != nil {
		t.Fatal(err)
	}
	if _, err := ProviderLocation("made-up-zone"); err == nil {
		t.Fatal("accepted unknown timezone")
	}
}

type holidayTestProvider struct {
	Provider
	d BusyDetails
}

func (*holidayTestProvider) Name() string { return "google" }
func (p *holidayTestProvider) FreeBusyDetails(context.Context, string, time.Time, time.Time) (BusyDetails, error) {
	return p.d, nil
}
func (p *holidayTestProvider) ListCalendars(context.Context, string, string) ([]CalendarInfo, error) {
	return []CalendarInfo{{ID: "holiday", Name: "Renamed feed"}}, nil
}

func TestHolidayOwnEventsCannotReopenClosure(t *testing.T) {
	start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	own := slots.Interval{Start: start.Add(10 * time.Hour), End: start.Add(11 * time.Hour)}
	day := slots.Interval{Start: start, End: start.AddDate(0, 0, 1)}
	s := NewService(nil)
	s.Register(&holidayTestProvider{d: BusyDetails{Busy: []slots.Interval{own}, Holidays: []slots.Interval{day}}})
	busy, err := s.FreeBusy(WithBusyExclusions(context.Background(), []slots.Interval{own}), "u", start, day.End)
	if err != nil || len(busy) != 1 || busy[0] != day {
		t.Fatal(busy, err)
	}
}

func TestHolidaySelectionPersistenceIsolationAndLegacyUpdate(t *testing.T) {
	db := newTestDB(t)
	s := NewService(db)
	s.Register(&holidayTestProvider{})
	seedConn(t, db, "a", "u1", "google", "a@example.test", 1, 1)
	seedConn(t, db, "b", "u1", "google", "b@example.test", 1, 0)
	yes := true
	no := false
	selection := []CalendarSelection{{CalendarInfo: CalendarInfo{ID: "holiday", Name: "Original feed"}, CheckConflicts: true, IsHoliday: &yes}}
	ctx := context.Background()
	if err := s.SetAccountCalendars(ctx, "u1", "google", "a@example.test", selection); err != nil {
		t.Fatal(err)
	}
	refreshToken(t, db, "u1", "google", "a@example.test", "refreshed")
	selection[0].IsHoliday = nil // old clients only know the original conflict toggle
	selection[0].CheckConflicts = false
	if err := s.SetAccountCalendars(ctx, "u1", "google", "a@example.test", selection); err != nil {
		t.Fatal(err)
	}
	cals, err := s.AccountCalendars(ctx, "u1", "google", "a@example.test")
	if err != nil || len(cals) != 1 || cals[0].IsHoliday == nil || !*cals[0].IsHoliday || cals[0].CheckConflicts || cals[0].Name != "Renamed feed" {
		t.Fatal(cals, err)
	}
	ids, err := ConflictCalendars(ctx, db, "google", "u1", "a@example.test", "primary")
	if err != nil || len(ids) != 0 {
		t.Fatal(ids, err)
	}
	ids, err = ConflictCalendars(ctx, db, "google", "u1", "b@example.test", "primary")
	if err != nil || len(ids) != 1 || ids[0].Holiday {
		t.Fatal(ids, err)
	}
	selection[0].CheckConflicts = true
	if err := s.SetAccountCalendars(ctx, "u1", "google", "a@example.test", selection); err != nil {
		t.Fatal(err)
	}
	ids, err = ConflictCalendars(ctx, db, "google", "u1", "a@example.test", "primary")
	if err != nil || len(ids) != 1 || !ids[0].Holiday {
		t.Fatal(ids, err)
	}
	selection[0].IsDestination = true
	if err := s.SetAccountCalendars(ctx, "u1", "google", "a@example.test", selection); !errors.Is(err, ErrInvalidCalendarSelection) {
		t.Fatal(err)
	}
	selection[0].IsDestination = false
	selection[0].IsHoliday = &no
	if err := s.SetAccountCalendars(ctx, "u1", "google", "a@example.test", selection); err != nil {
		t.Fatal(err)
	}
	ids, err = ConflictCalendars(ctx, db, "google", "u1", "a@example.test", "primary")
	if err != nil || len(ids) != 1 || ids[0].Holiday {
		t.Fatal(ids, err)
	}
}

func TestHolidayChecksDoNotCoalesceDifferentTimezonesOrExclusions(t *testing.T) {
	for _, different := range []string{"timezone", "exclusions"} {
		t.Run(different, func(t *testing.T) {
			p := &reliabilityProvider{recordProvider: recordProvider{name: "google"}, started: make(chan struct{}, 2), release: make(chan struct{})}
			s := NewService(nil)
			s.Register(p)
			start := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
			ctx1 := WithHolidayLocation(context.Background(), time.UTC)
			ctx2 := ctx1
			if different == "timezone" {
				loc, _ := time.LoadLocation("America/Phoenix")
				ctx2 = WithHolidayLocation(ctx1, loc)
			} else {
				ctx2 = WithBusyExclusions(ctx1, []slots.Interval{{Start: start, End: start.Add(time.Hour)}})
			}
			var wg sync.WaitGroup
			defer func() { close(p.release); wg.Wait() }()
			for _, ctx := range []context.Context{ctx1, ctx2} {
				wg.Add(1)
				go func() { defer wg.Done(); _, _ = s.FreeBusy(ctx, "u", start, start.AddDate(0, 0, 1)) }()
			}
			for range 2 {
				select {
				case <-p.started:
				case <-time.After(time.Second):
					t.Fatal("different holiday contexts incorrectly shared one availability computation")
				}
			}
		})
	}
}

func TestHolidayWindowsTimezoneCatalogLoads(t *testing.T) {
	for name := range windowsZones {
		if _, err := ProviderLocation(name); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
