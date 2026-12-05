package slots

import (
	"testing"
	"time"
)

// Verify the server's IANA rules independently of browser ICU, including the
// weeks where US/UK daylight-saving schedules differ and non-hour offsets.
func TestParseWallClock_globalRegions(t *testing.T) {
	for _, tc := range []struct{ zone, day, want string }{
		{"America/Phoenix", "2027-01-15", "2027-01-15T16:00:00Z"},
		{"America/Phoenix", "2027-07-15", "2027-07-15T16:00:00Z"},
		{"America/Denver", "2027-01-15", "2027-01-15T16:00:00Z"},
		{"America/Denver", "2027-07-15", "2027-07-15T15:00:00Z"},
		{"America/New_York", "2027-03-20", "2027-03-20T13:00:00Z"},
		{"Europe/London", "2027-03-20", "2027-03-20T09:00:00Z"},
		{"America/New_York", "2027-10-31", "2027-10-31T13:00:00Z"},
		{"Europe/London", "2027-10-31", "2027-10-31T09:00:00Z"},
		{"Europe/London", "2027-07-15", "2027-07-15T08:00:00Z"},
		{"Australia/Sydney", "2027-01-15", "2027-01-14T22:00:00Z"},
		{"Australia/Sydney", "2027-07-15", "2027-07-14T23:00:00Z"},
		{"Asia/Kolkata", "2027-07-15", "2027-07-15T03:30:00Z"},
		{"Asia/Kathmandu", "2027-07-15", "2027-07-15T03:15:00Z"},
	} {
		t.Run(tc.zone+"/"+tc.day, func(t *testing.T) {
			day, err := time.Parse("2006-01-02", tc.day)
			if err != nil {
				t.Fatal(err)
			}
			got, err := parseWallClock(mustLoc(t, tc.zone), day, "09:00")
			if err != nil || got.Format(time.RFC3339) != tc.want {
				t.Fatalf("09:00 local = %v (%v); want %s", got, err, tc.want)
			}
		})
	}
}
