package domain

import (
	"sort"
	"time"
)

// TrafficCounters are a Wi-Fi client's cumulative byte counters as reported by
// the router. They restart from zero at every (re)association; LinkSecs is how
// long the current association has lasted, which reveals such restarts.
type TrafficCounters struct {
	Rx       uint64 // bytes received by the router from the device (upload)
	Tx       uint64 // bytes sent by the router to the device (download)
	LinkSecs uint64
}

// Total is upload + download.
func (c TrafficCounters) Total() uint64 { return c.Rx + c.Tx }

// TrafficDelta returns the bytes consumed between two samples of the same
// device. A shorter association or a counter that went backwards means the
// device reconnected in between, so the whole current counter is new traffic.
func TrafficDelta(prev, cur TrafficCounters) uint64 { return UsageDeltaOf(prev, cur).Total() }

// UsageDelta is what a device consumed between two samples, split by
// direction from the device's point of view.
type UsageDelta struct {
	Sent     uint64 // upload: what the router received from the device (Rx)
	Received uint64 // download: what the router sent to the device (Tx)
}

// Total is sent + received.
func (d UsageDelta) Total() uint64 { return d.Sent + d.Received }

// UsageDeltaOf is TrafficDelta split by direction.
func UsageDeltaOf(prev, cur TrafficCounters) UsageDelta {
	if cur.LinkSecs < prev.LinkSecs || cur.Rx < prev.Rx || cur.Tx < prev.Tx {
		return UsageDelta{Sent: cur.Rx, Received: cur.Tx}
	}
	return UsageDelta{Sent: cur.Rx - prev.Rx, Received: cur.Tx - prev.Tx}
}

// Usage is a device's consumption over one billing period.
type Usage struct {
	MAC    MAC    `json:"mac"`
	Period string `json:"period"`
	Bytes  uint64 `json:"bytes"`
	// Sent and Received split Bytes by direction. Usage recorded before the
	// split was kept has neither, so they may add up to less than Bytes.
	Sent     uint64 `json:"sent"`
	Received uint64 `json:"received"`
	// Days are the period's days, oldest first (#149): a relay's answer
	// carries them so that the owner's phone merges day by day.
	Days []DayUsage `json:"days,omitempty"`
	// SplitSince is set when Sent and Received add up to less than Bytes:
	// the first day ("YYYY-MM-DD") from which they cover every day. Empty
	// when they cover it all, or when no day tells.
	SplitSince string `json:"split_since,omitempty"`
	// Others says another core's figures (a relay, the hub's backup) add
	// to what this core measured (#149).
	Others bool `json:"others,omitempty"`
}

// DayUsage is a device's consumption over one day ("YYYY-MM-DD").
type DayUsage struct {
	Day      string `json:"day"`
	Bytes    uint64 `json:"bytes"`
	Sent     uint64 `json:"sent"`
	Received uint64 `json:"received"`
}

// MergeUsage is a device's period as this core (own) and the other cores
// (other: a relay, the hub's backup) measured it, by the rule the hub merges
// backups with (#139, RFC-005 D73): every core reads the same box counters,
// so a day both saw keeps the larger figure, never the sum, with that side's
// split; the month is the largest of each side's month and the sum of the
// merged days. A month without days (measured before the days were kept, or
// an older backup's) is a floor, never added to the days: what it holds may
// be the very days the other side has. Each side's Days hold a day at most
// once. MAC and Period are own's, else other's.
func MergeUsage(own, other Usage) Usage {
	out := Usage{MAC: own.MAC, Period: own.Period}
	if out.MAC.IsZero() {
		out.MAC = other.MAC
	}
	if out.Period == "" {
		out.Period = other.Period
	}
	days := make(map[string]DayUsage, len(own.Days)+len(other.Days))
	var ownDays uint64
	for _, d := range own.Days {
		days[d.Day] = d
		ownDays += d.Bytes
	}
	for _, d := range other.Days {
		if cur, ok := days[d.Day]; !ok || d.Bytes > cur.Bytes {
			days[d.Day] = d
		}
	}
	var sum, sent, received uint64
	for _, d := range days {
		out.Days = append(out.Days, d)
		sum += d.Bytes
		sent += d.Sent
		received += d.Received
	}
	sort.Slice(out.Days, func(i, j int) bool { return out.Days[i].Day < out.Days[j].Day })
	out.Bytes = max(own.Bytes, other.Bytes, sum)
	out.Others = out.Bytes > max(own.Bytes, ownDays)

	// The split: the days', unless a side's month says more (a month
	// without days).
	out.Sent, out.Received = sent, received
	fromDays := true
	for _, u := range []Usage{own, other} {
		if u.Sent+u.Received > out.Sent+out.Received && u.Sent+u.Received <= u.Bytes {
			out.Sent, out.Received, fromDays = u.Sent, u.Received, false
		}
	}
	if fromDays && out.Sent+out.Received < out.Bytes {
		out.SplitSince = splitSince(out.Days)
	}
	return out
}

// splitSince is the first day, after the last one whose split falls short,
// that measured something: the split covers every day from there on.
func splitSince(days []DayUsage) string {
	since := ""
	for _, d := range days {
		switch {
		case d.Sent+d.Received < d.Bytes:
			since = ""
		case since == "" && d.Bytes > 0 && d.Sent+d.Received > 0:
			since = d.Day
		}
	}
	return since
}

// BillingPeriod is the month a moment belongs to, e.g. "2026-10".
func BillingPeriod(t time.Time) string { return t.Format("2006-01") }

// UsageDay is the day a moment's consumption is stored under, e.g.
// "2026-10-31". Daily figures add up to the month's.
func UsageDay(t time.Time) string { return t.Format("2006-01-02") }

// UsageRetentionMonths is how long the daily consumption is kept: the
// current month and the twelve before it (the Max history, RFC-006).
const UsageRetentionMonths = 13

// UsageRetentionCutoff is the first day still kept at t ("YYYY-MM-DD"):
// days before it are dropped.
func UsageRetentionCutoff(t time.Time) string {
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	return UsageDay(first.AddDate(0, -(UsageRetentionMonths - 1), 0))
}

// PeriodsBack is the n months ending with t's, oldest first.
func PeriodsBack(t time.Time, n int) []string {
	if n <= 0 {
		return []string{}
	}
	// From the first of the month, so that going back from a 31st never
	// overflows into the next month.
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = BillingPeriod(first.AddDate(0, i-(n-1), 0))
	}
	return out
}

// DeviceUsage is a device with its consumption over one period.
type DeviceUsage struct {
	Device
	Bytes uint64
}
