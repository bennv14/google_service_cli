package chat

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// relativeRe matches the relative forms accepted by --since / --until.
var relativeRe = regexp.MustCompile(`^(\d+)([dhm])$`)

// parseWhen accepts a relative offset ("3d", "12h", "30m"), a bare date
// ("2026-07-25", read as local midnight), or a full RFC3339 timestamp. An empty
// string yields the zero time, meaning "unbounded".
func parseWhen(s string, now time.Time) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if m := relativeRe.FindStringSubmatch(s); m != nil {
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil || n <= 0 {
			return time.Time{}, invalidWhen(s)
		}
		unit := map[string]time.Duration{
			"d": 24 * time.Hour,
			"h": time.Hour,
			"m": time.Minute,
		}[m[2]]
		if n > math.MaxInt64/int64(unit) {
			return time.Time{}, invalidWhen(s)
		}
		return now.Add(-time.Duration(n) * unit), nil
	}
	// A bare date means midnight in the machine's zone, not UTC.
	if ts, err := time.ParseInLocation("2006-01-02", s, time.Local); err == nil {
		return ts, nil
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts, nil
	}
	return time.Time{}, invalidWhen(s)
}

func invalidWhen(s string) error {
	return fmt.Errorf("invalid time %q: use a relative offset (3d, 12h, 30m), "+
		"a date (2026-07-25), or a full RFC3339 timestamp", s)
}

// windowLabel describes the scanned window for the summary line.
// The display unit is chosen by rounding the duration to the candidate unit,
// then checking if the rounded value fits within that unit's range.
// This ensures the rounded count never overflows into the next unit.
func windowLabel(since, until, now time.Time) string {
	const stamp = "2006-01-02 15:04"
	format := func(t time.Time) string {
		if !now.IsZero() {
			t = t.In(now.Location())
		}
		return t.Format(stamp)
	}
	switch {
	case since.IsZero() && until.IsZero():
		return "all time"
	case since.IsZero():
		return "until " + format(until)
	case !until.IsZero():
		return format(since) + " → " + format(until)
	}
	d := now.Sub(since)
	if d < 0 {
		return format(since) + " → now"
	}

	// Round to minutes and check if we should display in minutes.
	minutes := int(d.Round(time.Minute).Minutes())
	if minutes < 60 {
		return plural(minutes, "minute", "minutes")
	}

	// Round to hours and check if we should display in hours.
	hours := int(d.Round(time.Hour).Hours())
	if hours < 24 {
		return plural(hours, "hour", "hours")
	}

	// Display in days.
	return plural(int(d.Round(24*time.Hour).Hours()/24), "day", "days")
}

// buildMessageFilter composes the server-side filter for messages.list.
// Timestamps are normalised to UTC because the API compares them as instants.
func buildMessageFilter(since, until time.Time, thread string) string {
	var parts []string
	if !since.IsZero() {
		parts = append(parts, fmt.Sprintf("create_time > %q", since.UTC().Format(time.RFC3339Nano)))
	}
	if !until.IsZero() {
		parts = append(parts, fmt.Sprintf("create_time < %q", until.UTC().Format(time.RFC3339Nano)))
	}
	if thread != "" {
		parts = append(parts, fmt.Sprintf("thread.name = %q", thread))
	}
	return strings.Join(parts, " AND ")
}
