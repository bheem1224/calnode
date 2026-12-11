package slots

import (
	"sort"
	"time"
)

// A group must intersect free intervals before choosing optimized start times.
// Intersecting independently generated grids loses real shared time whenever
// hosts' window boundaries differ by a fraction of the slot interval.
func optimizedGroupHostsByStart(req Request, p params, applyBusy bool, belowNotice map[time.Time]map[string]bool) (map[time.Time]map[string]bool, error) {
	free := make([][]Interval, len(req.Hosts))
	var required []int
	for i, host := range req.Hosts {
		for d := p.dateFrom; !d.After(p.dateTo); d = d.AddDate(0, 0, 1) {
			windows, err := resolveDay(host.Location, d, host.Rules, host.Overrides)
			if err != nil {
				return nil, err
			}
			free[i] = append(free[i], windows...)
		}
		free[i] = mergeIntervals(free[i])
		if applyBusy {
			free[i] = subtract(free[i], expandBusy(host.Busy, p.bufBefore, p.bufAfter))
		}
		free[i] = mergeIntervals(append(free[i], host.Away...))
		if req.Event.RoutingMode == "collective" || host.Role == "required" {
			required = append(required, i)
		}
	}

	var common []Interval
	for n, i := range required {
		if n == 0 {
			common = free[i]
		} else {
			common = intersectFreeWindows(common, free[i])
		}
	}
	var windows []Interval
	if req.Event.RoutingMode == "collective" {
		windows = common
	} else {
		for i, host := range req.Hosts {
			if host.Role == "required" {
				continue
			}
			candidate := free[i]
			if len(required) > 0 {
				candidate = intersectFreeWindows(common, candidate)
			}
			// Keep rotations separate: adjacent windows belonging to different
			// people cannot be combined into one host's meeting-length window.
			windows = append(windows, candidate...)
		}
	}

	perStart := make(map[time.Time]map[string]bool)
	for _, window := range windows {
		for t := window.Start; !t.Add(p.dur).After(window.End); t = t.Add(p.interval) {
			if t.After(p.maxFuture) {
				break
			}
			if t.Before(p.minNotice) && (belowNotice == nil || t.Before(req.Now)) {
				continue
			}
			dest := perStart
			if t.Before(p.minNotice) {
				dest = belowNotice
			}
			if _, seen := dest[t]; seen {
				continue
			}
			available := make(map[string]bool)
			for i, host := range req.Hosts {
				// Assignment/priority uses actual free time, even if another
				// rotation supplied this candidate start's optimized grid.
				k := sort.Search(len(free[i]), func(k int) bool { return free[i][k].End.After(t) })
				if k < len(free[i]) && !t.Before(free[i][k].Start) && !t.Add(p.dur).After(free[i][k].End) {
					available[host.HostID] = true
				}
			}
			dest[t] = available
		}
	}
	return perStart, nil
}

// Inputs are sorted, disjoint free intervals; output retains that invariant.
func intersectFreeWindows(a, b []Interval) []Interval {
	var out []Interval
	for i, j := 0, 0; i < len(a) && j < len(b); {
		start, end := a[i].Start, a[i].End
		if b[j].Start.After(start) {
			start = b[j].Start
		}
		if b[j].End.Before(end) {
			end = b[j].End
		}
		if end.After(start) {
			out = append(out, Interval{Start: start, End: end})
		}
		if a[i].End.Before(b[j].End) {
			i++
		} else {
			j++
		}
	}
	return out
}
