package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/calnode/calnode/internal/access"
	"github.com/calnode/calnode/internal/booking"
	"github.com/calnode/calnode/internal/db"
	"github.com/calnode/calnode/internal/mailer"
	"github.com/calnode/calnode/internal/uid"
)

const (
	defaultMsgConfirmation = "Looking forward to our meeting! Feel free to reply if you have any questions beforehand."
	defaultMsgCancellation = "Apologies for the cancellation. You're welcome to rebook at any time."
	defaultMsgReschedule   = "Apologies for the change — looking forward to connecting at the new time!"
	defaultMsgReminder     = "Please reach out if you need to make any last-minute changes."
)

// LocationOption represents one selectable meeting location on an event type.
type LocationOption struct {
	Type  string `json:"type"`
	Value string `json:"value,omitempty"`
}

type eventTypeJSON struct {
	AllowPhoneCall           bool             `json:"allow_phone_call"`
	ID                       string           `json:"id"`
	Slug                     string           `json:"slug"`
	Name                     string           `json:"name"`
	DisplayOrder             int              `json:"display_order"` // lower first on public directories; ties sort by name, then slug
	Description              *string          `json:"description"`
	DurationMinutes          int              `json:"duration_minutes"`
	SlotIntervalMinutes      int              `json:"slot_interval_minutes"`
	LocationType             string           `json:"location_type"`
	LocationValue            *string          `json:"location_value"`
	RoutingMode              string           `json:"routing_mode"`
	RRStrategy               string           `json:"rr_strategy"`
	BufferBeforeMinutes      int              `json:"buffer_before_minutes"`
	BufferAfterMinutes       int              `json:"buffer_after_minutes"`
	MinNoticeMinutes         int              `json:"min_notice_minutes"`
	MaxFutureDays            int              `json:"max_future_days"`
	MaxActiveBookings        int              `json:"max_active_bookings"`
	MaxPerDay                *int             `json:"max_per_day"`
	MaxPerWeek               *int             `json:"max_per_week"`
	MaxPerMonth              *int             `json:"max_per_month"`
	MaxPerYear               *int             `json:"max_per_year"`
	MaxDurationPerDay        *int             `json:"max_duration_per_day"`
	MaxDurationPerWeek       *int             `json:"max_duration_per_week"`
	ShowFirstSlotOnly        bool             `json:"show_first_slot_only"`
	FutureLimitMode          string           `json:"future_limit_mode"`
	FutureRangeStart         *string          `json:"future_range_start"`
	FutureRangeEnd           *string          `json:"future_range_end"`
	CalendarEventTitle       *string          `json:"calendar_event_title"`
	RedirectURL              *string          `json:"redirect_url"`
	ReplyTo                  *string          `json:"reply_to"`
	DisableCancel            bool             `json:"disable_cancel"`
	DisableReschedule        bool             `json:"disable_reschedule"`
	MaxReschedules           int              `json:"max_reschedules"`
	RequireCancelReason      string           `json:"require_cancel_reason"`
	AllowReschedulePast      bool             `json:"allow_reschedule_past"`
	HideNotesInCalendar      bool             `json:"hide_notes_in_calendar"`
	HideCalendarEventDetails bool             `json:"hide_calendar_event_details"`
	RequiresConfirmation     bool             `json:"requires_confirmation"`
	ConfirmMode              string           `json:"confirm_mode"`
	ConfirmNoticeMinutes     int              `json:"confirm_notice_minutes"`
	UnconfirmedBlocksSlots   bool             `json:"unconfirmed_blocks_slots"`
	RequireEmailVerification bool             `json:"require_email_verification"`
	AllowMultipleDurations   bool             `json:"allow_multiple_durations"`
	DurationOptions          []int            `json:"duration_options,omitempty"`
	LocationOptions          []LocationOption `json:"location_options,omitempty"`
	DestinationCalendarID    string           `json:"destination_calendar_id,omitempty"`
	ScheduleID               *string          `json:"schedule_id,omitempty"`
	OptimizedSlots           bool             `json:"optimized_slots"`
	BookingFormConfig        string           `json:"booking_form_config,omitempty"`
	TeamID                   *string          `json:"team_id"`
	TeamName                 string           `json:"team_name,omitempty"`
	IsActive                 bool             `json:"is_active"`
	// ShowTakenSlots renders already-booked times greyed out on the booking page
	// instead of omitting them. Off by default: the slots endpoint is public, so this
	// makes the host's booked hours legible to anyone with the link (#19).
	ShowTakenSlots bool `json:"show_taken_slots"`
	// InviteDelivery is who sends the booker's calendar invite: "calendar" (each host's
	// connected calendar, from the host's own address), "calnode" (Calnode's own .ics,
	// from the instance sender, so no host address reaches the booker) or "none" (no one:
	// guestless host events and no .ics, for integrations that send their own invite).
	// See migrations 00068 and 00071.
	InviteDelivery  string  `json:"invite_delivery"`
	IsPublic        bool    `json:"is_public"`
	CreatedAt       string  `json:"created_at"`
	MsgConfirmation *string `json:"msg_confirmation"`
	MsgCancellation *string `json:"msg_cancellation"`
	MsgReschedule   *string `json:"msg_reschedule"`
	MsgReminder     *string `json:"msg_reminder"`
	// MsgGreeting overrides the conversational assistant's opening line for this event
	// type. Unlike the Msg* fields above, nil/empty means "no override" — the assistant
	// falls back to the locale-keyed default greeting, not a fixed English seed.
	MsgGreeting      *string `json:"msg_greeting"`
	SubjConfirmation *string `json:"subj_confirmation"`
	SubjCancellation *string `json:"subj_cancellation"`
	SubjReschedule   *string `json:"subj_reschedule"`
	SubjReminder     *string `json:"subj_reminder"`
	HTMLConfirmation *string `json:"html_confirmation"`
	HTMLCancellation *string `json:"html_cancellation"`
	HTMLReschedule   *string `json:"html_reschedule"`
	HTMLReminder     *string `json:"html_reminder"`
	PriceCents       int     `json:"price_cents"` // 0 = free
	Currency         string  `json:"currency"`    // ISO 4217, lowercase (e.g. "usd")
	Reminders        []int   `json:"reminders"`   // hours_before values
	// Archived is true when the event type has been archived — hidden from the default
	// list, with is_active forced off so it stops taking bookings. Reversible.
	Archived bool `json:"archived"`
	// Owned is true when the requesting user owns this event type; false when they
	// see it as an assigned host, or as an admin looking at someone else's.
	Owned bool `json:"owned"`
	// CanEdit is true when the requesting user may change this event type: its owner,
	// or any admin. False means read-only (an assigned host). Owned alone no longer
	// answers that question, since an admin can edit event types they do not own.
	CanEdit             bool `json:"can_edit"`
	CanGenerateLinks    bool `json:"can_generate_links"`
	CanOfferCustomTimes bool `json:"can_offer_custom_times"`
	// OwnerID is the user the event type belongs to (event_types.user_id). Per-owner
	// resources - availability, calendar and Zoom connections - are that user's, also
	// when an admin is the one editing.
	OwnerID string `json:"owner_id"`
	// OwnerName/OwnerEmail identify the owner on the GET and list responses when the
	// requesting user is not the owner, so a read-only host knows who to contact for
	// changes and an admin can see whose event type they are looking at. PATCH and
	// duplicate responses leave them empty.
	OwnerName  string `json:"owner_name,omitempty"`
	OwnerEmail string `json:"owner_email,omitempty"`
	// InviteSenderReady reports, on the single-event-type GET, whether Calnode can
	// currently deliver the invites it is set to send. False means email was removed
	// after the event type switched to Calnode-sent invites: bookers get no invite until
	// Settings → Email is fixed, so the editor warns.
	InviteSenderReady bool `json:"invite_sender_ready"`
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanEventType(s rowScanner) (*eventTypeJSON, error) {
	return scanEventTypeRow(s)
}

// scanEventTypeRow scans the base event-type columns, plus any `trailing` dest
// pointers (e.g. the computed `owned` column from the list/get queries).
func scanEventTypeRow(s rowScanner, trailing ...any) (*eventTypeJSON, error) {
	var et eventTypeJSON
	var desc, locVal, msgConf, msgCancel, msgResched, msgRemind, msgGreeting sql.NullString
	var subjConf, subjCancel, subjResched, subjRemind sql.NullString
	var htmlConf, htmlCancel, htmlResched, htmlRemind sql.NullString
	var maxPerDay, maxPerWeek, maxPerMonth, maxPerYear, maxDurDay, maxDurWeek sql.NullInt64
	var futureRangeStart, futureRangeEnd, calEventTitle, redirectURL, replyTo sql.NullString
	var durOptionsRaw, locOptionsRaw, schedID, teamID sql.NullString
	var isActive, isPublic, showTaken int
	var disableCancel, disableResched, allowReschedPast, showFirstSlotOnly int
	var hideNotesCal, hideCalDetails, reqConfirm, unconfirmedBlocks, reqEmailVerify, allowMultiDur, optimizedSlots int

	dests := []any{
		&et.ID, &et.Slug, &et.Name, &desc,
		&et.DurationMinutes, &et.SlotIntervalMinutes,
		&et.LocationType, &locVal, &et.AllowPhoneCall,
		&et.RoutingMode, &et.RRStrategy,
		&et.BufferBeforeMinutes, &et.BufferAfterMinutes,
		&et.MinNoticeMinutes, &et.MaxFutureDays, &et.MaxActiveBookings,
		&isActive, &isPublic, &showTaken, &et.CreatedAt,
		&msgConf, &msgCancel, &msgResched, &msgRemind, &msgGreeting,
		&subjConf, &subjCancel, &subjResched, &subjRemind,
		&et.PriceCents, &et.Currency, &et.InviteDelivery, &et.DisplayOrder,
		&maxPerDay, &maxPerWeek,
		&disableCancel, &disableResched, &et.RequireCancelReason, &allowReschedPast, &et.MaxReschedules,
		&maxPerMonth, &maxPerYear, &maxDurDay, &maxDurWeek,
		&showFirstSlotOnly, &et.FutureLimitMode, &futureRangeStart, &futureRangeEnd,
		&calEventTitle, &redirectURL, &replyTo,
		&hideNotesCal, &hideCalDetails, &reqConfirm, &et.ConfirmMode,
		&et.ConfirmNoticeMinutes, &unconfirmedBlocks, &reqEmailVerify,
		&allowMultiDur, &durOptionsRaw, &locOptionsRaw, &et.DestinationCalendarID, &schedID, &teamID,
		&htmlConf, &htmlCancel, &htmlResched, &htmlRemind,
		&optimizedSlots, &et.BookingFormConfig,
	}
	dests = append(dests, trailing...)
	err := s.Scan(dests...)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if desc.Valid {
		et.Description = &desc.String
	}
	if schedID.Valid {
		et.ScheduleID = &schedID.String
	}
	if teamID.Valid && teamID.String != "" {
		et.TeamID = &teamID.String
	}
	if locVal.Valid {
		et.LocationValue = &locVal.String
	}
	et.IsActive = isActive != 0
	et.IsPublic = isPublic != 0
	et.ShowTakenSlots = showTaken != 0
	if msgConf.Valid {
		et.MsgConfirmation = &msgConf.String
	}
	if msgCancel.Valid {
		et.MsgCancellation = &msgCancel.String
	}
	if msgResched.Valid {
		et.MsgReschedule = &msgResched.String
	}
	if msgRemind.Valid {
		et.MsgReminder = &msgRemind.String
	}
	if msgGreeting.Valid {
		et.MsgGreeting = &msgGreeting.String
	}
	if subjConf.Valid {
		et.SubjConfirmation = &subjConf.String
	}
	if subjCancel.Valid {
		et.SubjCancellation = &subjCancel.String
	}
	if subjResched.Valid {
		et.SubjReschedule = &subjResched.String
	}
	if subjRemind.Valid {
		et.SubjReminder = &subjRemind.String
	}
	if htmlConf.Valid {
		et.HTMLConfirmation = &htmlConf.String
	}
	if htmlCancel.Valid {
		et.HTMLCancellation = &htmlCancel.String
	}
	if htmlResched.Valid {
		et.HTMLReschedule = &htmlResched.String
	}
	if htmlRemind.Valid {
		et.HTMLReminder = &htmlRemind.String
	}
	et.MaxPerDay = nullIntPtr(maxPerDay)
	et.MaxPerWeek = nullIntPtr(maxPerWeek)
	et.MaxPerMonth = nullIntPtr(maxPerMonth)
	et.MaxPerYear = nullIntPtr(maxPerYear)
	et.MaxDurationPerDay = nullIntPtr(maxDurDay)
	et.MaxDurationPerWeek = nullIntPtr(maxDurWeek)
	et.ShowFirstSlotOnly = showFirstSlotOnly != 0
	if futureRangeStart.Valid {
		et.FutureRangeStart = &futureRangeStart.String
	}
	if futureRangeEnd.Valid {
		et.FutureRangeEnd = &futureRangeEnd.String
	}
	if calEventTitle.Valid {
		et.CalendarEventTitle = &calEventTitle.String
	}
	if redirectURL.Valid {
		et.RedirectURL = &redirectURL.String
	}
	if replyTo.Valid {
		et.ReplyTo = &replyTo.String
	}
	et.DisableCancel = disableCancel != 0
	et.DisableReschedule = disableResched != 0
	et.AllowReschedulePast = allowReschedPast != 0
	et.HideNotesInCalendar = hideNotesCal != 0
	et.HideCalendarEventDetails = hideCalDetails != 0
	et.RequiresConfirmation = reqConfirm != 0
	et.UnconfirmedBlocksSlots = unconfirmedBlocks != 0
	et.RequireEmailVerification = reqEmailVerify != 0
	et.AllowMultipleDurations = allowMultiDur != 0
	if durOptionsRaw.Valid && durOptionsRaw.String != "" {
		_ = json.Unmarshal([]byte(durOptionsRaw.String), &et.DurationOptions)
	}
	if locOptionsRaw.Valid && locOptionsRaw.String != "" {
		_ = json.Unmarshal([]byte(locOptionsRaw.String), &et.LocationOptions)
	}
	et.OptimizedSlots = optimizedSlots != 0
	et.Reminders = []int{} // initialise to non-nil so JSON encodes as [] not null
	return &et, nil
}

func nullIntPtr(v sql.NullInt64) *int {
	if !v.Valid {
		return nil
	}
	n := int(v.Int64)
	return &n
}

// nullableInt distinguishes an omitted JSON field from an explicit null or integer in PATCH payloads.
type nullableInt struct {
	set   bool
	value *int
}

func (n *nullableInt) UnmarshalJSON(data []byte) error {
	n.set = true
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		n.value = nil
		return nil
	}
	var v int
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	n.value = &v
	return nil
}

