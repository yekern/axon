package util

import (
	"fmt"
	"strings"
	"time"
)

const (
	// DateLayout is the common date format (YYYY-MM-DD).
	DateLayout = "2006-01-02"
	// DateTimeLayout is the common date-time format (YYYY-MM-DD HH:mm:ss).
	DateTimeLayout = "2006-01-02 15:04:05"
	// TimeLayout is the common time-of-day format (HH:mm:ss).
	TimeLayout = "15:04:05"
)

// FormatDate formats t as YYYY-MM-DD.
func FormatDate(t time.Time) string {
	return t.Format(DateLayout)
}

// FormatDateTime formats t as YYYY-MM-DD HH:mm:ss.
func FormatDateTime(t time.Time) string {
	return t.Format(DateTimeLayout)
}

// Format formats t with layout; an empty layout defaults to DateTimeLayout.
func Format(t time.Time, layout string) string {
	if layout == "" {
		layout = DateTimeLayout
	}
	return t.Format(layout)
}

// LocationOrDefault returns loc when non-nil, otherwise time.Local. Application
// code should pass app.Location() explicitly for Application-scoped timezone;
// nil remains a compatibility shim for process-local callers.
func LocationOrDefault(loc *time.Location) *time.Location {
	if loc == nil {
		return time.Local
	}
	return loc
}

// ParseDate parses YYYY-MM-DD in loc (nil uses time.Local compatibility shim;
// pass app.Location() for Application-scoped timezone).
func ParseDate(value string, loc *time.Location) (time.Time, error) {
	return ParseLayout(strings.TrimSpace(value), DateLayout, loc)
}

// ParseDateTime parses YYYY-MM-DD HH:mm:ss in loc (nil uses time.Local
// compatibility shim; pass app.Location() for Application-scoped timezone).
func ParseDateTime(value string, loc *time.Location) (time.Time, error) {
	return ParseLayout(strings.TrimSpace(value), DateTimeLayout, loc)
}

// ParseLayout parses value using layout in loc (nil uses time.Local).
func ParseLayout(value, layout string, loc *time.Location) (time.Time, error) {
	loc = LocationOrDefault(loc)
	t, err := time.ParseInLocation(layout, value, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("util: parse time %q with layout %q: %w", value, layout, err)
	}
	return t, nil
}

// StartOfDay returns t truncated to 00:00:00 in t's location.
func StartOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// EndOfDay returns the last instant of t's day (23:59:59.999999999) in t's
// location.
func EndOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 23, 59, 59, int(time.Second)-1, t.Location())
}

// StartOfMonth returns the first instant of t's month in t's location.
func StartOfMonth(t time.Time) time.Time {
	y, m, _ := t.Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, t.Location())
}

// EndOfMonth returns the last instant of t's month in t's location.
func EndOfMonth(t time.Time) time.Time {
	y, m, _ := t.Date()
	return time.Date(y, m+1, 1, 0, 0, 0, 0, t.Location()).Add(-time.Nanosecond)
}

// IsSameDay reports whether a and b fall on the same calendar date in their
// respective locations.
func IsSameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}

// DaysBetween returns the whole calendar-day difference from start to end
// (positive when end's date is later). It compares calendar dates in UTC so
// DST transitions do not distort the count.
func DaysBetween(start, end time.Time) int {
	sy, sm, sd := start.Date()
	ey, em, ed := end.Date()
	a := time.Date(sy, sm, sd, 0, 0, 0, 0, time.UTC)
	b := time.Date(ey, em, ed, 0, 0, 0, 0, time.UTC)
	// Use Unix seconds instead of Sub: time.Duration saturates after ~292
	// years, while Unix seconds support the full civil-date range we care about.
	return int((b.Unix() - a.Unix()) / 86400)
}

// AddDays returns t shifted by days calendar days in t's location.
func AddDays(t time.Time, days int) time.Time {
	return t.AddDate(0, 0, days)
}

// UnixToTime converts Unix seconds to time in time.Local.
func UnixToTime(sec int64) time.Time {
	return time.Unix(sec, 0)
}

// UnixMilliToTime converts Unix milliseconds to time in time.Local.
func UnixMilliToTime(ms int64) time.Time {
	return time.UnixMilli(ms)
}

// ToUnix returns t as Unix seconds.
func ToUnix(t time.Time) int64 {
	return t.Unix()
}

// ToUnixMilli returns t as Unix milliseconds.
func ToUnixMilli(t time.Time) int64 {
	return t.UnixMilli()
}
