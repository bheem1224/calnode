package slots_test

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/slots"
)

func optimizedGroupRequest(hosts ...slots.HostAvailability) slots.Request {
	return slots.Request{
		Event: slots.EventConfig{DurationMinutes: 30, SlotIntervalMinutes: 30, RoutingMode: "collective", OptimizedSlots: true},
		Hosts: hosts, DateFrom: utcDate(2026, 6, 15), DateTo: utcDate(2026, 6, 15), BookerTZ: time.UTC,
		Now: utcTime(2026, 6, 14, 0, 0, 0),
	}
}

func clockStarts(got []slots.Slot) []string {
	out := make([]string, len(got))
	for i, s := range got {
		out[i] = s.Start.UTC().Format("15:04")
	}
	return out
}

func TestOptimizedCollectiveUsesSharedFreeWindow(t *testing.T) {
	req := optimizedGroupRequest(
		singleHost("a", time.UTC, monRules("09:00", "12:00")),
		singleHost("b", time.UTC, monRules("09:15", "12:00")),
	)
	got, err := slots.Generate(req)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"09:15", "09:45", "10:15", "10:45", "11:15"}
	if !reflect.DeepEqual(clockStarts(got), want) {
		t.Fatalf("shared free time lost: got %v, want %v", clockStarts(got), want)
	}
	for _, s := range got {
		if !reflect.DeepEqual(s.HostIDs, []string{"a", "b"}) {
			t.Fatal("required host omitted", s.HostIDs)
		}
	}
	// A primary-host reorder cannot change the common free time.
	req.Hosts[0], req.Hosts[1] = req.Hosts[1], req.Hosts[0]
	reordered, err := slots.Generate(req)
	if err != nil || !reflect.DeepEqual(clockStarts(reordered), want) {
		t.Fatal("host order changed shared availability", err, clockStarts(reordered))
	}
}

func TestOptimizedCollectiveBusyBufferAndTimezone(t *testing.T) {
	req := optimizedGroupRequest(
		singleHost("a", time.UTC, monRules("09:00", "12:00"), busyUTC(9, 0, 10, 0, utcDate(2026, 6, 15))),
		singleHost("b", mustLoc(t, "Asia/Kathmandu"), monRules("15:45", "17:45")),
	)
	req.Event.BufferBeforeMinutes, req.Event.BufferAfterMinutes = 15, 15
	got, err := slots.Generate(req)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(clockStarts(got), []string{"10:15", "10:45", "11:15"}) {
		t.Fatal("buffered shared window incorrect", clockStarts(got))
	}
}

func TestOptimizedRoundRobinRequiredHostUsesActualFreeWindow(t *testing.T) {
	a := singleHost("fixed", time.UTC, monRules("09:00", "11:00"))
	a.Role = "required"
	b := singleHost("rotation", time.UTC, monRules("09:15", "10:45"))
	b.Role = "rotation"
	req := optimizedGroupRequest(a, b)
	req.Event.RoutingMode = "round_robin"
	got, err := slots.Generate(req)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(clockStarts(got), []string{"09:15", "09:45", "10:15"}) {
		t.Fatal("round-robin shared time lost", clockStarts(got))
	}
	for _, s := range got {
		if !reflect.DeepEqual(s.HostIDs, []string{"fixed", "rotation"}) {
			t.Fatal("incorrect assignment", s.HostIDs)
		}
	}
}

func TestOptimizedCollectiveKeepsAllFiveRequiredHosts(t *testing.T) {
	var hosts []slots.HostAvailability
	for i, start := range []string{"09:00", "09:05", "09:10", "09:15", "09:20"} {
		hosts = append(hosts, singleHost(string(rune('a'+i)), time.UTC, monRules(start, "12:00")))
	}
	got, err := slots.Generate(optimizedGroupRequest(hosts...))
	if err != nil || len(got) == 0 {
		t.Fatal("five-host shared time lost", err)
	}
	if got[0].Start.UTC().Format("15:04") != "09:20" {
		t.Fatal("not anchored to the actual shared window", got[0])
	}
	for _, s := range got {
		if len(s.HostIDs) != 5 {
			t.Fatal("a required host was dropped", s)
		}
	}
}

func TestOptimizedCollectiveStillBlocksMissingHoursAndGenuineConflicts(t *testing.T) {
	for _, kind := range []string{"missing hours", "different hours", "busy", "day off"} {
		t.Run(kind, func(t *testing.T) {
			a := singleHost("a", time.UTC, monRules("09:00", "12:00"))
			b := singleHost("b", time.UTC, monRules("09:15", "12:00"))
			switch kind {
			case "missing hours":
				b.Rules = nil
			case "different hours":
				b.Rules = monRules("13:00", "17:00")
			case "busy":
				b.Busy = []slots.Interval{busyUTC(9, 0, 12, 0, utcDate(2026, 6, 15))}
			case "day off":
				b.Overrides = []slots.AvailabilityOverride{{Date: utcDate(2026, 6, 15), IsAvailable: false}}
			}
			got, err := slots.Generate(optimizedGroupRequest(a, b))
			if err != nil || len(got) != 0 {
				t.Fatalf("unavailable required host was bypassed: %v %v", got, err)
			}
		})
	}
}