// normalizeCap normalizes a nullable frequency cap (0 or nil clears to SQL NULL).
func normalizeCap(v *int, field string) (any, string) {
	if v == nil {
		return nil, ""
	}
	if *v < 0 {
		return nil, field + " cannot be negative (null or 0 = unlimited)"
	}
	if *v == 0 {
		return nil, ""
	}
	return *v, ""
}

const etColumns = `id, slug, name, description,
	duration_minutes, slot_interval_minutes,
	location_type, location_value, allow_phone_call,
	routing_mode, rr_strategy,
	buffer_before_minutes, buffer_after_minutes,
	min_notice_minutes, max_future_days, max_active_bookings,
	is_active, is_public, show_taken_slots, created_at,
	msg_confirmation, msg_cancellation, msg_reschedule, msg_reminder, msg_greeting,
	subj_confirmation, subj_cancellation, subj_reschedule, subj_reminder,
	price_cents, currency, invite_delivery, display_order,
	max_per_day, max_per_week,
	disable_cancel, disable_reschedule, require_cancel_reason, allow_reschedule_past, max_reschedules,
	max_per_month, max_per_year, max_duration_per_day, max_duration_per_week,
	show_first_slot_only, future_limit_mode, future_range_start, future_range_end,
	calendar_event_title, redirect_url, reply_to,
	hide_notes_in_calendar, hide_calendar_event_details, requires_confirmation,
	confirm_mode, confirm_notice_minutes, unconfirmed_blocks_slots, require_email_verification,
	allow_multiple_durations, duration_options, location_options, destination_calendar_id, schedule_id, team_id,
	html_confirmation, html_cancellation, html_reschedule, html_reminder,
	optimized_slots, booking_form_config`

// selectETCols fetches a single event type without the caller-relative columns.
const selectETCols = "SELECT " + etColumns + " FROM event_types"

