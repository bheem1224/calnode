package worker

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/calnode/calnode/internal/abuse"
	"github.com/calnode/calnode/internal/branding"
	"github.com/calnode/calnode/internal/i18n"
	"github.com/calnode/calnode/internal/mailer"
	"github.com/calnode/calnode/internal/netutil"
	"github.com/calnode/calnode/internal/webhook"
)

// webhookDeliveryRetention is how long a finished webhook delivery is kept before the
// purge sweeps it. Long enough to still be useful when someone investigates a failure
// days later, short enough that the table cannot grow without bound. The deliveries UI
// only ever shows the 50 most recent, so this is not what limits what anyone can see.
const webhookDeliveryRetention = 30 * 24 * time.Hour

// Worker polls the jobs table and processes pending jobs (webhooks, reminders).
type Worker struct {
	db         *sql.DB
	svc        *webhook.Service
	mailer     mailer.Mailer
	logger     *slog.Logger
	httpClient *http.Client
	publicURL  string                                         // booker-facing base URL for outbound email links/assets
	handlers   map[string]func(context.Context, string) error // custom job types (e.g. notetaker)
	done       chan struct{}
}

// RegisterHandler registers a processor for a custom job type whose logic lives outside this
// package (e.g. the notetaker jobs in the handler package, which need LLM/S3/encKey). Call before
// Run; processJob falls back to these for any type it doesn't handle natively.
func (w *Worker) RegisterHandler(typ string, fn func(context.Context, string) error) {
	w.handlers[typ] = fn
}

// WithHTTPClient overrides the default SSRF-safe HTTP client. Intended for testing only.
func WithHTTPClient(c *http.Client) func(*Worker) {
	return func(w *Worker) { w.httpClient = c }
}

// WithMailer configures the mailer used to send reminder emails.
func WithMailer(m mailer.Mailer) func(*Worker) {
	return func(w *Worker) { w.mailer = m }
}

// WithPublicURL sets the booker-facing base URL used to turn stored relative
// branding asset paths into absolute URLs in outbound email. Callers pass the
// same value handler.publicURL() resolves (PUBLIC_BASE_URL, falling back to the
// identity base URL).
func WithPublicURL(url string) func(*Worker) {
	return func(w *Worker) { w.publicURL = url }
}

func New(db *sql.DB, svc *webhook.Service, logger *slog.Logger, opts ...func(*Worker)) *Worker {
	w := &Worker{
		db:       db,
		svc:      svc,
		mailer:   &mailer.Noop{},
		logger:   logger,
		handlers: map[string]func(context.Context, string) error{},
		httpClient: &http.Client{
			Timeout:       10 * time.Second,
			Transport:     netutil.SafeTransport(logger, "worker: webhook SSRF block"),
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
		},
		done: make(chan struct{}),
	}
	for _, o := range opts {
		o(w)
	}
	return w
}

// Run polls for pending jobs every 5 seconds until ctx is cancelled.
// When ctx is cancelled the current Poll cycle (if any) runs to completion
// before Run returns, so in-progress jobs are not abandoned mid-delivery.
// Call Wait to block until Run has exited.
func (w *Worker) Run(ctx context.Context) {
	defer close(w.done)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Poll uses a background context so that a shutdown signal does not
			// cancel an in-progress webhook delivery or reminder email mid-flight.
			w.Poll(context.Background())
		}
	}
}

// Wait blocks until Run has returned. It returns immediately if Run was never
// started or has already exited.
func (w *Worker) Wait() {
	<-w.done
}