func TestOptimizedRoundRobinCannotSpliceDifferentRotationHosts(t *testing.T) {
	a := singleHost("fixed", time.UTC, monRules("09:00", "10:00"))
	a.Role = "required"
	b := singleHost("first", time.UTC, monRules("09:00", "09:15"))
	b.Role = "rotation"
	c := singleHost("second", time.UTC, monRules("09:15", "09:30"))
	c.Role = "rotation"
	req := optimizedGroupRequest(a, b, c)
	req.Event.RoutingMode = "round_robin"
	got, err := slots.Generate(req)
	if err != nil || len(got) != 0 {
		t.Fatal("two partial rotation windows became one meeting", got, err)
	}
}

func TestOptimizedRoundRobinPriorityUsesActualAvailability(t *testing.T) {
	a := singleHost("fixed", time.UTC, monRules("09:00", "11:00"))
	a.Role = "required"
	b := singleHost("preferred", time.UTC, monRules("09:00", "11:00"))
	b.Role = "rotation"
	c := singleHost("second", time.UTC, monRules("09:15", "11:00"))
	c.Role = "rotation"
	req := optimizedGroupRequest(a, b, c)
	req.Event.RoutingMode = "round_robin"
	got, err := slots.Generate(req)
	if err != nil || len(got) == 0 {
		t.Fatal(err)
	}
	seenOffset := false
	for _, s := range got {
		if !reflect.DeepEqual(s.HostIDs, []string{"fixed", "preferred"}) {
			t.Fatal("priority ignored a free preferred host", s)
		}
		if s.Start.UTC().Format("15:04") == "09:15" {
			seenOffset = true
		}
	}
	if !seenOffset {
		t.Fatal("rotation-supplied optimized start was lost")
	}
}

func TestOptimizedCollectiveOverlappingLocalDates(t *testing.T) {
	a := singleHost("nepal", mustLoc(t, "Asia/Kathmandu"), monRules("00:00", "02:00"))
	b := singleHost("new-york", mustLoc(t, "America/New_York"), []slots.AvailabilityRule{{DayOfWeek: time.Sunday, StartTime: "14:00", EndTime: "17:00"}})
	req := optimizedGroupRequest(a, b)
	req.DateFrom = utcDate(2026, 6, 14)
	req.Now = utcTime(2026, 6, 13, 0, 0, 0)
	got, err := slots.Generate(req)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(clockStarts(got), []string{"18:15", "18:45", "19:15", "19:45"}) {
		t.Fatal("shared window on different local dates lost", clockStarts(got))
	}
}

func TestOptimizedCollectiveNoticeAndFutureLimits(t *testing.T) {
	req := optimizedGroupRequest(singleHost("a", time.UTC, monRules("09:00", "12:00")), singleHost("b", time.UTC, monRules("09:15", "12:00")))
	req.Now = utcTime(2026, 6, 15, 9, 0, 0)
	req.Event.MinNoticeMinutes = 60
	got, err := slots.GenerateDetailed(req, slots.Extras{NoticeGap: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(clockStarts(got.Free), []string{"10:15", "10:45", "11:15"}) {
		t.Fatal("minimum notice not applied", clockStarts(got.Free))
	}
	if !reflect.DeepEqual(clockStarts(got.NoticeGap), []string{"09:15", "09:45"}) {
		t.Fatal("notice explanation lost", clockStarts(got.NoticeGap))
	}
	req.Now = utcTime(2026, 6, 14, 9, 0, 0)
	req.Event.MaxFutureDays = 1
	limited, err := slots.Generate(req)
	if err != nil || len(limited) != 0 {
		t.Fatal("future limit ignored", limited, err)
	}
}

func TestOptimizedFixKeepsSingleHostAndUnoptimizedBehavior(t *testing.T) {
	a := singleHost("a", time.UTC, monRules("09:00", "12:00"))
	b := singleHost("b", time.UTC, monRules("09:15", "12:00"))
	req := optimizedGroupRequest(b)
	got, err := slots.Generate(req)
	if err != nil || len(got) == 0 || got[0].Start.UTC().Format("15:04") != "09:15" {
		t.Fatal("single-host optimization changed", got, err)
	}
	req = optimizedGroupRequest(a, b)
	req.Event.OptimizedSlots = false
	got, err = slots.Generate(req)
	if err != nil || !reflect.DeepEqual(clockStarts(got), []string{"09:30", "10:00", "10:30", "11:00", "11:30"}) {
		t.Fatal("unoptimized grid changed", clockStarts(got), err)
	}
}

func TestCollectiveDeclaredLeaveDoesNotGateOtherHosts(t *testing.T) {
	for _, optimized := range []bool{false, true} {
		t.Run(fmt.Sprint(optimized), func(t *testing.T) {
			organizer := singleHost("organizer", time.UTC, monRules("09:00", "11:00"))
			away := singleHost("away", time.UTC, nil, busyUTC(0, 0, 23, 59, utcDate(2026, 6, 15)))
			away.Away = []slots.Interval{{Start: utcDate(2026, 6, 15), End: utcDate(2026, 6, 16)}}
			req := optimizedGroupRequest(organizer, away)
			req.Event.OptimizedSlots = optimized
			got, err := slots.Generate(req)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 4 {
				t.Fatalf("declared leave hid slots: %v", clockStarts(got))
			}
			for _, s := range got {
				if !reflect.DeepEqual(s.HostIDs, []string{"organizer"}) {
					t.Fatal("away host still invited", s.HostIDs)
				}
			}
			// Ordinary busy time still blocks a required colleague; leave is explicit.
			req.Hosts[1].Away = nil
			req.Hosts[1].Rules = monRules("09:00", "11:00")
			got, err = slots.Generate(req)
			if err != nil || len(got) != 0 {
				t.Fatal("required busy colleague ignored", err, got)
			}
		})
	}
}