// etOwnerColumns are the trailing columns the list and get queries add after
// etColumns, scanned by scanEventTypeWithOwner.
const etOwnerColumns = `, user_id,
	(SELECT name FROM users WHERE id = event_types.user_id) AS owner_name,
	(SELECT email FROM users WHERE id = event_types.user_id) AS owner_email,
	(archived_at IS NOT NULL) AS archived,
	COALESCE((SELECT name FROM teams WHERE id = event_types.team_id), '') AS team_name,
	COALESCE((SELECT role FROM team_members WHERE team_id = event_types.team_id AND user_id = ?), '') AS caller_team_role`

// getEventTypeQuery fetches one event type by slug if the user owns it, hosts it,
// belongs to its team, or is an admin.
const getEventTypeQuery = "SELECT " + etColumns + etOwnerColumns + `
FROM event_types
WHERE slug = ? AND (? = 1 OR user_id = ? OR id IN (SELECT event_type_id FROM event_type_hosts WHERE user_id = ?) OR team_id IN (SELECT team_id FROM team_members WHERE user_id = ?))`

// scanEventTypeWithOwner scans a row of an event list or get query and
// fills the fields that describe the event type relative to the caller.
func scanEventTypeWithOwner(s rowScanner, user AuthUser) (*eventTypeJSON, error) {
	var ownerID, ownerName, ownerEmail, teamName, callerTeamRole string
	var archived int
	et, err := scanEventTypeRow(s, &ownerID, &ownerName, &ownerEmail, &archived, &teamName, &callerTeamRole)
	if et == nil || err != nil {
		return et, err
	}
	et.Archived = archived != 0
	et.TeamName = teamName
	et.setOwnership(user, ownerID)
	if callerTeamRole == "owner" {
		et.CanEdit = true
	}
	if !et.Owned {
		et.OwnerName, et.OwnerEmail = ownerName, ownerEmail
	}
	return et, nil
}

// setOwnership fills owner_id, owned and can_edit for the requesting user.
func (et *eventTypeJSON) setOwnership(user AuthUser, ownerID string) {
	et.OwnerID = ownerID
	et.Owned = ownerID == user.ID
	et.CanEdit = canManageEventType(user, ownerID)
}

// boolArg binds a Go bool as SQLite's 0/1 for the `? = 1` switches above.
func boolArg(b bool) int {
	if b {
		return 1
	}
	return 0
}

// loadReminders fetches the hours_before list for an event type and sets et.Reminders.
func (h *Handler) loadReminders(ctx context.Context, etID string, et *eventTypeJSON) error {
	rows, err := h.db.QueryContext(ctx,
		`SELECT hours_before FROM event_type_reminders WHERE event_type_id = ? ORDER BY hours_before DESC`, etID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var hb int
		if err := rows.Scan(&hb); err != nil {
			return err
		}
		et.Reminders = append(et.Reminders, hb)
	}
	return rows.Err()
}

// validReminderHours is the allowed set of hours_before values.
var validReminderHours = map[int]bool{1: true, 2: true, 4: true, 8: true, 12: true, 24: true, 48: true, 72: true, 168: true}