// Poll processes one batch of pending jobs. Exported for testing.
func (w *Worker) Poll(ctx context.Context) {
	now := time.Now().UTC().Format(time.RFC3339)

	// Purge expired manage tokens and sessions to keep tables small.
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM booking_manage_tokens WHERE expires_at < ?`, now); err != nil {
		w.logger.Error("worker: purge expired tokens", "error", err)
	}
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM sessions WHERE expires_at < ?`, now); err != nil {
		w.logger.Error("worker: purge expired sessions", "error", err)
	}
	// Magic-link tokens are single-use + short-lived; sweep expired/consumed ones.
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM magic_link_tokens WHERE expires_at < ? OR used_at IS NOT NULL`, now); err != nil {
		w.logger.Error("worker: purge magic link tokens", "error", err)
	}
	// Idempotency keys are only useful for the retry window of the original
	// request; purge them 24h after creation so the table stays small.
	idemCutoff := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM idempotency_keys WHERE created_at < ?`, idemCutoff); err != nil {
		w.logger.Error("worker: purge idempotency keys", "error", err)
	}
	// Expired MCP OAuth authorization codes are single-use and short-lived; sweep the
	// abandoned ones so the table doesn't accumulate dead rows.
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM oauth_auth_codes WHERE expires_at < ?`, now); err != nil {
		w.logger.Error("worker: purge oauth auth codes", "error", err)
	}
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM email_verification_codes WHERE expires_at < ?`, now); err != nil {
		w.logger.Error("worker: purge expired email codes", "error", err)
	}

	if tx, err := w.db.BeginTx(ctx, nil); err == nil {
		err = abuse.CleanupOAuthClients(ctx, tx, time.Now())
		if err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM abuse_events WHERE expires_at<=?`, time.Now().UnixMilli())
		}
		if err == nil {
			_, err = tx.ExecContext(ctx, `DELETE FROM login_backoff WHERE expires_at<=?`, time.Now().UnixMilli())
		}
		if err == nil {
			err = tx.Commit()
		}
		_ = tx.Rollback()
		if err != nil {
			w.logger.Error("worker: purge abuse counters and unused OAuth clients", "error", err)
		}
	}
	w.sweepBookedSingleUseLinks(ctx)
	w.sweepExpiredSingleUseLinks(ctx, now)
	w.sweepScheduledTimezones(ctx, now)
	w.sweepExpiredOOOEntries(ctx, now)
	// Webhook deliveries are a log: the UI shows the 50 most recent and nothing reads
	// them back for state. Nothing purged them, so on a busy instance they accumulated
	// for its entire life, inside the SQLite file Litestream replicates offsite.
	//
	// Only terminal rows are swept, and only ones with a recorded attempt time. A
	// pending delivery still has a jobs row pointing at it by id, and deleting one out
	// from under its job would turn a deliverable webhook into a permanent failure.
	// Reaching 'success' or 'failed' means the job already ran to completion.
	deliveryCutoff := time.Now().UTC().Add(-webhookDeliveryRetention).Format(time.RFC3339)
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM webhook_deliveries
		 WHERE status IN ('success', 'failed')
		   AND last_attempted_at IS NOT NULL
		   AND last_attempted_at < ?`, deliveryCutoff); err != nil {
		w.logger.Error("worker: purge webhook deliveries", "error", err)
	}
	// Purge terminal jobs older than 30 days. Every booking creates webhook +
	// reminder rows; without this the table (and its Litestream-replicated copy)
	// grows for the life of the instance. finished_at is set on every
	// done/failed transition below, so only completed work is swept.
	jobCutoff := time.Now().UTC().Add(-30 * 24 * time.Hour).Format(time.RFC3339)
	if _, err := w.db.ExecContext(ctx,
		`DELETE FROM jobs WHERE status IN ('done', 'failed') AND finished_at IS NOT NULL AND finished_at < ?`, jobCutoff); err != nil {
		w.logger.Error("worker: purge old jobs", "error", err)
	}
	// Backstop for the Stripe checkout.session.expired webhook: release any payment hold
	// still pending well past the 31-min checkout window, freeing the slot. The webhook
	// normally does this promptly; this catches missed/late deliveries.
	holdCutoff := time.Now().UTC().Add(-45 * time.Minute).Format(time.RFC3339)
	if _, err := w.db.ExecContext(ctx,
		`UPDATE bookings SET status = 'cancelled', cancellation_reason = 'payment not completed'
		 WHERE status = 'confirmed' AND payment_status = 'pending' AND created_at < ?`, holdCutoff); err != nil {
		w.logger.Error("worker: release expired payment holds", "error", err)
	}

	// Reaper: handle running jobs whose lock has expired (process crashed mid-job).
	// Jobs with retries remaining are reset to pending with a 1-minute delay so
	// they do not immediately re-enter this Poll cycle. Jobs that have already
	// exhausted max_attempts are marked failed directly.
	reaperRunAt := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	if _, err := w.db.ExecContext(ctx, `
		UPDATE jobs SET status = 'pending', run_at = ?, last_error = 'recovered after crash'
		WHERE status = 'running' AND locked_until < ? AND attempts < max_attempts`,
		reaperRunAt, now); err != nil {
		w.logger.Error("worker: reaper: reset", "error", err)
	}
	if _, err := w.db.ExecContext(ctx, `
		UPDATE jobs SET status = 'failed', last_error = 'max attempts exceeded after crash', finished_at = ?
		WHERE status = 'running' AND locked_until < ? AND attempts >= max_attempts`, now, now); err != nil {
		w.logger.Error("worker: reaper: fail exhausted", "error", err)
	}

	// Keep the visible delivery log consistent even after a last-attempt process crash.
	if _, err := w.db.ExecContext(ctx, `UPDATE webhook_deliveries SET status='failed',last_error='delivery worker exhausted retries after crash',last_attempted_at=COALESCE(last_attempted_at,?) WHERE status='pending' AND id IN (SELECT json_extract(payload,'$.webhook_delivery_id') FROM jobs WHERE type='webhook.deliver' AND status='failed')`, now); err != nil {
		w.logger.Error("worker: reconcile failed delivery", "error", err)
	}

	rows, err := w.db.QueryContext(ctx, `
		SELECT id, type, payload, attempts, max_attempts, created_at
		FROM jobs
		WHERE status = 'pending' AND run_at <= ?
		ORDER BY run_at ASC, id ASC
		LIMIT 10`, now)
	if err != nil {
		w.logger.Error("worker: poll", "error", err)
		return
	}

	type job struct {
		id, typ, payload, created string
		attempts, maxAttempts     int
	}
	var jobs []job
	for rows.Next() {
		var j job
		if err := rows.Scan(&j.id, &j.typ, &j.payload, &j.attempts, &j.maxAttempts, &j.created); err != nil {
			w.logger.Error("worker: scan job", "error", err)
			continue
		}
		jobs = append(jobs, j)
	}
	rows.Close() // #nosec G104 -- rows already fully consumed above; nothing actionable on close error

	for _, j := range jobs {
		lockedUntil := time.Now().UTC().Add(30 * time.Second).Format(time.RFC3339)
		res, err := w.db.ExecContext(ctx,
			`UPDATE jobs SET status = 'running', attempts = attempts + 1, locked_until = ?
			 WHERE id = ? AND status = 'pending'`,
			lockedUntil, j.id)
		if err != nil {
			w.logger.Error("worker: claim job", "error", err, "job_id", j.id)
			continue
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue // claimed by another worker
		}
		j.attempts++

		var processErr error
		if webhookJob(j.typ) && webhookExpired(j.created, time.Now().UTC()) {
			processErr = fmt.Errorf("webhook retry window expired")
		} else {
			processErr = w.processJob(ctx, j.typ, j.payload)
		}
		if err := processErr; err != nil {
			w.logger.Error("worker: process job", "error", err, "job_id", j.id, "type", j.typ)
			finishedAt := time.Now().UTC().Format(time.RFC3339Nano)
			next, terminal := retryAt(j.typ, j.created, j.attempts, err, time.Now().UTC())
			if j.attempts >= j.maxAttempts || terminal {
				if uerr := w.failJob(ctx, j.id, lockedUntil, j.typ, j.payload, err.Error(), finishedAt); uerr != nil {
					w.logger.Error("worker: mark job failed", "error", uerr, "job_id", j.id)
				}
			} else {
				runAt := next.Format(time.RFC3339)
				if _, uerr := w.db.ExecContext(ctx,
					`UPDATE jobs SET status = 'pending', last_error = ?, run_at = ? WHERE id = ? AND status='running' AND locked_until=?`,
					err.Error(), runAt, j.id, lockedUntil); uerr != nil {
					w.logger.Error("worker: requeue job", "error", uerr, "job_id", j.id)
				}
			}
		} else {
			// Conditional on still-running: if the lock expired mid-job, the reaper
			// may have reset this row to pending and another pass may already own
			// the retry — a stale completion must not overwrite that state.
			res, uerr := w.db.ExecContext(ctx,
				`UPDATE jobs SET status = 'done', finished_at = ? WHERE id = ? AND status = 'running' AND locked_until=?`,
				time.Now().UTC().Format(time.RFC3339Nano), j.id, lockedUntil)
			if uerr != nil {
				w.logger.Error("worker: mark job done", "error", uerr, "job_id", j.id)
			} else if n, _ := res.RowsAffected(); n == 0 {
				w.logger.Error("worker: job left running state mid-process", "job_id", j.id)
			}
		}
	}
}

