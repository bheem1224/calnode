package microsoft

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
	return providerhttp.Serialize(ctx, providerhttp.Key(fmt.Sprintf("%p", c.db), "microsoft", user, cal, event), func() error {
		hc, err := c.clientForCalendar(ctx, user, cal)
		if err != nil {
			return err
		}
		if hc == nil {
			return fmt.Errorf("calendar account unavailable")
		}
		endpoint := c.apiBase + "/me/events/" + url.PathEscape(event)
		req, _ := http.NewRequestWithContext(ctx, "GET", endpoint+"?$select=attendees", nil)
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return providerhttp.Error(resp, "read meeting participants")
		}
		var current struct {
			Attendees []graphAttendee
			ETag      string `json:"@odata.etag"`
		}
		if err = json.NewDecoder(resp.Body).Decode(&current); err != nil {
			return err
		}
		before, want := map[string]string{}, map[string]string{}
		for _, a := range current.Attendees {
			before[strings.ToLower(a.EmailAddress.Address)] = a.Type
		}
		var attendees []graphAttendee
		for i, list := range [][]string{required, optional} {
			kind := "required"
			if i == 1 {
				kind = "optional"
			}
			for _, email := range list {
				key := strings.ToLower(strings.TrimSpace(email))
				if key == "" || want[key] != "" {
					continue
				}
				want[key] = kind
				a := graphAttendee{Type: kind}
				a.EmailAddress.Address = email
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
			Attendees []graphAttendee `json:"attendees"`
		}{attendees})
		req, _ = http.NewRequestWithContext(ctx, "PATCH", endpoint, bytes.NewReader(raw))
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