// CreateEventType handles POST /v1/event-types.
func (h *Handler) CreateEventType(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)

	var req struct {
		Slug                string  `json:"slug"`
		Name                string  `json:"name"`
		DisplayOrder        int     `json:"display_order"`
		IsActive            *bool   `json:"is_active"`
		IsPublic            *bool   `json:"is_public"`
		Description         *string `json:"description"`
		DurationMinutes     int     `json:"duration_minutes"`
		SlotIntervalMinutes *int    `json:"slot_interval_minutes"`
		LocationType        *string `json:"location_type"`
		LocationValue       *string `json:"location_value"`
		RoutingMode         *string `json:"routing_mode"`
		BufferBeforeMinutes *int    `json:"buffer_before_minutes"`
		BufferAfterMinutes  *int    `json:"buffer_after_minutes"`
		MinNoticeMinutes    *int    `json:"min_notice_minutes"`
		MaxFutureDays       *int    `json:"max_future_days"`
		MaxActiveBookings   *int    `json:"max_active_bookings"`
		MaxReschedules      *int    `json:"max_reschedules"`
		MaxPerDay           *int    `json:"max_per_day"`
		MaxPerWeek          *int    `json:"max_per_week"`
		AllowPhoneCall      *bool   `json:"allow_phone_call"`
		ShowTakenSlots      *bool   `json:"show_taken_slots"`
		InviteDelivery      *string `json:"invite_delivery"`
		TeamID              *string `json:"team_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Slug == "" || req.Name == "" {
		h.writeError(w, http.StatusBadRequest, "slug and name are required")
		return
	}
	maximumReschedules := 2
	if req.MaxReschedules != nil {
		if *req.MaxReschedules < 0 || *req.MaxReschedules > 1000 {
			h.writeError(w, http.StatusBadRequest, "max_reschedules must be between 0 (unlimited) and 1000")
			return
		}
		maximumReschedules = *req.MaxReschedules
	}
	if req.MaxActiveBookings != nil && *req.MaxActiveBookings < 0 {
		h.writeError(w, http.StatusBadRequest, "max_active_bookings cannot be negative (0 = unlimited)")
		return
	}
	maxPerDayVal, capErr := normalizeCap(req.MaxPerDay, "max_per_day")
	if capErr != "" {
		h.writeError(w, http.StatusBadRequest, capErr)
		return
	}
	maxPerWeekVal, capErr := normalizeCap(req.MaxPerWeek, "max_per_week")
	if capErr != "" {
		h.writeError(w, http.StatusBadRequest, capErr)
		return
	}
	if req.DurationMinutes <= 0 {
		h.writeError(w, http.StatusBadRequest, "duration_minutes must be positive")
		return
	}

	// Default the slot interval to the meeting length rather than a fixed 30. The two are
	// genuinely independent - interval is how often a slot STARTS, duration is how long it
	// runs - and keeping them separate is deliberate: a 45-minute meeting offered on the
	// hour is a reasonable thing to want. But a fixed default of 30 is the wrong guess in
	// both directions: a 15-minute event offered every 30 minutes wastes half the host's
	// day, and a 90-minute one offers starts that mostly cannot be honoured. Matching the
	// duration is what people expect until they say otherwise, and it stays editable.
	slotInterval := req.DurationMinutes
	if req.SlotIntervalMinutes != nil {
		slotInterval = *req.SlotIntervalMinutes
	}
	if slotInterval <= 0 {
		h.writeError(w, http.StatusBadRequest, "slot_interval_minutes must be positive")
		return
	}
	// Location is usually omitted at create (the quick-create form only sets
	// slug/name/duration) and configured later in the editor. When omitted, pick a
	// smart default from the owner's connected calendar; only validate the location
	// when the caller explicitly set it.
	var locType string
	if req.LocationType != nil {
		locType = *req.LocationType
		if err := h.validateLocation(r.Context(), user.ID, locType, req.LocationValue); err != nil {
			h.writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	} else {
		locType = h.smartDefaultLocation(r.Context(), user.ID)
	}
	routingMode := "fixed"
	if req.RoutingMode != nil {
		routingMode = *req.RoutingMode
	}
	var teamIDArg any
	if req.TeamID != nil && strings.TrimSpace(*req.TeamID) != "" {
		tid := strings.TrimSpace(*req.TeamID)
		var teamExists int
		if err := h.db.QueryRowContext(r.Context(), `SELECT 1 FROM teams WHERE id = ?`, tid).Scan(&teamExists); err == sql.ErrNoRows {
			h.writeError(w, http.StatusBadRequest, "team not found")
			return
		} else if err != nil {
			h.logger.ErrorContext(r.Context(), "create event type: team lookup", "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		allowed, err := h.canManageTeam(r.Context(), user, tid)
		if err != nil {
			h.logger.ErrorContext(r.Context(), "create event type: team auth", "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if !allowed {
			h.writeError(w, http.StatusForbidden, "admin or team head access required")
			return
		}
		if req.RoutingMode == nil {
			routingMode = "collective"
		} else if routingMode == "fixed" {
			h.writeError(w, http.StatusBadRequest, "team event types must use collective or round_robin routing")
			return
		}
		teamIDArg = tid
	}
	bufBefore, bufAfter, minNotice, maxFuture := 0, 0, 0, 60
	if req.BufferBeforeMinutes != nil {
		bufBefore = *req.BufferBeforeMinutes
	}
	if req.BufferAfterMinutes != nil {
		bufAfter = *req.BufferAfterMinutes
	}
	if req.MinNoticeMinutes != nil {
		minNotice = *req.MinNoticeMinutes
	}
	if req.MaxFutureDays != nil {
		maxFuture = *req.MaxFutureDays
	}
	maxActive := 1
	if req.MaxActiveBookings != nil {
		maxActive = *req.MaxActiveBookings
	}
	// Off unless explicitly asked for: showing booked times makes a host's calendar
	// legible through a public endpoint, so it is never inherited by default (#19).
	showTaken := 0
	if req.ShowTakenSlots != nil && *req.ShowTakenSlots {
		showTaken = 1
	}
	inviteDelivery := booking.InviteByCalendar
	if req.InviteDelivery != nil {
		mode, ok := normalizeInviteDelivery(*req.InviteDelivery)
		if !ok {
			h.writeError(w, http.StatusBadRequest, "invite_delivery must be 'calendar', 'calnode' or 'none'")
			return
		}
		if mode == booking.InviteByCalnode && !h.inviteSenderReady(r.Context()) {
			h.writeError(w, http.StatusBadRequest, errInviteSenderMissing.Error())
			return
		}
		inviteDelivery = mode
	}

	id := uid.New()
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "create event type: begin tx", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback() //nolint:errcheck

	_, err = tx.ExecContext(r.Context(), `
		INSERT INTO event_types
		  (id, user_id, team_id, slug, name, description, duration_minutes,
		   slot_interval_minutes, location_type, location_value, allow_phone_call,
		   routing_mode, buffer_before_minutes, buffer_after_minutes,
		   min_notice_minutes, max_future_days, max_active_bookings, show_taken_slots, invite_delivery,
		   msg_confirmation, msg_cancellation, msg_reschedule, msg_reminder, display_order,
		   max_per_day, max_per_week, is_active, is_public, max_reschedules)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, user.ID, teamIDArg, req.Slug, req.Name, req.Description,
		req.DurationMinutes, slotInterval, locType, req.LocationValue, req.AllowPhoneCall != nil && *req.AllowPhoneCall,
		routingMode, bufBefore, bufAfter, minNotice, maxFuture, maxActive, showTaken, inviteDelivery,
		defaultMsgConfirmation, defaultMsgCancellation, defaultMsgReschedule, defaultMsgReminder, req.DisplayOrder,
		maxPerDayVal, maxPerWeekVal, req.IsActive == nil || *req.IsActive, req.IsPublic == nil || *req.IsPublic, maximumReschedules)
	if err != nil {
		if db.IsUniqueViolation(err) {
			h.writeError(w, http.StatusConflict, "slug already in use")
			return
		}
		if db.IsCheckViolation(err) {
			h.writeError(w, http.StatusBadRequest, "invalid location_type or routing_mode value")
			return
		}
		h.logger.ErrorContext(r.Context(), "create event type", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	// Seed the owner as the single required host (Normal). Keeps host resolution
	// uniform — every event type has at least one host from creation.
	if _, err = tx.ExecContext(r.Context(), `
		INSERT INTO event_type_hosts (id, event_type_id, user_id, role, priority)
		VALUES (?, ?, ?, 'required', 0)`, uid.New(), id, user.ID); err != nil {
		h.logger.ErrorContext(r.Context(), "create event type: seed host", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	// Inherit caller's saved default email templates (if any).
	if defRows, dErr := tx.QueryContext(r.Context(),
		`SELECT kind, mode, subject, body FROM email_templates WHERE user_id = ? AND is_default = 1`, user.ID); dErr == nil {
		type defTpl struct{ kind, mode, subj, body string }
		var defs []defTpl
		for defRows.Next() {
			var dt defTpl
			if defRows.Scan(&dt.kind, &dt.mode, &dt.subj, &dt.body) == nil {
				defs = append(defs, dt)
			}
		}
		defRows.Close()
		for _, dt := range defs {
			switch dt.kind {
			case "confirmation", "cancellation", "reschedule", "reminder":
				if dt.subj != "" {
					_, _ = tx.ExecContext(r.Context(), "UPDATE event_types SET subj_"+dt.kind+" = ? WHERE id = ?", dt.subj, id)
				}
				if dt.mode == "html" && dt.body != "" {
					_, _ = tx.ExecContext(r.Context(), "UPDATE event_types SET html_"+dt.kind+" = ? WHERE id = ?", dt.body, id)
				} else if dt.body != "" {
					_, _ = tx.ExecContext(r.Context(), "UPDATE event_types SET msg_"+dt.kind+" = ? WHERE id = ?", dt.body, id)
				}
			}
		}
	}

	if err = tx.Commit(); err != nil {
		h.logger.ErrorContext(r.Context(), "create event type: commit", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	row := h.db.QueryRowContext(r.Context(), selectETCols+" WHERE id = ?", id)
	et, err := scanEventType(row)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "fetch created event type", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	et.setOwnership(user, user.ID) // the creator owns it
	h.setEventTypeCapabilities(r.Context(), user, et)
	h.writeJSON(w, http.StatusCreated, et)
}

// ListEventTypes handles GET /v1/event-types.
//
// By default it lists the event types the caller owns or hosts, for admins too, so an
// admin's own list stays their own. ?scope=all widens it to every event type on the
// instance, gated exactly like GET /v1/bookings?scope=all: honoured for an admin,
// silently ignored for anyone else, so a member cannot use it to escalate.
func (h *Handler) ListEventTypes(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	grants := user.Permissions
	if grants == nil { // Direct internal callers still use their authenticated role.
		var err error
		grants, err = access.Load(r.Context(), h.db, user.ID)
		if err != nil {
			h.writeError(w, http.StatusForbidden, "permission required")
			return
		}
	}
	filter, args := access.EventReadFilter(user.ID, grants, r.URL.Query().Get("scope") == "all")
	args = append([]any{user.ID}, args...)
	rows, err := h.db.QueryContext(r.Context(), "SELECT "+etColumns+etOwnerColumns+" FROM event_types WHERE "+filter+" ORDER BY created_at", args...)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list event types", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer rows.Close()

	items := make([]eventTypeJSON, 0)
	for rows.Next() {
		et, err := scanEventTypeWithOwner(rows, user)
		if err != nil {
			h.logger.ErrorContext(r.Context(), "scan event type", "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if strings.HasPrefix(et.Slug, "__dynamic__") {
			continue
		}
		items = append(items, *et)
	}
	if err := rows.Err(); err != nil {
		h.logger.ErrorContext(r.Context(), "list event types rows", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	rows.Close() // permission lookups need the pool's single connection
	if user.Permissions != nil {
		visible := items[:0]
		for _, et := range items {
			if access.EventAllowed(r.Context(), h.db, user.ID, user.Permissions[access.EventPermission(r.Context(), h.db, "event_types.read", et.ID)], et.ID) {
				h.setEventTypeCapabilities(r.Context(), user, &et)
				visible = append(visible, et)
			}
		}
		items = visible
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// GetEventType handles GET /v1/event-types/{slug}.
func (h *Handler) GetEventType(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	slug := r.PathValue("slug")

	row := h.db.QueryRowContext(r.Context(), getEventTypeQuery, user.ID, slug, boolArg(user.IsAdmin), user.ID, user.ID, user.ID)
	et, err := scanEventTypeWithOwner(row, user)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "get event type", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if et == nil {
		h.writeError(w, http.StatusNotFound, "event type not found")
		return
	}
	if user.Permissions != nil {
		h.setEventTypeCapabilities(r.Context(), user, et)
	}
	et.InviteSenderReady = h.inviteSenderReady(r.Context())
	if err := h.loadReminders(r.Context(), et.ID, et); err != nil {
		h.logger.ErrorContext(r.Context(), "get event type: load reminders", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.writeJSON(w, http.StatusOK, et)
}

// PatchEventType handles PATCH /v1/event-types/{slug}.
func (h *Handler) PatchEventType(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	slug := r.PathValue("slug")
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)

	var req struct {
		Slug                     *string          `json:"slug"`
		Name                     *string          `json:"name"`
		DisplayOrder             *int             `json:"display_order"`
		Description              *string          `json:"description"`
		DurationMinutes          *int             `json:"duration_minutes"`
		SlotIntervalMinutes      *int             `json:"slot_interval_minutes"`
		LocationType             *string          `json:"location_type"`
		LocationValue            *string          `json:"location_value"`
		RoutingMode              *string          `json:"routing_mode"`
		RRStrategy               *string          `json:"rr_strategy"`
		BufferBeforeMinutes      *int             `json:"buffer_before_minutes"`
		BufferAfterMinutes       *int             `json:"buffer_after_minutes"`
		MinNoticeMinutes         *int             `json:"min_notice_minutes"`
		MaxFutureDays            *int             `json:"max_future_days"`
		MaxActiveBookings        *int             `json:"max_active_bookings"`
		MaxPerDay                nullableInt      `json:"max_per_day"`
		MaxPerWeek               nullableInt      `json:"max_per_week"`
		MaxPerMonth              nullableInt      `json:"max_per_month"`
		MaxPerYear               nullableInt      `json:"max_per_year"`
		MaxDurationPerDay        nullableInt      `json:"max_duration_per_day"`
		MaxDurationPerWeek       nullableInt      `json:"max_duration_per_week"`
		ShowFirstSlotOnly        *bool            `json:"show_first_slot_only"`
		FutureLimitMode          *string          `json:"future_limit_mode"`
		FutureRangeStart         *string          `json:"future_range_start"`
		FutureRangeEnd           *string          `json:"future_range_end"`
		CalendarEventTitle       *string          `json:"calendar_event_title"`
		RedirectURL              *string          `json:"redirect_url"`
		ReplyTo                  *string          `json:"reply_to"`
		DisableCancel            *bool            `json:"disable_cancel"`
		DisableReschedule        *bool            `json:"disable_reschedule"`
		MaxReschedules           *int             `json:"max_reschedules"`
		RequireCancelReason      *string          `json:"require_cancel_reason"`
		AllowReschedulePast      *bool            `json:"allow_reschedule_past"`
		HideNotesInCalendar      *bool            `json:"hide_notes_in_calendar"`
		HideCalendarEventDetails *bool            `json:"hide_calendar_event_details"`
		RequiresConfirmation     *bool            `json:"requires_confirmation"`
		ConfirmMode              *string          `json:"confirm_mode"`
		ConfirmNoticeMinutes     *int             `json:"confirm_notice_minutes"`
		UnconfirmedBlocksSlots   *bool            `json:"unconfirmed_blocks_slots"`
		RequireEmailVerification *bool            `json:"require_email_verification"`
		AllowMultipleDurations   *bool            `json:"allow_multiple_durations"`
		DurationOptions          []int            `json:"duration_options"`
		LocationOptions          []LocationOption `json:"location_options"`
		DestinationCalendarID    *string          `json:"destination_calendar_id"`
		ScheduleID               *string          `json:"schedule_id"`
		OptimizedSlots           *bool            `json:"optimized_slots"`
		BookingFormConfig        *string          `json:"booking_form_config"`
		TeamID                   *string          `json:"team_id"`
		IsActive                 *bool            `json:"is_active"`
		IsPublic                 *bool            `json:"is_public"`
		AllowPhoneCall           *bool            `json:"allow_phone_call"`
		ShowTakenSlots           *bool            `json:"show_taken_slots"`
		InviteDelivery           *string          `json:"invite_delivery"`
		Archived                 *bool            `json:"archived"`
		MsgConfirmation          *string          `json:"msg_confirmation"`
		MsgCancellation          *string          `json:"msg_cancellation"`
		MsgReschedule            *string          `json:"msg_reschedule"`
		MsgReminder              *string          `json:"msg_reminder"`
		MsgGreeting              *string          `json:"msg_greeting"`
		SubjConfirmation         *string          `json:"subj_confirmation"`
		SubjCancellation         *string          `json:"subj_cancellation"`
		SubjReschedule           *string          `json:"subj_reschedule"`
		SubjReminder             *string          `json:"subj_reminder"`
		HTMLConfirmation         *string          `json:"html_confirmation"`
		HTMLCancellation         *string          `json:"html_cancellation"`
		HTMLReschedule           *string          `json:"html_reschedule"`
		HTMLReminder             *string          `json:"html_reminder"`
		PriceCents               *int             `json:"price_cents"`
		Currency                 *string          `json:"currency"`
		Reminders                []int            `json:"reminders"` // nil = don't touch; [] = clear all
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	// Validate reminders list before touching the DB.
	if req.Reminders != nil {
		for _, hb := range req.Reminders {
			if !validReminderHours[hb] {
				h.writeError(w, http.StatusBadRequest, "reminder hours_before must be one of: 1, 2, 4, 8, 12, 24, 48, 72, 168")
				return
			}
		}
		if len(req.Reminders) > 5 {
			h.writeError(w, http.StatusBadRequest, "at most 5 reminders per event type")
			return
		}
	}

	var setClauses []string
	var args []any
	set := func(col string, val any) {
		setClauses = append(setClauses, col+" = ?")
		args = append(args, val)
	}

	if req.Name != nil {
		if *req.Name == "" {
			h.writeError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		set("name", *req.Name)
	}
	if req.Description != nil {
		set("description", *req.Description)
	}
	if req.DisplayOrder != nil {
		set("display_order", *req.DisplayOrder)
	}
	if req.DurationMinutes != nil {
		if *req.DurationMinutes <= 0 {
			h.writeError(w, http.StatusBadRequest, "duration_minutes must be positive")
			return
		}
		set("duration_minutes", *req.DurationMinutes)
	}
	if req.SlotIntervalMinutes != nil {
		// slots.Generate refuses a non-positive interval, so an unvalidated 0 here would
		// leave the event type with no bookable times at all and no clue why.
		if *req.SlotIntervalMinutes <= 0 {
			h.writeError(w, http.StatusBadRequest, "slot_interval_minutes must be positive")
			return
		}
		set("slot_interval_minutes", *req.SlotIntervalMinutes)
	}
	if req.LocationType != nil {
		set("location_type", *req.LocationType)
	}
	if req.LocationValue != nil {
		set("location_value", *req.LocationValue)
	}
	if req.RoutingMode != nil {
		switch *req.RoutingMode {
		case "fixed", "round_robin", "collective":
			set("routing_mode", *req.RoutingMode)
		default:
			h.writeError(w, http.StatusBadRequest, "routing_mode must be 'fixed', 'round_robin', or 'collective'")
			return
		}
	}
	if req.RRStrategy != nil {
		switch *req.RRStrategy {
		case "even", "soonest", "priority":
			set("rr_strategy", *req.RRStrategy)
		default:
			h.writeError(w, http.StatusBadRequest, "rr_strategy must be 'even', 'soonest', or 'priority'")
			return
		}
	}
	if req.BufferBeforeMinutes != nil {
		set("buffer_before_minutes", *req.BufferBeforeMinutes)
	}
	if req.BufferAfterMinutes != nil {
		set("buffer_after_minutes", *req.BufferAfterMinutes)
	}
	if req.MinNoticeMinutes != nil {
		set("min_notice_minutes", *req.MinNoticeMinutes)
	}
	if req.MaxFutureDays != nil {
		set("max_future_days", *req.MaxFutureDays)
	}
	if req.MaxActiveBookings != nil {
		if *req.MaxActiveBookings < 0 {
			h.writeError(w, http.StatusBadRequest, "max_active_bookings cannot be negative (0 = unlimited)")
			return
		}
		set("max_active_bookings", *req.MaxActiveBookings)
	}
	if req.MaxPerDay.set {
		v, capErr := normalizeCap(req.MaxPerDay.value, "max_per_day")
		if capErr != "" {
			h.writeError(w, http.StatusBadRequest, capErr)
			return
		}
		set("max_per_day", v)
	}
	if req.MaxPerWeek.set {
		v, capErr := normalizeCap(req.MaxPerWeek.value, "max_per_week")
		if capErr != "" {
			h.writeError(w, http.StatusBadRequest, capErr)
			return
		}
		set("max_per_week", v)
	}
	if req.MaxPerMonth.set {
		v, capErr := normalizeCap(req.MaxPerMonth.value, "max_per_month")
		if capErr != "" {
			h.writeError(w, http.StatusBadRequest, capErr)
			return
		}
		set("max_per_month", v)
	}
	if req.MaxPerYear.set {
		v, capErr := normalizeCap(req.MaxPerYear.value, "max_per_year")
		if capErr != "" {
			h.writeError(w, http.StatusBadRequest, capErr)
			return
		}
		set("max_per_year", v)
	}
	if req.MaxDurationPerDay.set {
		v, capErr := normalizeCap(req.MaxDurationPerDay.value, "max_duration_per_day")
		if capErr != "" {
			h.writeError(w, http.StatusBadRequest, capErr)
			return
		}
		set("max_duration_per_day", v)
	}
	if req.MaxDurationPerWeek.set {
		v, capErr := normalizeCap(req.MaxDurationPerWeek.value, "max_duration_per_week")
		if capErr != "" {
			h.writeError(w, http.StatusBadRequest, capErr)
			return
		}
		set("max_duration_per_week", v)
	}
	if req.ShowFirstSlotOnly != nil {
		set("show_first_slot_only", *req.ShowFirstSlotOnly)
	}
	if req.FutureLimitMode != nil {
		switch *req.FutureLimitMode {
		case "calendar_days", "business_days", "date_range":
			set("future_limit_mode", *req.FutureLimitMode)
		default:
			h.writeError(w, http.StatusBadRequest, "future_limit_mode must be calendar_days, business_days, or date_range")
			return
		}
	}
	if req.FutureRangeStart != nil {
		s := strings.TrimSpace(*req.FutureRangeStart)
		if s != "" {
			if _, err := time.Parse("2006-01-02", s); err != nil {
				h.writeError(w, http.StatusBadRequest, "future_range_start must be YYYY-MM-DD")
				return
			}
		}
		set("future_range_start", nullableString(s))
	}
	if req.FutureRangeEnd != nil {
		s := strings.TrimSpace(*req.FutureRangeEnd)
		if s != "" {
			if _, err := time.Parse("2006-01-02", s); err != nil {
				h.writeError(w, http.StatusBadRequest, "future_range_end must be YYYY-MM-DD")
				return
			}
		}
		set("future_range_end", nullableString(s))
	}
	if req.CalendarEventTitle != nil {
		s := strings.TrimSpace(*req.CalendarEventTitle)
		if len(s) > 200 {
			h.writeError(w, http.StatusBadRequest, "calendar_event_title must be 200 characters or fewer")
			return
		}
		set("calendar_event_title", nullableString(s))
	}
	if req.RedirectURL != nil {
		s := strings.TrimSpace(*req.RedirectURL)
		if s != "" {
			u, err := url.ParseRequestURI(s)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				h.writeError(w, http.StatusBadRequest, "redirect_url must be a valid http or https URL")
				return
			}
		}
		set("redirect_url", nullableString(s))
	}
	if req.ReplyTo != nil {
		s := strings.TrimSpace(*req.ReplyTo)
		if s != "" {
			a, err := mail.ParseAddress(s)
			if err != nil || a.Address == "" {
				h.writeError(w, http.StatusBadRequest, "reply_to must be a valid email address")
				return
			}
			s = a.Address
		}
		set("reply_to", nullableString(s))
	}
	if req.DisableCancel != nil {
		set("disable_cancel", *req.DisableCancel)
	}
	if req.DisableReschedule != nil {
		set("disable_reschedule", *req.DisableReschedule)
	}
	if req.MaxReschedules != nil {
		if *req.MaxReschedules < 0 || *req.MaxReschedules > 1000 {
			h.writeError(w, http.StatusBadRequest, "max_reschedules must be between 0 (unlimited) and 1000")
			return
		}
		set("max_reschedules", *req.MaxReschedules)
	}
	if req.RequireCancelReason != nil {
		switch *req.RequireCancelReason {
		case "none", "optional", "required", "both", "host_only", "attendee_only":
			set("require_cancel_reason", *req.RequireCancelReason)
		default:
			h.writeError(w, http.StatusBadRequest, "require_cancel_reason must be none, optional, required, both, host_only, or attendee_only")
			return
		}
	}
	if req.AllowReschedulePast != nil {
		set("allow_reschedule_past", *req.AllowReschedulePast)
	}
	if req.HideNotesInCalendar != nil {
		set("hide_notes_in_calendar", *req.HideNotesInCalendar)
	}
	if req.HideCalendarEventDetails != nil {
		set("hide_calendar_event_details", *req.HideCalendarEventDetails)
	}
	if req.RequiresConfirmation != nil {
		set("requires_confirmation", *req.RequiresConfirmation)
	}
	if req.ConfirmMode != nil {
		switch *req.ConfirmMode {
		case "always", "under_notice", "free_email":
			set("confirm_mode", *req.ConfirmMode)
		default:
			h.writeError(w, http.StatusBadRequest, "confirm_mode must be always, under_notice, or free_email")
			return
		}
	}
	if req.ConfirmNoticeMinutes != nil {
		if *req.ConfirmNoticeMinutes < 0 {
			h.writeError(w, http.StatusBadRequest, "confirm_notice_minutes cannot be negative")
			return
		}
		set("confirm_notice_minutes", *req.ConfirmNoticeMinutes)
	}
	if req.UnconfirmedBlocksSlots != nil {
		set("unconfirmed_blocks_slots", *req.UnconfirmedBlocksSlots)
	}
	if req.RequireEmailVerification != nil {
		set("require_email_verification", *req.RequireEmailVerification)
	}
	if req.AllowMultipleDurations != nil {
		set("allow_multiple_durations", *req.AllowMultipleDurations)
	}
	if req.DurationOptions != nil {
		seen := map[int]bool{}
		clean := make([]int, 0, len(req.DurationOptions))
		for _, d := range req.DurationOptions {
			if d <= 0 || d > 480 {
				h.writeError(w, http.StatusBadRequest, "duration_options entries must be between 1 and 480 minutes")
				return
			}
			if !seen[d] {
				seen[d] = true
				clean = append(clean, d)
			}
		}
		b, _ := json.Marshal(clean)
		set("duration_options", string(b))
	}
	if req.LocationOptions != nil {
		if len(req.LocationOptions) > 20 {
			h.writeError(w, 400, "at most 20 additional locations are allowed")
			return
		}
		clean := make([]LocationOption, 0, len(req.LocationOptions))
		for _, opt := range req.LocationOptions {
			opt.Type = strings.TrimSpace(opt.Type)
			opt.Value = strings.TrimSpace(opt.Value)
			switch opt.Type {
			case "google_meet", "teams", "zoom", "livekit", "link", "in_person", "phone", "attendee_phone":
			default:
				h.writeError(w, http.StatusBadRequest, "invalid location_options type "+opt.Type)
				return
			}
			clean = append(clean, opt)
		}
		req.LocationOptions = clean
		b, _ := json.Marshal(clean)
		set("location_options", string(b))
	}
	if req.DestinationCalendarID != nil {
		set("destination_calendar_id", strings.TrimSpace(*req.DestinationCalendarID))
	}
	if req.OptimizedSlots != nil {
		v := 0
		if *req.OptimizedSlots {
			v = 1
		}
		set("optimized_slots", v)
	}
	if req.BookingFormConfig != nil {
		set("booking_form_config", *req.BookingFormConfig)
	}
	if req.ScheduleID != nil {
		sid := strings.TrimSpace(*req.ScheduleID)
		if sid == "" {
			set("schedule_id", nil)
		} else {
			var exists int
			if err := h.db.QueryRowContext(r.Context(),
				`SELECT 1 FROM availability_schedules WHERE id = ? AND user_id = ?`, sid, user.ID).Scan(&exists); err != nil {
				h.writeError(w, http.StatusBadRequest, "invalid schedule_id")
				return
			}
			set("schedule_id", sid)
		}
	}
	if req.PriceCents != nil {
		if *req.PriceCents < 0 {
			h.writeError(w, http.StatusBadRequest, "price_cents cannot be negative (0 = free)")
			return
		}
		// A price is only bookable once payments are configured — block the footgun of a
		// paid event type that no one can actually book.
		if *req.PriceCents > 0 && h.getStripe() == nil {
			h.writeError(w, http.StatusBadRequest, "connect Stripe in Settings → Payments before setting a price")
			return
		}
		set("price_cents", *req.PriceCents)
	}
	if req.Currency != nil {
		cur := strings.ToLower(strings.TrimSpace(*req.Currency))
		if len(cur) != 3 {
			h.writeError(w, http.StatusBadRequest, "currency must be a 3-letter ISO 4217 code")
			return
		}
		set("currency", cur)
	}
	if req.IsActive != nil {
		v := 0
		if *req.IsActive {
			v = 1
		}
		set("is_active", v)
	}
	if req.IsPublic != nil {
		v := 0
		if *req.IsPublic {
			v = 1
		}
		set("is_public", v)
	}
	if req.AllowPhoneCall != nil {
		set("allow_phone_call", *req.AllowPhoneCall)
	}
	if req.ShowTakenSlots != nil {
		v := 0
		if *req.ShowTakenSlots {
			v = 1
		}
		set("show_taken_slots", v)
	}
	var newInviteDelivery string
	if req.InviteDelivery != nil {
		mode, ok := normalizeInviteDelivery(*req.InviteDelivery)
		if !ok {
			h.writeError(w, http.StatusBadRequest, "invite_delivery must be 'calendar', 'calnode' or 'none'")
			return
		}
		newInviteDelivery = mode
	}
	if req.Archived != nil {
		if *req.Archived {
			// strftime literal (no bound value) — matches the DB's timestamp format;
			// also force is_active off so the archived type stops taking bookings.
			setClauses = append(setClauses, "archived_at = strftime('%Y-%m-%dT%H:%M:%fZ','now')")
			set("is_active", 0)
		} else {
			setClauses = append(setClauses, "archived_at = NULL")
		}
	}
	const maxMsgLen = 2000
	if req.MsgConfirmation != nil {
		if len(*req.MsgConfirmation) > maxMsgLen {
			h.writeError(w, http.StatusBadRequest, "msg_confirmation exceeds 2000 characters")
			return
		}
		set("msg_confirmation", nullableString(*req.MsgConfirmation))
	}
	if req.MsgCancellation != nil {
		if len(*req.MsgCancellation) > maxMsgLen {
			h.writeError(w, http.StatusBadRequest, "msg_cancellation exceeds 2000 characters")
			return
		}
		set("msg_cancellation", nullableString(*req.MsgCancellation))
	}
	if req.MsgReschedule != nil {
		if len(*req.MsgReschedule) > maxMsgLen {
			h.writeError(w, http.StatusBadRequest, "msg_reschedule exceeds 2000 characters")
			return
		}
		set("msg_reschedule", nullableString(*req.MsgReschedule))
	}
	if req.MsgReminder != nil {
		if len(*req.MsgReminder) > maxMsgLen {
			h.writeError(w, http.StatusBadRequest, "msg_reminder exceeds 2000 characters")
			return
		}
		set("msg_reminder", nullableString(*req.MsgReminder))
	}
	if req.MsgGreeting != nil {
		if len(*req.MsgGreeting) > maxMsgLen {
			h.writeError(w, http.StatusBadRequest, "msg_greeting exceeds 2000 characters")
			return
		}
		set("msg_greeting", nullableString(*req.MsgGreeting))
	}
	const maxSubjLen = 200
	for _, s := range []struct {
		col string
		val *string
	}{
		{"subj_confirmation", req.SubjConfirmation},
		{"subj_cancellation", req.SubjCancellation},
		{"subj_reschedule", req.SubjReschedule},
		{"subj_reminder", req.SubjReminder},
	} {
		if s.val == nil {
			continue
		}
		if len(*s.val) > maxSubjLen {
			h.writeError(w, http.StatusBadRequest, s.col+" exceeds 200 characters")
			return
		}
		set(s.col, nullableString(strings.TrimSpace(*s.val)))
	}
	for _, htm := range []struct {
		col string
		val *string
	}{
		{"html_confirmation", req.HTMLConfirmation},
		{"html_cancellation", req.HTMLCancellation},
		{"html_reschedule", req.HTMLReschedule},
		{"html_reminder", req.HTMLReminder},
	} {
		if htm.val == nil {
			continue
		}
		trimmed := strings.TrimSpace(*htm.val)
		if trimmed == "" {
			set(htm.col, nil)
			continue
		}
		cleaned, err := mailer.SanitizeAndValidateEmailHTML(trimmed)
		if err != nil {
			h.writeError(w, http.StatusBadRequest, htm.col+": "+err.Error())
			return
		}
		set(htm.col, cleaned)
	}

	// Look up the event type ID, owner + current location (needed for reminder upsert,
	// to verify the caller may edit it, and to validate the effective online-meeting
	// location below).
	var etID, ownerID, curLocType, curLocVal, curInviteDelivery, curRoutingMode string
	var curTeamID sql.NullString
	var curLocOptions string
	err := h.db.QueryRowContext(r.Context(),
		`SELECT id, user_id, location_type, COALESCE(location_value, ''), invite_delivery, routing_mode, team_id, COALESCE(location_options,'[]') FROM event_types WHERE slug = ?`, slug).
		Scan(&etID, &ownerID, &curLocType, &curLocVal, &curInviteDelivery, &curRoutingMode, &curTeamID, &curLocOptions)
	if err == sql.ErrNoRows {
		h.writeError(w, http.StatusNotFound, "event type not found")
		return
	}
	if err != nil {
		h.logger.ErrorContext(r.Context(), "patch event type: lookup id", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	canEdit := canManageEventType(user, ownerID)
	if !canEdit && curTeamID.Valid && curTeamID.String != "" {
		if ok, err := h.canManageTeam(r.Context(), user, curTeamID.String); err == nil && ok {
			canEdit = true
		}
	}
	if !canEdit {
		h.writeError(w, http.StatusNotFound, "event type not found")
		return
	}

	effTeamID := curTeamID.String
	if req.TeamID != nil {
		tid := strings.TrimSpace(*req.TeamID)
		if tid != curTeamID.String && user.Permissions != nil {
			permission := "team_event_types.create"
			if tid == "" {
				permission = "event_types.create"
			}
			if !user.Permissions.Has(permission) || (tid == "" && ownerID != user.ID && user.Permissions["event_types.update"] != "all") {
				h.writeError(w, http.StatusForbidden, "destination event creation permission required")
				return
			}
			if tid != "" && user.Permissions[permission] != "all" {
				var member int
				if h.db.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM team_members WHERE team_id=? AND user_id=?`, tid, user.ID).Scan(&member) != nil || member == 0 {
					h.writeError(w, http.StatusForbidden, "destination team is outside the connection scope")
					return
				}
			}
		}
		if tid == "" {
			set("team_id", nil)
			effTeamID = ""
		} else {
			var teamExists int
			if err := h.db.QueryRowContext(r.Context(), `SELECT 1 FROM teams WHERE id = ?`, tid).Scan(&teamExists); err == sql.ErrNoRows {
				h.writeError(w, http.StatusBadRequest, "team not found")
				return
			} else if err != nil {
				h.logger.ErrorContext(r.Context(), "patch event type: team lookup", "error", err)
				h.writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			allowed, err := h.canManageTeam(r.Context(), user, tid)
			if err != nil {
				h.logger.ErrorContext(r.Context(), "patch event type: team auth", "error", err)
				h.writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			if !allowed {
				h.writeError(w, http.StatusForbidden, "admin or team head access required")
				return
			}
			set("team_id", tid)
			effTeamID = tid
		}
	}
	effRouting := curRoutingMode
	if req.RoutingMode != nil {
		effRouting = *req.RoutingMode
	}
	if effTeamID != "" && effRouting == "fixed" {
		if req.RoutingMode != nil {
			h.writeError(w, http.StatusBadRequest, "team event types must use collective or round_robin routing")
			return
		}
		set("routing_mode", "collective")
	}

	// Validate the location only when this patch actually CHANGES it, comparing what
	// will be in effect against what is stored - not merely when the request mentions
	// the fields.
	//
	// "Mentions" was the old test, and the editor mentions them on every save: it submits
	// the whole form, so validation ran against fields the operator had not touched. Any
	// event type already holding a location the current rules reject was therefore
	// unsaveable from the UI, whatever you were actually trying to edit, with an error
	// about a meeting URL you never went near. Rows reach that state legitimately - a
	// create that defaulted the location before smartDefaultLocation was fixed, a
	// provider disconnected since, a duplicate that inherited it (#22), or the demo seed.
	//
	// This is the general form of the rule CLAUDE.md records for the slot-interval floor:
	// a stored value the editor cannot re-submit locks the operator out of every other
	// field. Editing the location still validates, so the state is fixable, and there is
	// no path that writes a NEW invalid value.
	effLocType := curLocType
	if req.LocationType != nil {
		effLocType = *req.LocationType
	}
	effLocVal := curLocVal
	if req.LocationValue != nil {
		effLocVal = *req.LocationValue
	}
	//
	// Validated against the event type's OWNER, not the caller, so an admin edit applies
	// the same rule the owner's own edit always has and the admin's connections prove
	// nothing. A Meet, Teams or Zoom link is minted at booking time by the PRIMARY host's
	// account (mintMeetingLink), i.e. the event type's host, which need not be the owner: the
	// host list can exclude them, and round-robin or collective pick among several. This
	// check does not look at the hosts.
	if effLocType != curLocType || effLocVal != curLocVal {
		if err := h.validateLocation(r.Context(), ownerID, effLocType, &effLocVal); err != nil {
			h.writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	if req.LocationOptions != nil {
		var prior []LocationOption
		_ = json.Unmarshal([]byte(curLocOptions), &prior)
		existing := map[LocationOption]bool{}
		for _, option := range eventLocations(curLocType, curLocVal, prior) {
			existing[option] = true
		}
		for _, option := range req.LocationOptions {
			if existing[option] {
				continue
			}
			if err := h.validateLocation(r.Context(), ownerID, option.Type, &option.Value); err != nil {
				h.writeError(w, 400, err.Error())
				return
			}
		}
	}

	// Same on-change rule for invite delivery: switching to Calnode-sent invites needs a
	// working email sender (the invite IS an email), but an event type already set that
	// way stays saveable if email is later removed - that is fixed in Settings → Email.
	if newInviteDelivery != "" && newInviteDelivery != curInviteDelivery {
		if newInviteDelivery == booking.InviteByCalnode && !h.inviteSenderReady(r.Context()) {
			h.writeError(w, http.StatusBadRequest, errInviteSenderMissing.Error())
			return
		}
		set("invite_delivery", newInviteDelivery)
	}

	// The slug is the public booking URL, so renaming one that is already in circulation
	// breaks every link to it: an invitation in somebody's inbox, a page embedding the
	// widget, a QR code on a card. It is allowed only while the event type has no
	// bookings, which is exactly the case that needs it - a fresh duplicate arrives as
	// "<slug>-copy" and there is otherwise no way to give it a real name (#22).
	//
	// "No bookings" rather than "not yet active": a link can be shared before anyone
	// books, but a booking is the first evidence the URL actually reached someone, and it
	// is the check we can make honestly. Cancelled ones count - the manage link in that
	// booker's confirmation email still resolves through the slug.
	effectiveSlug := slug
	if req.Slug != nil {
		newSlug := slugify(*req.Slug)
		if newSlug == "" {
			h.writeError(w, http.StatusBadRequest,
				"slug cannot be empty (letters and digits only, joined by hyphens)")
			return
		}
		if newSlug != slug {
			var bookings int
			if err := h.db.QueryRowContext(r.Context(),
				`SELECT COUNT(*) FROM bookings WHERE event_type_id = ?`, etID).Scan(&bookings); err != nil {
				h.logger.ErrorContext(r.Context(), "patch event type: count bookings", "error", err)
				h.writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			if bookings > 0 {
				h.writeError(w, http.StatusConflict,
					"cannot change the slug of an event type that already has bookings - "+
						"its booking links are already in circulation")
				return
			}
			set("slug", newSlug)
			effectiveSlug = newSlug
		}
	}

	// Apply the event_types UPDATE if there are scalar fields to change.
	if len(setClauses) > 0 {
		args = append(args, etID)
		res, err := h.db.ExecContext(r.Context(),
			"UPDATE event_types SET "+strings.Join(setClauses, ", ")+" WHERE id = ?", // #nosec G202 -- setClauses is built by set()/the literal col list above; every column name is a hardcoded string, every value is bound via args...
			args...)
		if err != nil {
			if db.IsUniqueViolation(err) {
				h.writeError(w, http.StatusConflict, "slug already in use")
				return
			}
			if db.IsCheckViolation(err) {
				h.writeError(w, http.StatusBadRequest, "invalid location_type or routing_mode value")
				return
			}
			h.logger.ErrorContext(r.Context(), "patch event type", "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			h.writeError(w, http.StatusNotFound, "event type not found")
			return
		}
	}

	// Replace the reminders list atomically if the caller sent it.
	if req.Reminders != nil {
		if err := h.replaceReminders(r.Context(), etID, req.Reminders); err != nil {
			h.logger.ErrorContext(r.Context(), "patch event type: replace reminders", "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}

	// effectiveSlug, not slug: a rename above moved the row out from under the name this
	// request arrived on, and re-reading by that name would 404 a patch that succeeded.
	row := h.db.QueryRowContext(r.Context(), selectETCols+" WHERE slug = ?", effectiveSlug)
	et, err := scanEventType(row)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "fetch patched event type", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := h.loadReminders(r.Context(), etID, et); err != nil {
		h.logger.ErrorContext(r.Context(), "fetch patched event type: load reminders", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	et.setOwnership(user, ownerID)
	h.logForeignEventTypeChange(r.Context(), "update", etID, ownerID, user)
	h.setEventTypeCapabilities(r.Context(), user, et)
	h.writeJSON(w, http.StatusOK, et)
}

// nullableString converts an empty string to nil (NULL in SQLite) so clearing a
// custom note stores NULL rather than an empty string.
func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// replaceReminders deletes all existing reminder rows for etID and inserts newHours.
func (h *Handler) replaceReminders(ctx context.Context, etID string, newHours []int) error {
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM event_type_reminders WHERE event_type_id = ?`, etID); err != nil {
		return err
	}
	for _, hb := range newHours {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO event_type_reminders (id, event_type_id, hours_before) VALUES (?, ?, ?)`,
			uid.New(), etID, hb); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteEventType handles DELETE /v1/event-types/{slug}.
func (h *Handler) DeleteEventType(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	etID, ownerID := h.eventTypeForEditor(w, r, r.PathValue("slug"), user)
	if etID == "" {
		return
	}

	res, err := h.db.ExecContext(r.Context(), `DELETE FROM event_types WHERE id = ?`, etID)
	if err != nil {
		if db.IsForeignKeyViolation(err) {
			h.writeError(w, http.StatusConflict, "this event type has bookings in its history (including cancelled ones) and can't be deleted — deactivate it instead")
			return
		}
		h.logger.ErrorContext(r.Context(), "delete event type", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		h.writeError(w, http.StatusNotFound, "event type not found")
		return
	}
	h.logForeignEventTypeChange(r.Context(), "delete", etID, ownerID, user)
	w.WriteHeader(http.StatusNoContent)
}

// ListConnectedCalendars handles GET /v1/calendar/calendars (auth required).
// Returns the authenticated user's connected calendars for per-event destination selection.
func (h *Handler) ListConnectedCalendars(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	type calItem struct {
		CalendarID    string `json:"calendar_id"`
		Name          string `json:"name"`
		Provider      string `json:"provider"`
		AccountEmail  string `json:"account_email"`
		IsDestination bool   `json:"is_destination"`
	}
	rows, err := h.db.QueryContext(r.Context(), `
		SELECT calendar_id, COALESCE(name, calendar_id), provider, COALESCE(account_email, ''), is_destination
		FROM connection_calendars
		WHERE user_id = ?
		ORDER BY is_destination DESC, provider, account_email, name`, user.ID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list connected calendars", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer rows.Close()

	items := []calItem{}
	for rows.Next() {
		var c calItem
		var isDest int
		if err := rows.Scan(&c.CalendarID, &c.Name, &c.Provider, &c.AccountEmail, &isDest); err != nil {
			h.logger.ErrorContext(r.Context(), "scan connected calendar", "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		c.IsDestination = isDest != 0
		items = append(items, c)
	}
	if err := rows.Err(); err != nil {
		h.logger.ErrorContext(r.Context(), "list connected calendars rows", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// Keep permission affordances consistent on reads and mutation responses.
func (h *Handler) setEventTypeCapabilities(ctx context.Context, user AuthUser, et *eventTypeJSON) {
	if user.Permissions == nil {
		return
	}
	et.CanGenerateLinks = access.EventActionAllowed(ctx, h.db, user.ID, user.Permissions, "links", et.ID)
	et.CanOfferCustomTimes = access.EventActionAllowed(ctx, h.db, user.ID, user.Permissions, "custom_times", et.ID)
	et.CanEdit = access.EventActionAllowed(ctx, h.db, user.ID, user.Permissions, "update", et.ID)
}