func backoff(attempt int) time.Duration {
	if attempt == 1 {
		return 60 * time.Second
	}
	return 5 * time.Minute
}

func (w *Worker) processJob(ctx context.Context, typ, payload string) error {
	if fn, ok := w.handlers[typ]; ok {
		return fn(ctx, payload)
	}
	switch typ {
	case "webhook.enqueue":
		var p struct {
			Event    string                 `json:"event"`
			SourceID string                 `json:"source_event_id"`
			Booking  webhook.BookingPayload `json:"booking"`
		}
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return err
		}
		if p.SourceID == "" || p.Booking.ID == "" {
			return fmt.Errorf("invalid webhook outbox event")
		}
		if w.svc == nil {
			return fmt.Errorf("webhook service unavailable")
		}
		return w.svc.EnqueueEvent(ctx, p.Event, p.Booking, p.SourceID)
	case "webhook.deliver":
		return w.deliverWebhook(ctx, payload)
	case "reminder.send":
		return w.sendReminder(ctx, payload)
	default:
		return fmt.Errorf("worker: unknown job type %q", typ)
	}
}

func (w *Worker) sendReminder(ctx context.Context, payload string) error {
	var p struct {
		BookingID     string `json:"booking_id"`
		ExpectedStart string `json:"expected_start"`
	}
	if err := json.Unmarshal([]byte(payload), &p); err != nil {
		return fmt.Errorf("worker: reminder: parse payload: %w", err)
	}

	// One query: join bookings → event_types → users (assigned host).
	// Also load notify_reminder pref and msg_reminder custom note.
	// Skip if booking is deleted or no longer confirmed.
	var d mailer.BookingData
	d.BookingID = p.BookingID
	var startAt, endAt, status string
	var locVal, msgReminder, subjReminder, htmlReminder, replyTo sql.NullString
	var notifyReminder int
	err := w.db.QueryRowContext(ctx, `
		SELECT b.status, b.start_at, b.end_at, b.location_value,
		       et.name, et.slug, et.msg_reminder, et.subj_reminder, et.html_reminder, et.reply_to,
		       u.name, u.email, COALESCE(u.notify_reminder, 1)
		FROM bookings b
		JOIN event_types et ON et.id = b.event_type_id
		JOIN users u ON u.id = b.host_id
		WHERE b.id = ?`, p.BookingID).
		Scan(&status, &startAt, &endAt, &locVal,
			&d.EventTypeName, &d.EventTypeSlug, &msgReminder, &subjReminder, &htmlReminder, &replyTo,
			&d.HostName, &d.HostEmail, &notifyReminder)
	if err == sql.ErrNoRows {
		return nil // booking deleted; skip silently
	}
	if err != nil {
		return fmt.Errorf("worker: reminder: load booking: %w", err)
	}
	if status != "confirmed" {
		return nil // cancelled or otherwise; skip silently
	}
	if notifyReminder == 0 {
		return nil // host has disabled reminder emails
	}

	var parseErr error
	if d.StartAt, parseErr = time.Parse(time.RFC3339Nano, startAt); parseErr != nil {
		return fmt.Errorf("worker: reminder: parse start_at %q: %w", startAt, parseErr)
	}
	if d.EndAt, parseErr = time.Parse(time.RFC3339Nano, endAt); parseErr != nil {
		return fmt.Errorf("worker: reminder: parse end_at %q: %w", endAt, parseErr)
	}
	if !d.StartAt.After(time.Now()) {
		return nil
	}
	if p.ExpectedStart != "" && p.ExpectedStart != d.StartAt.UTC().Format(time.RFC3339Nano) {
		return nil
	}
	if locVal.Valid {
		d.LocationValue = locVal.String
	}
	if msgReminder.Valid {
		d.CustomNote = msgReminder.String
	}
	if subjReminder.Valid {
		d.SubjectOverride = subjReminder.String
	}

	if htmlReminder.Valid {
		d.CustomHTML = htmlReminder.String
	}
	if replyTo.Valid {
		d.ReplyTo = replyTo.String
	}

	// Load organizer attendee.
	var locale string
	orgErr := w.db.QueryRowContext(ctx, `
		SELECT name, email, iana_timezone, locale
		FROM booking_attendees WHERE booking_id = ? AND is_organizer = 1`, p.BookingID).
		Scan(&d.OrganizerName, &d.OrganizerEmail, &d.OrganizerTimezone, &locale)
	if orgErr == sql.ErrNoRows {
		return nil // no organizer attendee (data integrity gap); skip silently
	}
	if orgErr != nil {
		return fmt.Errorf("worker: reminder: load organizer: %w", orgErr)
	}
	d.Locale = i18n.Get(locale)

	// Brand the reminder email with the instance wordmark/logo/banner. Reminders
	// used to read business_name/logo_url straight from server_settings here, which
	// skipped the relative→absolute URL step and never loaded the banner, so mail
	// clients rendered a broken <img src="/branding/logo?..."> (#167). The shared
	// branding package is now the only place that does this.
	branding.Load(ctx, w.db).ApplyTo(&d, w.publicURL)

	if err := mailer.SendBookingOnce(ctx, w.db, p.BookingID, "reminder:"+payload, func() error { return mailer.SendReminder(ctx, w.mailer, d) }); err != nil {
		return fmt.Errorf("worker: reminder: send: %w", err)
	}
	return nil
}

