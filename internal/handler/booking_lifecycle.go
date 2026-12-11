package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/calnode/calnode/internal/booking"
	"github.com/calnode/calnode/internal/mailer"
	"github.com/calnode/calnode/internal/providerhttp"
)

func (h *Handler) sharedCalendarBooking(ctx context.Context, id string) bool {
	var layout string
	return h.db.QueryRowContext(ctx, `SELECT calendar_layout FROM bookings WHERE id=?`, id).Scan(&layout) == nil && layout == "shared"
}
func (h *Handler) sendBookingNotice(ctx context.Context, b *booking.Booking, kind string, send func() error) error {
	current, err := h.bookingSvc.Get(ctx, b.ID)
	if err != nil {
		return err
	}
	if b.Status != "" && current.Status != b.Status {
		return nil
	}
	if !current.UpdatedAt.Equal(b.UpdatedAt) {
		return fmt.Errorf("booking changed before notification; retry latest version")
	}
	key := b.ID + ":" + b.UpdatedAt.UTC().Format(time.RFC3339Nano) + ":" + kind
	// Confirmation is one logical delivery even if a later reschedule changes
	// updated_at before the confirmation worker recovers.
	if strings.HasPrefix(kind, "confirmation/") {
		key = b.ID + ":" + kind
	}
	return mailer.SendBookingOnce(ctx, h.db, b.ID, key, send)
}

// The transaction's trigger queues these effects before acknowledging a change.
// A late goroutine or recovered old job cannot send an obsolete version.
func (h *Handler) JobBookingChanged(ctx context.Context, raw string) error {
	var p struct {
		BookingID     string `json:"booking_id"`
		Revision      string `json:"revision"`
		PreviousStart string `json:"previous_start"`
		PreviousEnd   string `json:"previous_end"`
	}
	if json.Unmarshal([]byte(raw), &p) != nil || p.BookingID == "" {
		return fmt.Errorf("invalid booking change")
	}
	return providerhttp.Serialize(ctx, providerhttp.Key("booking-effects", p.BookingID), func() error {
		b, err := h.bookingSvc.Get(ctx, p.BookingID)
		if err == booking.ErrNotFound {
			return nil
		}
		if err != nil {
			return err
		}
		revision, e := time.Parse(time.RFC3339Nano, p.Revision)
		if e != nil {
			return e
		}
		if !b.UpdatedAt.Equal(revision) {
			return nil
		}
		// An expired unpaid hold never had invitations to cancel. Preserve
		// checkout's existing silent-release behavior; cleanup is independently durable.
		if b.Status == "cancelled" && b.PaymentStatus == "pending" {
			return nil
		}
		if b.Status == "cancelled" {
			if err := h.cancelSideEffects(*b); err != nil {
				return err
			}
		} else {
			before, _ := time.Parse(time.RFC3339Nano, p.PreviousStart)
			end, _ := time.Parse(time.RFC3339Nano, p.PreviousEnd)
			if err := h.applyRescheduleSideEffects(*b, b.EventTypeID, before, end); err != nil {
				return err
			}
		}
		var unresolved int
		if err = h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM booking_notifications WHERE booking_id=? AND state<>'sent' AND notification_key LIKE ?`, b.ID, b.ID+":"+b.UpdatedAt.UTC().Format(time.RFC3339Nano)+":%").Scan(&unresolved); err != nil {
			return err
		}
		var calendarPending int
		if err = h.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM booking_hosts WHERE booking_id=? AND (needs_sync=1 OR calendar_error<>'') AND EXISTS(SELECT 1 FROM bookings b WHERE b.id=booking_hosts.booking_id AND b.status='confirmed')`, b.ID).Scan(&calendarPending); err != nil {
			return err
		}
		if calendarPending > 0 {
			return fmt.Errorf("calendar update retained for recovery")
		}
		if unresolved > 0 {
			return fmt.Errorf("booking notification delivery requires review")
		}
		return nil
	})
}
func (h *Handler) rescheduleSideEffects(b booking.Booking, event string, previousStart, previousEnd time.Time, _ ...string) {
	raw, _ := json.Marshal(map[string]string{"booking_id": b.ID, "revision": b.UpdatedAt.UTC().Format(time.RFC3339Nano), "previous_start": previousStart.UTC().Format(time.RFC3339Nano), "previous_end": previousEnd.UTC().Format(time.RFC3339Nano)})
	if err := h.JobBookingChanged(context.Background(), string(raw)); err != nil {
		h.logger.Error("booking change retained for recovery", "booking_id", b.ID, "error", err)
	}
}
