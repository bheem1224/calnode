package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/calnode/calnode/internal/access"
	"net/http"
	"sort"

	"github.com/calnode/calnode/internal/uid"
)

// EventHost is a resolved host of an event type (used by slot generation and
// booking-time assignment). Archived users are excluded by resolveEventTypeHosts.
type EventHost struct {
	UserID   string
	Role     string // required | rotation | optional
	Priority int
}

// resolveEventTypeHosts returns an event type's active (non-archived) hosts.
// Archived members are skipped so they're never offered or assigned.
func (h *Handler) resolveEventTypeHosts(ctx context.Context, eventTypeID string) ([]EventHost, error) {
	rows, err := h.db.QueryContext(ctx, `
		SELECT eth.user_id, eth.role, eth.priority
		FROM event_type_hosts eth
		JOIN users u ON u.id = eth.user_id
		WHERE eth.event_type_id = ? AND u.archived_at IS NULL
		ORDER BY eth.priority ASC, eth.user_id ASC`, eventTypeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EventHost
	for rows.Next() {
		var e EventHost
		if err := rows.Scan(&e.UserID, &e.Role, &e.Priority); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	if err = h.orderEventTypeHosts(ctx, eventTypeID, out); err != nil {
		return nil, err
	}
	return out, nil
}

// canManageEventType is the one rule for who may change an event type: its owner, or
// any admin (the instance owner is always an admin). Assigned hosts are not on the
// list - they see the event type read-only. Admins get every event type for the same
// reason they get every booking (§6): with only the owner able to edit, a shared
// round-robin event type owned by a shared account could be changed only by signing
// in as that account (discussion #155).
func canManageEventType(user AuthUser, ownerID string) bool {
	return ownerID == user.ID || user.IsAdmin
}

// eventTypeForEditor resolves an event type the caller may manage from its slug and
// returns its id and its owner's id. Returns "" (and writes the response) if there is
// no such event type or the caller may not manage it; both are a 404, as before, so a
// member cannot probe for slugs they have no access to.
//
// The owner id is what per-owner checks must use when an admin edits someone else's
// event type: location validation, for one, asks whether the OWNER's calendar or Zoom
// account can mint links, the same rule as when the owner edits it. At booking time a
// Meet, Teams or Zoom link is minted by the primary host's account, and the primary
// host need not be the owner.
func (h *Handler) eventTypeForEditor(w http.ResponseWriter, r *http.Request, slug string, user AuthUser) (id, ownerID string) {
	var teamID sql.NullString
	err := h.db.QueryRowContext(r.Context(),
		`SELECT id, user_id, team_id FROM event_types WHERE slug = ?`, slug).Scan(&id, &ownerID, &teamID)
	if errors.Is(err, sql.ErrNoRows) {
		h.writeError(w, http.StatusNotFound, "event type not found")
		return "", ""
	}
	if err != nil {
		h.logger.ErrorContext(r.Context(), "event type: resolve for editor", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return "", ""
	}
	canEdit := canManageEventType(user, ownerID)
	if !canEdit && teamID.Valid && teamID.String != "" {
		if ok, err := h.canManageTeam(r.Context(), user, teamID.String); err == nil && ok {
			canEdit = true
		}
	}
	if !canEdit {
		h.writeError(w, http.StatusNotFound, "event type not found")
		return "", ""
	}
	return id, ownerID
}

// Read endpoints must admit assigned hosts without granting configuration rights.
// All transports use the same live resource boundary as the main event endpoint.
func (h *Handler) eventTypeForViewer(w http.ResponseWriter, r *http.Request, slug string, user AuthUser) (id, ownerID string) {
	if !access.EventActionAllowed(r.Context(), h.db, user.ID, user.Permissions, "read", slug) {
		h.writeError(w, http.StatusNotFound, "event type not found")
		return "", ""
	}
	if err := h.db.QueryRowContext(r.Context(), `SELECT id,user_id FROM event_types WHERE slug=?`, slug).Scan(&id, &ownerID); err != nil {
		h.writeError(w, http.StatusNotFound, "event type not found")
		return "", ""
	}
	return id, ownerID
}

// logForeignEventTypeChange records a change an admin made to an event type they do
// not own. There is no audit table; this follows TransferEventType, which logs
// ownership changes the same way, so the line can be found next to it.
func (h *Handler) logForeignEventTypeChange(ctx context.Context, action, etID, ownerID string, actor AuthUser) {
	if ownerID == actor.ID {
		return
	}
	h.logger.InfoContext(ctx, "event type changed by admin",
		"action", action, "event_type_id", etID, "owner", ownerID, "actor", actor.ID)
}

// ListEventTypeHosts handles GET /v1/event-types/{slug}/hosts.
func (h *Handler) ListEventTypeHosts(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	etID, _ := h.eventTypeForViewer(w, r, r.PathValue("slug"), user)
	if etID == "" {
		return
	}
	h.writeEventTypeHosts(w, r, etID)
}

func (h *Handler) writeEventTypeHosts(w http.ResponseWriter, r *http.Request, etID string) {
	rows, err := h.db.QueryContext(r.Context(), `
		SELECT eth.user_id, u.name, u.email, COALESCE(u.avatar_url,''), eth.role, eth.priority, u.archived_at
		FROM event_type_hosts eth
		JOIN users u ON u.id = eth.user_id
		WHERE eth.event_type_id = ?
		ORDER BY eth.priority ASC, u.name ASC`, etID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "list event type hosts", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer rows.Close()

	type hostRow struct {
		UserID    string `json:"user_id"`
		Name      string `json:"name"`
		Email     string `json:"email"`
		AvatarURL string `json:"avatar_url,omitempty"`
		Role      string `json:"role"`
		Priority  int    `json:"priority"`
		Archived  bool   `json:"archived"`
	}
	out := []hostRow{}
	for rows.Next() {
		var hr hostRow
		var archivedAt sql.NullString
		if err := rows.Scan(&hr.UserID, &hr.Name, &hr.Email, &hr.AvatarURL, &hr.Role, &hr.Priority, &archivedAt); err != nil {
			continue
		}
		hr.Archived = archivedAt.Valid
		out = append(out, hr)
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

// SetEventTypeHosts handles PUT /v1/event-types/{slug}/hosts — replaces the
// entire host list. Body: {"hosts":[{"user_id","role","priority"}]}.
func (h *Handler) SetEventTypeHosts(w http.ResponseWriter, r *http.Request) {
	user, _ := userFromContext(r.Context())
	etID, ownerID := h.eventTypeForEditor(w, r, r.PathValue("slug"), user)
	if etID == "" {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req struct {
		Hosts []struct {
			UserID   string `json:"user_id"`
			Role     string `json:"role"`
			Priority int    `json:"priority"`
		} `json:"hosts"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	if len(req.Hosts) == 0 {
		h.writeError(w, http.StatusBadRequest, "an event type needs at least one host")
		return
	}

	// Validate roles and that there's at least one host who can actually take a
	// booking (a required or rotation host), so the event type is never bookable
	// with nobody to attend.
	seen := map[string]bool{}
	hasAttendee := false
	for _, hh := range req.Hosts {
		if hh.UserID == "" {
			h.writeError(w, http.StatusBadRequest, "each host needs a user_id")
			return
		}
		if seen[hh.UserID] {
			h.writeError(w, http.StatusBadRequest, "a member can only appear once in the host list")
			return
		}
		seen[hh.UserID] = true
		switch hh.Role {
		case "required", "rotation":
			hasAttendee = true
		case "optional":
		default:
			h.writeError(w, http.StatusBadRequest, "host role must be 'required', 'rotation', or 'optional'")
			return
		}
	}
	if !hasAttendee {
		h.writeError(w, http.StatusBadRequest, "at least one host must be required or in the rotation")
		return
	}

	for _, hh := range req.Hosts {
		if !canPublishForHost(r.Context(), h.db, user, etID, hh.UserID) {
			h.writeError(w, 403, "you may publish events only for yourself or a team you head")
			return
		}
	}
	var mode, kind, value, dest, optionsRaw string
	if err := h.db.QueryRowContext(r.Context(), `SELECT routing_mode,location_type,COALESCE(location_value,''),COALESCE(destination_calendar_id,''),COALESCE(location_options,'[]') FROM event_types WHERE id=?`, etID).Scan(&mode, &kind, &value, &dest, &optionsRaw); err != nil {
		h.writeError(w, 500, "could not load event")
		return
	}
	if mode == "collective" {
		if req.Hosts[0].Role != "required" {
			h.writeError(w, 400, "the organizer must be the first required host")
			return
		}
		for _, hh := range req.Hosts {
			if hh.Role == "rotation" {
				h.writeError(w, 400, "collective hosts must be required or optional")
				return
			}
		}
		// Reordering changes whose credentials mint the meeting. Validate a
		// newly selected organizer; unrelated edits remain possible if an
		// existing calendar connection later becomes unavailable.
		if req.Hosts[0].UserID != h.eventConferencingHost(r.Context(), etID, ownerID) {
			var options []LocationOption
			if err := json.Unmarshal([]byte(optionsRaw), &options); err != nil {
				h.writeError(w, 500, "could not load meeting locations")
				return
			}
			for _, option := range eventLocations(kind, value, options) {
				if err := h.meetingLocationValid(r.Context(), req.Hosts[0].UserID, option.Type, option.Value, dest); err != nil {
					h.writeError(w, 400, err.Error())
					return
				}
			}
		}
		for i := range req.Hosts {
			req.Hosts[i].Priority = i
		}
	}
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "set hosts: begin tx", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	defer tx.Rollback() //nolint:errcheck

	// Reusable publishing authority is separate from one-time dynamic scheduling.
	for _, hh := range req.Hosts {
		if !canPublishForHost(r.Context(), tx, user, etID, hh.UserID) {
			h.writeError(w, 403, "you may publish events only for yourself or a team you head")
			return
		}
	}
	// Every host must be an existing, active member.
	for _, hh := range req.Hosts {
		var archivedAt sql.NullString
		err := tx.QueryRowContext(r.Context(),
			`SELECT archived_at FROM users WHERE id = ?`, hh.UserID).Scan(&archivedAt)
		if errors.Is(err, sql.ErrNoRows) {
			h.writeError(w, http.StatusBadRequest, "host not found: "+hh.UserID)
			return
		}
		if err != nil {
			h.logger.ErrorContext(r.Context(), "set hosts: validate user", "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if archivedAt.Valid {
			h.writeError(w, http.StatusBadRequest, "cannot add an archived member as a host")
			return
		}
	}

	if _, err := tx.ExecContext(r.Context(),
		`DELETE FROM event_type_hosts WHERE event_type_id = ?`, etID); err != nil {
		h.logger.ErrorContext(r.Context(), "set hosts: clear", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	for _, hh := range req.Hosts {
		if _, err := tx.ExecContext(r.Context(), `
			INSERT INTO event_type_hosts (id, event_type_id, user_id, role, priority)
			VALUES (?, ?, ?, ?, ?)`,
			uid.New(), etID, hh.UserID, hh.Role, hh.Priority); err != nil {
			h.logger.ErrorContext(r.Context(), "set hosts: insert", "error", err)
			h.writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		h.logger.ErrorContext(r.Context(), "set hosts: commit", "error", err)
		h.writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	h.logForeignEventTypeChange(r.Context(), "set_hosts", etID, ownerID, user)

	// The update was already authorized; do not require an additional read grant
	// just to return the host assignments the caller has supplied.
	h.writeEventTypeHosts(w, r, etID)
}

func canPublishForHost(ctx context.Context, q access.Querier, u AuthUser, eventID, hostID string) bool {
	permission := access.EventPermission(ctx, q, "event_types.update", eventID)
	if (u.InstanceAdmin || u.InstanceOwner) && (u.CredentialID == "" || u.Permissions[permission] == "all") {
		return true
	}
	var team sql.NullString
	if q.QueryRowContext(ctx, `SELECT team_id FROM event_types WHERE id=?`, eventID).Scan(&team) != nil {
		return false
	}
	if !team.Valid || team.String == "" {
		return hostID == u.ID
	}
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_members head JOIN team_members host ON host.team_id=head.team_id WHERE head.team_id=? AND head.user_id=? AND head.role='owner' AND host.user_id=?`, team.String, u.ID, hostID).Scan(&n)
	return err == nil && n > 0
}

// Team defaults rank first; the event host order breaks equal-priority ties.
// Personal events have no team defaults, so their ordering remains unchanged.
func (h *Handler) orderEventTypeHosts(ctx context.Context, eventID string, hosts []EventHost) error {
	var mode string
	if err := h.db.QueryRowContext(ctx, `SELECT routing_mode FROM event_types WHERE id=?`, eventID).Scan(&mode); err != nil {
		return err
	}
	if mode == "collective" {
		return nil
	} // Collective organizer follows the event list, not rotation ranking.
	rows, err := h.db.QueryContext(ctx, `SELECT tm.user_id,tm.routing_priority FROM team_members tm JOIN event_types et ON et.team_id=tm.team_id WHERE et.id=?`, eventID)
	if err != nil {
		return err
	}
	priorities := map[string]int{}
	for rows.Next() {
		var id string
		var priority int
		if err = rows.Scan(&id, &priority); err != nil {
			rows.Close()
			return err
		}
		priorities[id] = priority
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	sort.SliceStable(hosts, func(i, j int) bool {
		a, b := hosts[i], hosts[j]
		if priorities[a.UserID] != priorities[b.UserID] {
			return priorities[a.UserID] < priorities[b.UserID]
		}
		if a.Priority != b.Priority {
			return a.Priority < b.Priority
		}
		return a.UserID < b.UserID
	})
	return nil
}
