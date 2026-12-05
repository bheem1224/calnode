package booking_test

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/calnode/calnode/internal/booking"
)

func rescheduleFixture(t *testing.T) (*sql.DB, *booking.Service, *booking.Booking) {
	t.Helper()
	database := newTestDB(t)
	host := seedHost(t, database)
	svc := booking.New(database)
	b, err := svc.Create(context.Background(), booking.CreateParams{
		EventTypeID: seedEventType(t, database, host), HostIDs: []string{host},
		StartAt: slot(9, 0), EndAt: slot(9, 30), Organizer: booking.Attendee{Name: "Test", Email: "test@example.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return database, svc, b
}

func TestRescheduleLimit_countsOnlySuccessfulAttendeeMoves(t *testing.T) {
	database, svc, b := rescheduleFixture(t)
	ctx := context.Background()
	for count := 1; count <= 2; count++ {
		start := slot(9+count, 0)
		updated, changed, err := svc.RescheduleAttendeeWithChange(ctx, b.ID, start, start.Add(30*time.Minute))
		if err != nil || !changed || updated.AttendeeRescheduleCount != count {
			t.Fatalf("move %d: changed=%v booking=%+v err=%v", count, changed, updated, err)
		}
		// A successful retry is a no-op even when the last quota slot was consumed.
		retry, changed, err := svc.RescheduleAttendeeWithChange(ctx, b.ID, start, start.Add(30*time.Minute))
		if err != nil || changed || retry.AttendeeRescheduleCount != count {
			t.Fatalf("retry %d changed=%v err=%v", count, changed, err)
		}
	}
	if _, _, err := svc.RescheduleAttendeeWithChange(ctx, b.ID, slot(12, 0), slot(12, 30)); !errors.Is(err, booking.ErrRescheduleLimitReached) {
		t.Fatalf("third move: %v", err)
	}
	got, err := svc.Get(ctx, b.ID)
	if err != nil || got.AttendeeRescheduleCount != 2 || !got.StartAt.Equal(slot(11, 0)) {
		t.Fatalf("failed move mutated booking: %+v %v", got, err)
	}
	// Authorized host override neither spends nor resets the attendee allowance.
	got, changed, err := svc.RescheduleWithChange(ctx, b.ID, slot(13, 0), slot(13, 30))
	if err != nil || !changed || got.AttendeeRescheduleCount != 2 {
		t.Fatalf("host override: %+v %v", got, err)
	}
	if _, _, err := svc.RescheduleAttendeeWithChange(ctx, b.ID, slot(14, 0), slot(14, 30)); !errors.Is(err, booking.ErrRescheduleLimitReached) {
		t.Fatal(err)
	}
	// Zero is an explicit unlimited policy, not an omitted/default value.
	if _, err := database.Exec(`UPDATE event_types SET max_reschedules=0 WHERE id=?`, b.EventTypeID); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := svc.RescheduleAttendeeWithChange(ctx, b.ID, slot(14, 0), slot(14, 30)); err != nil || !changed {
		t.Fatalf("unlimited: %v", err)
	}
}

func TestRescheduleLimit_failedSlotAndDisabledPolicyDoNotConsumeQuota(t *testing.T) {
	database, svc, b := rescheduleFixture(t)
	ctx := context.Background()
	_, err := svc.Create(ctx, booking.CreateParams{EventTypeID: b.EventTypeID, HostIDs: []string{b.HostID}, StartAt: slot(10, 0), EndAt: slot(10, 30), Organizer: booking.Attendee{Name: "Other", Email: "other@example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = svc.RescheduleAttendeeWithChange(ctx, b.ID, slot(10, 0), slot(10, 30)); !errors.Is(err, booking.ErrDoubleBooked) {
		t.Fatal(err)
	}
	if _, err = database.Exec(`UPDATE event_types SET disable_reschedule=1 WHERE id=?`, b.EventTypeID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = svc.RescheduleAttendeeWithChange(ctx, b.ID, slot(11, 0), slot(11, 30)); !errors.Is(err, booking.ErrRescheduleDisabled) {
		t.Fatal(err)
	}
	got, err := svc.Get(ctx, b.ID)
	if err != nil || got.AttendeeRescheduleCount != 0 || !got.StartAt.Equal(b.StartAt) {
		t.Fatalf("failed move changed booking: %+v %v", got, err)
	}
}

func TestRescheduleLimit_concurrentLastMoveAndIdenticalRetry(t *testing.T) {
	for _, same := range []bool{false, true} {
		t.Run(map[bool]string{false: "different times", true: "identical retries"}[same], func(t *testing.T) {
			database, svc, b := rescheduleFixture(t)
			if _, err := database.Exec(`UPDATE event_types SET max_reschedules=1 WHERE id=?`, b.EventTypeID); err != nil {
				t.Fatal(err)
			}
			var wait sync.WaitGroup
			type result struct {
				changed bool
				err     error
			}
			results := make(chan result, 8)
			for i := 0; i < 8; i++ {
				wait.Add(1)
				go func(i int) {
					defer wait.Done()
					hour := 10 + i
					if same {
						hour = 10
					}
					_, changed, err := svc.RescheduleAttendeeWithChange(context.Background(), b.ID, slot(hour, 0), slot(hour, 30))
					results <- result{changed, err}
				}(i)
			}
			wait.Wait()
			close(results)
			changes := 0
			for result := range results {
				if result.changed {
					changes++
				}
				if result.err != nil && (same || !errors.Is(result.err, booking.ErrRescheduleLimitReached)) {
					t.Fatal(result.err)
				}
			}
			got, err := svc.Get(context.Background(), b.ID)
			if changes != 1 || err != nil || got.AttendeeRescheduleCount != 1 {
				t.Fatalf("changes=%d booking=%+v err=%v", changes, got, err)
			}
		})
	}
}
