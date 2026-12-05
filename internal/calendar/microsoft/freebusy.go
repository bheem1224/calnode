package microsoft

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/calnode/calnode/internal/calendar"
	"github.com/calnode/calnode/internal/providerhttp"
	"github.com/calnode/calnode/internal/slots"
)

// graphDateTime is Graph's start/end shape: an ISO-8601 wall-clock string plus a
// timezone name. With the Prefer: outlook.timezone="UTC" header, values come back
// in UTC without an offset, e.g. "2026-06-22T21:00:00.0000000".
type graphDateTime struct {
	DateTime string `json:"dateTime"`
	TimeZone string `json:"timeZone"`
}

// parse interprets the (offset-less, UTC) Graph dateTime.
func (g graphDateTime) parse() (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, g.DateTime); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02T15:04:05.999999999", g.DateTime)
}

type calendarViewResp struct {
	Value []struct {
		Start                 graphDateTime `json:"start"`
		End                   graphDateTime `json:"end"`
		ShowAs                string        `json:"showAs"`
		IsCancelled           bool          `json:"isCancelled"`
		OriginalStartTimeZone string        `json:"originalStartTimeZone"`
		ResponseStatus        *struct {
			Response string `json:"response"`
		} `json:"responseStatus"`
	} `json:"value"`
	NextLink string `json:"@odata.nextLink"`
}

func (c *Client) FreeBusy(ctx context.Context, userID string, from, to time.Time) ([]slots.Interval, error) {
	d, err := c.FreeBusyDetails(ctx, userID, from, to)
	return d.All(), err
}
func (c *Client) FreeBusyDetails(ctx context.Context, userID string, from, to time.Time) (calendar.BusyDetails, error) {
	var out calendar.BusyDetails
	conns, err := c.freeBusyConnections(ctx, userID)
	if err != nil {
		return out, err
	}
	for _, conn := range conns {
		if len(conn.calIDs) > 0 {
			iv, err := c.freeBusyForConn(ctx, conn, from, to)
			if err != nil {
				return calendar.BusyDetails{}, err
			}
			out.Busy = append(out.Busy, iv...)
		}
		if len(conn.holidays) > 0 {
			loc, err := calendar.HolidayLocation(ctx, c.db, userID)
			if err != nil {
				return calendar.BusyDetails{}, err
			}
			for _, id := range conn.holidays {
				iv, err := c.holidayEvents(ctx, conn.hc, id, from.Add(-48*time.Hour), to.Add(48*time.Hour), loc)
				if err != nil {
					return calendar.BusyDetails{}, err
				}
				out.Holidays = append(out.Holidays, iv...)
			}
		}
	}
	return out, nil
}

// freeBusyForConn reads every selected calendar of one account for busy intervals in [from, to),
// unioning them. Unconfigured accounts read the default calendar view (/me/calendarView);
// picker-selected calendars read /me/calendars/{id}/calendarView.
func (c *Client) freeBusyForConn(ctx context.Context, fc msFBConn, from, to time.Time) ([]slots.Interval, error) {
	var out []slots.Interval
	if fc.useDefault {
		return c.calendarView(ctx, fc.hc, c.apiBase+"/me/calendarView", from, to)
	}
	for _, calID := range fc.calIDs {
		base := c.apiBase + "/me/calendars/" + url.PathEscape(calID) + "/calendarView"
		iv, err := c.calendarView(ctx, fc.hc, base, from, to)
		if err != nil {
			return nil, err
		}
		out = append(out, iv...)
	}
	return out, nil
}

// calendarView pages through one calendar-view endpoint (base URL, no query string) and returns
// its busy intervals in [from, to).
func (c *Client) calendarView(ctx context.Context, hc *http.Client, base string, from, to time.Time) ([]slots.Interval, error) {
	return c.calendarViewMode(ctx, hc, base, from, to, nil)
}

func (c *Client) holidayEvents(ctx context.Context, hc *http.Client, id string, from, to time.Time, loc *time.Location) ([]slots.Interval, error) {
	return c.calendarViewMode(ctx, hc, c.apiBase+"/me/calendars/"+url.PathEscape(id)+"/calendarView", from, to, loc)
}

