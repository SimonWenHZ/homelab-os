package traffic

import "time"

// statsSinceUnix returns the configured counting start in unix seconds, or 0
// when the site does not pin one. A malformed timestamp counts as unset: a typo
// must not blank the panel.
func (tc *Collector) statsSinceUnix() int64 {
	site := tc.siteConfig()
	if site == nil || site.TrafficStatsSince == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, site.TrafficStatsSince)
	if err != nil {
		return 0
	}
	return t.Unix()
}

// clampWindowStart raises a window start to the configured counting start and
// never lets it pass the current minute, so a future timestamp reads as empty
// instead of negative.
func (tc *Collector) clampWindowStart(start, now int64) int64 {
	if since := tc.statsSinceUnix(); since > start {
		start = since
	}
	if start > now {
		return now
	}
	return start
}

// ClampWindowStart exposes the clamp to the agent layer, which assembles the
// live header totals from the same buckets.
func (tc *Collector) ClampWindowStart(start, now int64) int64 {
	return tc.clampWindowStart(start, now)
}