func (w *Worker) deliverWebhook(ctx context.Context, jobPayload string) error {
	var p struct {
		WebhookDeliveryID string `json:"webhook_delivery_id"`
	}
	if err := json.Unmarshal([]byte(jobPayload), &p); err != nil {
		return fmt.Errorf("worker: parse job payload: %w", err)
	}

	var (
		deliveryPayload         string
		event                   string
		webhookURL              string
		secretEnc               string
		webhookID               string
		bookingID               sql.NullString
		resourceID, eventTypeID sql.NullString
	)
	err := w.db.QueryRowContext(ctx, `
		SELECT d.payload, d.event, wh.url, wh.secret_enc,wh.id,d.booking_id,d.resource_id,d.event_type_id
		FROM webhook_deliveries d
		JOIN webhooks wh ON wh.id = d.webhook_id
		WHERE d.id = ?`, p.WebhookDeliveryID).
		Scan(&deliveryPayload, &event, &webhookURL, &secretEnc, &webhookID, &bookingID, &resourceID, &eventTypeID)
	if err == sql.ErrNoRows {
		return nil // delivery or webhook deleted; skip silently
	}
	if err != nil {
		return fmt.Errorf("worker: fetch delivery: %w", err)
	}

	var envelope struct {
		Data struct {
			ID            string          `json:"id"`
			EventTypeID   string          `json:"event_type_id"`
			EventTypeSlug string          `json:"event_type_slug"`
			Answers       json.RawMessage `json:"answers"`
		} `json:"data"`
	}
	_ = json.Unmarshal([]byte(deliveryPayload), &envelope)
	eventID := eventTypeID.String
	if eventID == "" {
		eventID = envelope.Data.EventTypeID
	}
	if eventID == "" {
		eventID = envelope.Data.EventTypeSlug
	}
	linkID := resourceID.String
	if linkID == "" {
		linkID = envelope.Data.ID
	}
	if !w.svc.DeliveryAuthorized(ctx, webhookID, bookingID.String, eventID, event, linkID) || (len(envelope.Data.Answers) > 0 && !w.svc.DeliveryAuthorized(ctx, webhookID, bookingID.String, eventID, "booking.answers")) {
		_, _ = w.db.ExecContext(ctx, `UPDATE webhook_deliveries SET status='failed',last_error='subscription disabled or permissions/scope revoked',last_attempted_at=? WHERE id=?`, time.Now().UTC().Format(time.RFC3339), p.WebhookDeliveryID)
		return nil
	}
	secret, err := w.svc.DecryptSecret(secretEnc)
	if err != nil {
		return fmt.Errorf("worker: decrypt secret: %w", err)
	}

	payloadBytes := []byte(deliveryPayload)
	sig := webhook.Sign(secret, payloadBytes)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL,
		bytes.NewReader(payloadBytes))
	if err != nil {
		return fmt.Errorf("worker: build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Calnode-Signature", sig)
	req.Header.Set("X-Calnode-Event", event)
	req.Header.Set("X-Calnode-Delivery", p.WebhookDeliveryID)

	resp, err := w.httpClient.Do(req)
	now := time.Now().UTC().Format(time.RFC3339)
	if err != nil {
		// Transient transport failure: the job retries, so the delivery is
		// still in flight — record it as pending, not failed. Terminal state
		// is set by failJob when the job exhausts its attempts.
		if _, uerr := w.db.ExecContext(ctx, `
			UPDATE webhook_deliveries
			SET status = 'pending', attempt_count = attempt_count + 1, last_attempted_at = ?,last_error=?
			WHERE id = ?`, now, err.Error(), p.WebhookDeliveryID); uerr != nil {
			w.logger.Error("worker: mark webhook delivery pending", "error", uerr, "delivery_id", p.WebhookDeliveryID)
		}
		return fmt.Errorf("worker: http post: %w", err)
	}
	defer func() {
		// Draining/closing a response body we're done with — no action possible on either error.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20)) // #nosec G104
		resp.Body.Close()                                            // #nosec G104
	}()

	status := "success"
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		status = "pending"
	}
	if _, uerr := w.db.ExecContext(ctx, `
		UPDATE webhook_deliveries
		SET status = ?, response_status = ?, attempt_count = attempt_count + 1, last_attempted_at = ?,last_error=?
		WHERE id = ?`, status, resp.StatusCode, now, responseError(resp.StatusCode), p.WebhookDeliveryID); uerr != nil {
		w.logger.Error("worker: record webhook delivery result", "error", uerr, "delivery_id", p.WebhookDeliveryID)
	}

	if status == "pending" && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return &deliveryFailure{status: resp.StatusCode, after: retryAfter(resp.Header.Get("Retry-After"), time.Now().UTC())}
	}
	return nil
}

