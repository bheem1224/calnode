package handler

import (
	"net/http"
	"strings"
	"testing"
)

func impersonatedProfileSession(t *testing.T) (*Handler, *http.Cookie) {
	t.Helper()
	h := securitySeed(t)
	seedSigninAdmin(t, h)
	cookie := securitySession(t, h, "admin", true, false)
	r := securityCall(h, h.StartImpersonation, cookie, "POST", "/v1/admin/impersonate", `{"user_id":"member-a"}`, nil)
	if r.Code != 200 {
		t.Fatalf("start impersonation: %d %s", r.Code, r.Body)
	}
	return h, cookie
}

func TestImpersonationCanUpdateSchedulingProfile(t *testing.T) {
	h, cookie := impersonatedProfileSession(t)
	// The same payload as the browser profile form, including unchanged fields.
	body := `{"name":"Member A","handle":"member-a","booking_accent":"#123456","timezone":"America/New_York","time_format":"12h","week_start":1,"date_format":"mdy","scheduled_timezone":"","timezone_effective_at":""}`
	r := securityCall(h, h.PatchMe, cookie, "PATCH", "/v1/users/me", body, nil)
	if r.Code != 200 {
		t.Fatalf("profile update blocked: %d %s", r.Code, r.Body)
	}
	var tz, adminTZ, otherTZ string
	if err := h.db.QueryRow(`SELECT iana_timezone FROM users WHERE id='member-a'`).Scan(&tz); err != nil {
		t.Fatal(err)
	}
	if err := h.db.QueryRow(`SELECT iana_timezone FROM users WHERE id='admin'`).Scan(&adminTZ); err != nil {
		t.Fatal(err)
	}
	if err := h.db.QueryRow(`SELECT iana_timezone FROM users WHERE id='member-b'`).Scan(&otherTZ); err != nil {
		t.Fatal(err)
	}
	if tz != "America/New_York" || adminTZ != "UTC" || otherTZ != "UTC" {
		t.Fatalf("wrong account changed: target=%s actor=%s other=%s", tz, adminTZ, otherTZ)
	}
	var count int
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM security_audit_logs WHERE actor_user_id='admin' AND target_id='member-a' AND action='impersonation.profile.update'`).Scan(&count); err != nil || count != 1 {
		t.Fatal("missing actor/target audit", count, err)
	}
	if err := h.db.QueryRow(`SELECT COUNT(*) FROM jobs WHERE type='security.notify'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("profile edit unexpectedly queued a security email", count, err)
	}
}

func TestImpersonationProfileKeepsTimezoneValidation(t *testing.T) {
	h, cookie := impersonatedProfileSession(t)
	for _, body := range []string{
		`{"timezone":"not/a/timezone"}`,
		`{"timezone":"America/Chicago","scheduled_timezone":"not/a/timezone","timezone_effective_at":"2027-01-01T00:00:00Z"}`,
		`{"timezone":"America/Chicago","scheduled_timezone":"Europe/London"}`,
	} {
		r := securityCall(h, h.PatchMe, cookie, "PATCH", "/v1/users/me", body, nil)
		if r.Code != http.StatusBadRequest {
			t.Errorf("invalid timezone patch: %d %s", r.Code, r.Body)
		}
	}
	var tz string
	if err := h.db.QueryRow(`SELECT iana_timezone FROM users WHERE id='member-a'`).Scan(&tz); err != nil || tz != "UTC" {
		t.Fatal("invalid patch partially applied", tz, err)
	}
}

func TestImpersonationProfileCannotSmuggleSecurityFields(t *testing.T) {
	h, cookie := impersonatedProfileSession(t)
	for _, field := range []string{"email", "password", "password_hash", "is_admin", "is_owner", "permissions", "user_id", "admin_alert_mode", "client_secret"} {
		r := securityCall(h, h.PatchMe, cookie, "PATCH", "/v1/users/me", `{"timezone":"America/Chicago","`+field+`":"forbidden"}`, nil)
		if r.Code != 403 {
			t.Errorf("field %s: got %d %s", field, r.Code, r.Body)
		}
	}
	var tz string
	if err := h.db.QueryRow(`SELECT iana_timezone FROM users WHERE id='member-a'`).Scan(&tz); err != nil || tz != "UTC" {
		t.Fatal("rejected patch partially applied", tz, err)
	}
	for _, fn := range []http.HandlerFunc{h.ChangePassword, h.GenerateRecoveryCodes, h.ConnectCalendar, h.PutSigninPolicy, h.CreateAPIKey} {
		r := securityCall(h, fn, cookie, "POST", "/blocked", `{}`, nil)
		if r.Code != 403 || !strings.Contains(r.Body.String(), "exit impersonation") {
			t.Errorf("sensitive operation allowed: %d %s", r.Code, r.Body)
		}
	}
}
