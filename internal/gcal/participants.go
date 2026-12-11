package gcal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/calnode/calnode/internal/providerhttp"
)

func (c *Client) UpdateParticipants(ctx context.Context, user, cal, event string, required, optional []string) error {
	return providerhttp.Serialize(ctx, providerhttp.Key(fmt.Sprintf("%p", c.db), "google", user, cal, event), func() error {
		hc, calendarID, err := c.clientForCalendar(ctx, user, cal)
		if err != nil {
			return err
		}
		if hc == nil {
			return fmt.Errorf("calendar account unavailable")
		}
		endpoint := c.apiBase + "/calendars/" + url.PathEscape(calendarID) + "/events/" + url.PathEscape(event)
		req, _ := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return providerhttp.Error(resp, "read meeting participants")
		}
		type participant struct {
			Email            string `json:"email"`
			Optional         bool   `json:"optional,omitempty"`
			ResponseStatus   string `json:"responseStatus,omitempty"`
			DisplayName      string `json:"displayName,omitempty"`
			Comment          string `json:"comment,omitempty"`
			AdditionalGuests int    `json:"additionalGuests,omitempty"`
			Resource         bool   `json:"resource,omitempty"`
		}
		var current struct {
			Attendees []participant
			ETag      string `json:"etag"`
		}
		if err = json.NewDecoder(resp.Body).Decode(&current); err != nil {
			return err
		}
		before, want := map[string]bool{}, map[string]bool{}
		existing := map[string]participant{}
		for _, a := range current.Attendees {
			before[strings.ToLower(a.Email)] = a.Optional
			existing[strings.ToLower(a.Email)] = a
		}
		var attendees []participant
		for i, list := range [][]string{required, optional} {
			for _, email := range list {
				key := strings.ToLower(strings.TrimSpace(email))
				if key == "" {
					continue
				}
				if _, seen := want[key]; seen {
					continue
				}
				want[key] = i == 1
				a := existing[key]
				a.Email, a.Optional = email, i == 1
				attendees = append(attendees, a)
			}
		}
		if reflect.DeepEqual(before, want) {
			return nil
		}
		if current.ETag == "" {
			current.ETag = resp.Header.Get("ETag")
		}
		if current.ETag == "" {
			return fmt.Errorf("meeting participant version unavailable; retry after calendar recovery")
		}
		raw, _ := json.Marshal(struct {
			Attendees []participant `json:"attendees"`
		}{attendees})
		req, _ = http.NewRequestWithContext(ctx, "PATCH", endpoint+"?sendUpdates=all", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if current.ETag != "" {
			req.Header.Set("If-Match", current.ETag)
		}
		updated, err := hc.Do(req)
		if err != nil {
			return err
		}
		defer updated.Body.Close()
		if updated.StatusCode != 200 {
			return providerhttp.Error(updated, "update meeting participants")
		}
		return nil
	})
}
