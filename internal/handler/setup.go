package handler

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/calnode/calnode/internal/db"
	"github.com/calnode/calnode/internal/uid"
)

// Setup handles POST /v1/setup — creates the first user and API key.
// Returns 409 if the workspace is already configured.
func (h *Handler) Setup(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var req struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Timezone string `json:"timezone"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if req.Name == "" || req.Email == "" {
		h.writeError(w, http.StatusBadRequest, "name and email are required")
		return
	}
	if req.Timezone == "" {
		req.Timezone = "UTC"
	}
	if _, err := time.LoadLocation(req.Timezone); err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid timezone: "+req.Timezone)
		return
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		h.logger.ErrorContext(r.Context(), "setup: rand", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	plainKey := "cno_" + hex.EncodeToString(raw)
	keyHash := hashAPIKey(plainKey)

	userID := uid.New()
	keyID := uid.New()
	now := time.Now().UTC().Format(time.RFC3339Nano)

	// Begin the transaction before the existence check so that the check and
	// the inserts are atomic. With the single-connection pool, BeginTx
	// serialises all Setup callers at the DB level.
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "setup: begin tx", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback() //nolint:errcheck

	var count int
	if err := tx.QueryRowContext(r.Context(), `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		h.logger.ErrorContext(r.Context(), "setup: count users", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if count > 0 {
		h.writeError(w, http.StatusConflict, "workspace already configured")
		return
	}

	// The first user is the workspace owner (and therefore an admin).
	if _, err := tx.ExecContext(r.Context(), `
		INSERT INTO users (id, email, name, iana_timezone, is_admin, is_owner)
		VALUES (?, ?, ?, ?, 1, 1)`,
		userID, req.Email, req.Name, req.Timezone); err != nil {
		h.logger.ErrorContext(r.Context(), "setup: insert user", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if _, err := tx.ExecContext(r.Context(), `
		INSERT INTO api_keys (id, user_id, name, key_hash, created_at)
		VALUES (?, ?, 'default', ?, ?)`,
		keyID, userID, keyHash, now); err != nil {
		h.logger.ErrorContext(r.Context(), "setup: insert api key", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if err := tx.Commit(); err != nil {
		h.logger.ErrorContext(r.Context(), "setup: commit", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	h.writeJSON(w, http.StatusCreated, map[string]any{
		"api_key": plainKey,
		"user_id": userID,
		"note":    "save this API key — it will not be shown again",
	})
}

// GetMe handles GET /v1/users/me.
func (h *Handler) GetMe(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	var accent, scheduledTZ, tzEffectiveAt string
	var handleOut sql.NullString
	if err := h.db.QueryRowContext(r.Context(), `SELECT booking_accent, handle, scheduled_timezone, timezone_effective_at FROM users WHERE id = ?`, user.ID).Scan(&accent, &handleOut, &scheduledTZ, &tzEffectiveAt); err != nil {
		h.writeError(w, http.StatusInternalServerError, "could not load profile")
		return
	}
	out := map[string]any{
		"permissions":           user.Permissions,
		"public_base_url":       h.publicURL(),
		"booking_accent":        accent,
		"handle":                handleOut.String,
		"id":                    user.ID,
		"email":                 user.Email,
		"name":                  user.Name,
		"timezone":              user.IANATZ,
		"scheduled_timezone":    scheduledTZ,
		"timezone_effective_at": tzEffectiveAt,
		"time_format":           user.TimeFormat,
		"week_start":            user.WeekStart,
		"date_format":           user.DateFormat,
		"is_admin":              user.IsAdmin,
		"is_owner":              user.IsOwner || user.InstanceOwner,
		"role":                  user.Role(),
		"custom_role_id":        user.CustomRoleID,
		"custom_role_name":      user.CustomRoleName,
		"can_impersonate":       user.CanImpersonate,
		"impersonating":         user.ImpersonatorID != "",
		// Notification preferences
		"notify_confirmation":    user.NotifyConfirmation,
		"notify_cancellation":    user.NotifyCancellation,
		"notify_reschedule":      user.NotifyReschedule,
		"notify_reminder":        user.NotifyReminder,
		"notify_host_booking":    user.NotifyHostBooking,
		"notify_host_cancel":     user.NotifyHostCancel,
		"notify_host_reschedule": user.NotifyHostReschedule,
	}
	if user.InstanceAdmin || user.IsAdmin {
		var recover bool
		_ = h.db.QueryRowContext(r.Context(), `SELECT ownership_recovery_enabled=1 AND NOT EXISTS(SELECT 1 FROM users WHERE is_owner=1) FROM server_settings WHERE id=1`).Scan(&recover)
		out["can_claim_ownership"] = recover
	}
	if user.AvatarURL != "" {
		out["avatar_url"] = user.AvatarURL
	}
	if user.ImpersonatorID != "" {
		var impName, impEmail string
		if err := h.db.QueryRowContext(r.Context(),
			`SELECT name, email FROM users WHERE id = ?`, user.ImpersonatorID).Scan(&impName, &impEmail); err == nil {
			out["impersonator_name"] = impName
			out["impersonator_email"] = impEmail
		}
	}
	h.writeJSON(w, http.StatusOK, out)
}

// PatchMe handles PATCH /v1/users/me — updates timezone, time_format, week_start, date_format, and notification prefs.
func (h *Handler) PatchMe(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)

	var req struct {
		Name                 *string `json:"name"`
		Handle               *string `json:"handle"`
		BookingAccent        *string `json:"booking_accent"`
		Timezone             *string `json:"timezone"`
		ScheduledTimezone    *string `json:"scheduled_timezone"`
		TimezoneEffectiveAt  *string `json:"timezone_effective_at"`
		TimeFormat           *string `json:"time_format"`
		WeekStart            *int    `json:"week_start"`
		DateFormat           *string `json:"date_format"`
		NotifyConfirmation   *bool   `json:"notify_confirmation"`
		NotifyCancellation   *bool   `json:"notify_cancellation"`
		NotifyReschedule     *bool   `json:"notify_reschedule"`
		NotifyReminder       *bool   `json:"notify_reminder"`
		NotifyHostBooking    *bool   `json:"notify_host_booking"`
		NotifyHostCancel     *bool   `json:"notify_host_cancel"`
		NotifyHostReschedule *bool   `json:"notify_host_reschedule"`
	}
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if user.ImpersonatorID != "" {
		// The shared profile permission also covers credential/security handlers.
		// Only this endpoint's explicit non-security fields may be edited on
		// another user's behalf, including when a browser submits its full form.
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			h.writeError(w, http.StatusBadRequest, "invalid profile")
			return
		}
		for key := range fields {
			switch key {
			case "name", "handle", "booking_accent", "timezone", "scheduled_timezone", "timezone_effective_at", "time_format", "week_start", "date_format",
				"notify_confirmation", "notify_cancellation", "notify_reschedule", "notify_reminder", "notify_host_booking", "notify_host_cancel", "notify_host_reschedule":
			default:
				h.writeError(w, http.StatusForbidden, "exit impersonation before changing credentials, connections, or security settings")
				return
			}
		}
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	var accent, scheduledTZ, tzEffectiveAt string
	var handle sql.NullString
	if err := h.db.QueryRowContext(r.Context(), `SELECT booking_accent, handle, scheduled_timezone, timezone_effective_at FROM users WHERE id = ?`, user.ID).Scan(&accent, &handle, &scheduledTZ, &tzEffectiveAt); err != nil {
		h.writeError(w, http.StatusInternalServerError, "could not load profile")
		return
	}
	if req.BookingAccent != nil {
		if !regexp.MustCompile(`^#[0-9a-fA-F]{6}$`).MatchString(*req.BookingAccent) {
			h.writeError(w, http.StatusBadRequest, "booking_accent must be a six-digit hex color")
			return
		}
		accent = strings.ToLower(*req.BookingAccent)
	}
	current := struct {
		Name                 string
		Timezone             string
		TimeFormat           string
		WeekStart            int
		DateFormat           string
		NotifyConfirmation   bool
		NotifyCancellation   bool
		NotifyReschedule     bool
		NotifyReminder       bool
		NotifyHostBooking    bool
		NotifyHostCancel     bool
		NotifyHostReschedule bool
	}{
		user.Name, user.IANATZ, user.TimeFormat, user.WeekStart, user.DateFormat,
		user.NotifyConfirmation, user.NotifyCancellation, user.NotifyReschedule, user.NotifyReminder,
		user.NotifyHostBooking, user.NotifyHostCancel, user.NotifyHostReschedule,
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			h.writeError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		if len(name) > 200 {
			h.writeError(w, http.StatusBadRequest, "name is too long (max 200 characters)")
			return
		}
		current.Name = name
	}
	// Public booking handle for /u/{handle}. Normalised like team slugs; empty
	// clears it (no page). Lives under /u/ so no reserved-word list is needed.
	if req.Handle != nil {
		trimmed := strings.TrimSpace(*req.Handle)
		if trimmed == "" {
			handle = sql.NullString{}
		} else {
			slug := slugify(trimmed)
			if slug == "" {
				h.writeError(w, http.StatusBadRequest, "handle must contain letters or numbers")
				return
			}
			if len(slug) > 50 {
				h.writeError(w, http.StatusBadRequest, "handle is too long (max 50 characters)")
				return
			}
			var taken int
			if err := h.db.QueryRowContext(r.Context(),
				`SELECT COUNT(*) FROM users WHERE handle = ? AND id != ?`, slug, user.ID).Scan(&taken); err != nil {
				h.logger.ErrorContext(r.Context(), "patch me: handle check", "error", err)
				h.writeError(w, http.StatusInternalServerError, "internal error")
				return
			}
			if taken > 0 {
				h.writeError(w, http.StatusConflict, "handle is already in use")
				return
			}
			handle = sql.NullString{String: slug, Valid: true}
		}
	}
	if req.Timezone != nil {
		if _, err := time.LoadLocation(*req.Timezone); err != nil {
			h.writeError(w, http.StatusBadRequest, "invalid timezone: "+*req.Timezone)
			return
		}
		current.Timezone = *req.Timezone
	}
	if req.ScheduledTimezone != nil {
		stz := strings.TrimSpace(*req.ScheduledTimezone)
		if stz == "" {
			scheduledTZ = ""
			tzEffectiveAt = ""
		} else {
			if _, err := time.LoadLocation(stz); err != nil {
				h.writeError(w, http.StatusBadRequest, "invalid scheduled_timezone: "+stz)
				return
			}
			eff := ""
			if req.TimezoneEffectiveAt != nil {
				eff = strings.TrimSpace(*req.TimezoneEffectiveAt)
			}
			if eff == "" {
				h.writeError(w, http.StatusBadRequest, "timezone_effective_at is required when scheduled_timezone is set")
				return
			}
			parsedEff, err := time.Parse(time.RFC3339, eff)
			if err != nil {
				h.writeError(w, http.StatusBadRequest, "timezone_effective_at must be RFC3339")
				return
			}
			scheduledTZ = stz
			tzEffectiveAt = parsedEff.UTC().Format(time.RFC3339)
		}
	}
	if req.TimeFormat != nil {
		if *req.TimeFormat != "12h" && *req.TimeFormat != "24h" {
			h.writeError(w, http.StatusBadRequest, "time_format must be '12h' or '24h'")
			return
		}
		current.TimeFormat = *req.TimeFormat
	}
	if req.WeekStart != nil {
		if *req.WeekStart < 0 || *req.WeekStart > 6 {
			h.writeError(w, http.StatusBadRequest, "week_start must be 0 (Sunday) through 6 (Saturday)")
			return
		}
		current.WeekStart = *req.WeekStart
	}
	if req.DateFormat != nil {
		switch *req.DateFormat {
		case "dmy", "mdy", "ymd":
			current.DateFormat = *req.DateFormat
		default:
			h.writeError(w, http.StatusBadRequest, "date_format must be 'dmy', 'mdy', or 'ymd'")
			return
		}
	}
	if req.NotifyConfirmation != nil {
		current.NotifyConfirmation = *req.NotifyConfirmation
	}
	if req.NotifyCancellation != nil {
		current.NotifyCancellation = *req.NotifyCancellation
	}
	if req.NotifyReschedule != nil {
		current.NotifyReschedule = *req.NotifyReschedule
	}
	if req.NotifyReminder != nil {
		current.NotifyReminder = *req.NotifyReminder
	}
	if req.NotifyHostBooking != nil {
		current.NotifyHostBooking = *req.NotifyHostBooking
	}
	if req.NotifyHostCancel != nil {
		current.NotifyHostCancel = *req.NotifyHostCancel
	}
	if req.NotifyHostReschedule != nil {
		current.NotifyHostReschedule = *req.NotifyHostReschedule
	}

	boolToInt := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}

	if _, err := h.db.ExecContext(r.Context(), `
		UPDATE users SET
			booking_accent = ?, handle = ?, name = ?, iana_timezone = ?, scheduled_timezone = ?, timezone_effective_at = ?, time_format = ?, week_start = ?, date_format = ?,
			notify_confirmation = ?, notify_cancellation = ?, notify_reschedule = ?, notify_reminder = ?,
			notify_host_booking = ?, notify_host_cancel = ?, notify_host_reschedule = ?
		WHERE id = ?`,
		accent, handle, current.Name, current.Timezone, scheduledTZ, tzEffectiveAt, current.TimeFormat, current.WeekStart, current.DateFormat,
		boolToInt(current.NotifyConfirmation), boolToInt(current.NotifyCancellation),
		boolToInt(current.NotifyReschedule), boolToInt(current.NotifyReminder),
		boolToInt(current.NotifyHostBooking), boolToInt(current.NotifyHostCancel),
		boolToInt(current.NotifyHostReschedule),
		user.ID); err != nil {
		if db.IsUniqueViolation(err) {
			// Check-then-set race on the handle (or a legacy duplicate): the
			// index is the backstop so two users can never share a page.
			h.writeError(w, http.StatusConflict, "handle is already in use")
			return
		}
		h.logger.ErrorContext(r.Context(), "patch me", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if user.ImpersonatorID != "" {
		h.securityAudit(r.Context(), user.ImpersonatorID, "impersonation.profile.update", user.ID, map[string]string{
			"timezone_before": user.IANATZ, "timezone_after": current.Timezone,
		})
	}

	out := map[string]any{
		"public_base_url":       h.publicURL(),
		"booking_accent":        accent,
		"handle":                handle.String,
		"id":                    user.ID,
		"email":                 user.Email,
		"name":                  current.Name,
		"timezone":              current.Timezone,
		"scheduled_timezone":    scheduledTZ,
		"timezone_effective_at": tzEffectiveAt,
		"time_format":           current.TimeFormat,
		"week_start":            current.WeekStart,
		"date_format":           current.DateFormat,
		"is_admin":              user.IsAdmin,
		"is_owner":              user.IsOwner || user.InstanceOwner,
		"role":                  user.Role(),
		"custom_role_id":        user.CustomRoleID,
		"custom_role_name":      user.CustomRoleName,
		"can_impersonate":       user.CanImpersonate,
		"impersonating":         user.ImpersonatorID != "",
		// Notification preferences
		"notify_confirmation":    current.NotifyConfirmation,
		"notify_cancellation":    current.NotifyCancellation,
		"notify_reschedule":      current.NotifyReschedule,
		"notify_reminder":        current.NotifyReminder,
		"notify_host_booking":    current.NotifyHostBooking,
		"notify_host_cancel":     current.NotifyHostCancel,
		"notify_host_reschedule": current.NotifyHostReschedule,
	}
	if user.AvatarURL != "" {
		out["avatar_url"] = user.AvatarURL
	}
	if user.ImpersonatorID != "" {
		var impName, impEmail string
		if err := h.db.QueryRowContext(r.Context(),
			`SELECT name, email FROM users WHERE id = ?`, user.ImpersonatorID).Scan(&impName, &impEmail); err == nil {
			out["impersonator_name"] = impName
			out["impersonator_email"] = impEmail
		}
	}
	h.writeJSON(w, http.StatusOK, out)
}