func (c *Client) calendarViewMode(ctx context.Context, hc *http.Client, base string, from, to time.Time, holiday *time.Location) ([]slots.Interval, error) {
	q := url.Values{}
	q.Set("startDateTime", from.UTC().Format(time.RFC3339))
	q.Set("endDateTime", to.UTC().Format(time.RFC3339))
	// showAs/isCancelled/responseStatus decide whether an entry blocks time at all; see
	// blocksTime. Graph omits any property not $select-ed, so they must be asked for.
	q.Set("$select", "start,end,showAs,isCancelled,responseStatus")
	if holiday != nil {
		q.Set("$select", "start,end,showAs,isCancelled,responseStatus,originalStartTimeZone")
	}
	q.Set("$top", "200")
	next := base + "?" + q.Encode()

	var out []slots.Interval
	seen := map[string]bool{}
	for next != "" {
		if seen[next] || len(seen) >= 1000 || !providerhttp.SameOrigin(c.apiBase, next) {
			return nil, fmt.Errorf("microsoft: invalid availability pagination")
		}
		seen[next] = true
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, next, nil)
		if err != nil {
			return nil, fmt.Errorf("microsoft: calendarView request: %w", err)
		}
		req.Header.Set("Prefer", `outlook.timezone="UTC"`)

		resp, err := hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("microsoft: calendarView call: %w", err)
		}
		var cv calendarViewResp
		if resp.StatusCode != http.StatusOK {
			failure := providerhttp.Error(resp, "microsoft: calendarView")
			resp.Body.Close() // #nosec G104 -- already returning a more specific error; nothing actionable on close error
			return nil, failure
		}
		derr := json.NewDecoder(resp.Body).Decode(&cv)
		resp.Body.Close() // #nosec G104 -- body already decoded above; nothing actionable on close error
		if derr != nil {
			return nil, fmt.Errorf("microsoft: calendarView decode: %w", derr)
		}
		if holiday != nil && cv.Value == nil {
			return nil, fmt.Errorf("microsoft: incomplete holiday calendar response")
		}
		for _, ev := range cv.Value {
			response := ""
			if ev.ResponseStatus != nil {
				response = ev.ResponseStatus.Response
			}
			if (holiday == nil && !blocksTime(ev.ShowAs, ev.IsCancelled, response)) || (holiday != nil && (ev.IsCancelled || strings.EqualFold(response, "declined"))) {
				continue
			}
			s, err1 := ev.Start.parse()
			e, err2 := ev.End.parse()
			if err1 != nil || err2 != nil {
				if holiday != nil {
					return nil, fmt.Errorf("microsoft: invalid holiday interval")
				}
				c.logger.Warn("microsoft: skipping unparseable busy interval", "start", ev.Start.DateTime, "end", ev.End.DateTime)
				continue
			}
			if holiday != nil {
				zone := ev.OriginalStartTimeZone
				if zone == "" {
					zone = ev.Start.TimeZone
				}
				source, err := calendar.ProviderLocation(zone)
				if err != nil {
					return nil, err
				}
				iv, err := calendar.HolidayTimes(s, e, source, holiday)
				if err != nil {
					return nil, err
				}
				out = append(out, iv)
			} else {
				out = append(out, slots.Interval{Start: s.UTC(), End: e.UTC()})
			}
		}
		next = cv.NextLink
	}
	return out, nil
}

// blocksTime reports whether a calendarView entry makes its owner busy. calendarView lists
// every entry, unlike Google's freeBusy (which already applies transparency), so the
// filter is ours: an entry shown as "free" (reminders, all-day holidays from subscribed
// calendars, an OOO notice someone else sent), a cancelled meeting still on the calendar,
// and an invitation the owner declined all leave them available. Without this a single
// all-day "free" entry blocked a collective's whole day for every other host. Tentative,
// busy, out-of-office and working-elsewhere still block, as Outlook's own scheduling
// assistant treats them.
func blocksTime(showAs string, cancelled bool, response string) bool {
	if cancelled || strings.EqualFold(response, "declined") {
		return false
	}
	return !strings.EqualFold(showAs, "free")
}