// Persist terminal job and delivery states together, only while this worker still
// owns the lease. A stale worker must not fail a newly claimed or manually retried job.
func (w *Worker) failJob(ctx context.Context, id, lease, typ, payload, reason, finishedAt string) error {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	res, err := tx.ExecContext(ctx,
		`UPDATE jobs SET status='failed',last_error=?,finished_at=? WHERE id=? AND status='running' AND locked_until=?`,
		reason, finishedAt, id, lease)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 && typ == "webhook.deliver" {
		if _, err = tx.ExecContext(ctx,
			`UPDATE webhook_deliveries SET status='failed',last_error=? WHERE id=json_extract(?,'$.webhook_delivery_id') AND status!='success'`,
			reason, payload); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (w *Worker) sweepExpiredSingleUseLinks(ctx context.Context, now string) {
	if w.svc == nil {
		return
	}
	rows, err := w.db.QueryContext(ctx, `
		SELECT s.id, s.token, s.event_type_id, et.slug, et.name, s.created_by_user_id, COALESCE(s.expires_at, '')
		FROM single_use_tokens s
		JOIN event_types et ON et.id = s.event_type_id
		WHERE s.used_at IS NULL
		  AND s.expired_notified_at IS NULL
		  AND s.expires_at IS NOT NULL
		  AND datetime(s.expires_at) <= datetime(?)
		LIMIT 50`, now)
	if err != nil {
		w.logger.Error("worker: query expired single-use links", "error", err)
		return
	}
	var expired []webhook.SingleUsePayload
	for rows.Next() {
		var p webhook.SingleUsePayload
		if err := rows.Scan(&p.ID, &p.Token, &p.EventTypeID, &p.EventTypeSlug, &p.EventTypeName, &p.HostID, &p.ExpiresAt); err != nil {
			rows.Close() // #nosec G104 -- already returning on scan error
			w.logger.Error("worker: scan expired single-use link", "error", err)
			return
		}
		expired = append(expired, p)
	}
	rows.Close() // #nosec G104 -- rows consumed before follow-up writes (MaxOpenConns(1))
	if err := rows.Err(); err != nil {
		w.logger.Error("worker: iterate expired single-use links", "error", err)
		return
	}
	for _, p := range expired {
		if err := w.svc.EnqueueSingleUseOnce(ctx, "single_use_link.expired", p); err != nil {
			w.logger.Error("worker: enqueue expired single-use link", "error", err, "token_id", p.ID)
		}
	}
}

func (w *Worker) sweepScheduledTimezones(ctx context.Context, now string) {
	if _, err := w.db.ExecContext(ctx, `
		UPDATE users
		SET iana_timezone = scheduled_timezone,
		    scheduled_timezone = '',
		    timezone_effective_at = ''
		WHERE scheduled_timezone != ''
		  AND timezone_effective_at != ''
		  AND timezone_effective_at <= ?`, now); err != nil {
		w.logger.Error("worker: apply scheduled timezones", "error", err)
	}
}

func (w *Worker) sweepExpiredOOOEntries(ctx context.Context, now string) {
	today := now[:10] // YYYY-MM-DD in UTC
	rows, err := w.db.QueryContext(ctx, `SELECT id, dates_json FROM ooo_entries`)
	if err != nil {
		return
	}
	var toDelete []string
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		var dates []string
		if err := json.Unmarshal([]byte(raw), &dates); err != nil || len(dates) == 0 {
			toDelete = append(toDelete, id)
			continue
		}
		allPast := true
		for _, d := range dates {
			if d >= today {
				allPast = false
				break
			}
		}
		if allPast {
			toDelete = append(toDelete, id)
		}
	}
	rows.Close() // #nosec G104
	for _, id := range toDelete {
		_, _ = w.db.ExecContext(ctx, `DELETE FROM ooo_entries WHERE id = ?`, id)
	}
}

func (w *Worker) sweepBookedSingleUseLinks(ctx context.Context) {
	if w.svc == nil {
		return
	}
	rows, err := w.db.QueryContext(ctx, `SELECT s.id,s.token,s.event_type_id,e.slug,e.name,s.created_by_user_id,COALESCE(s.booking_id,''),COALESCE(s.expires_at,''),s.used_at FROM single_use_tokens s JOIN event_types e ON e.id=s.event_type_id WHERE s.used_at IS NOT NULL AND s.booked_notified_at IS NULL LIMIT 100`)
	if err != nil {
		w.logger.Error("worker: scan booked single-use links", "error", err)
		return
	}
	pending := []webhook.SingleUsePayload{}
	for rows.Next() {
		var p webhook.SingleUsePayload
		if err = rows.Scan(&p.ID, &p.Token, &p.EventTypeID, &p.EventTypeSlug, &p.EventTypeName, &p.HostID, &p.BookingID, &p.ExpiresAt, &p.UsedAt); err != nil {
			rows.Close()
			return
		}
		pending = append(pending, p)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	for _, p := range pending {
		if err = w.svc.EnqueueSingleUseOnce(ctx, "single_use_link.booked", p); err != nil {
			w.logger.Error("worker: recover booked single-use notification", "error", err, "token_id", p.ID)
		}
	}
}
