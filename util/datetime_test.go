package util

import (
	"testing"
	"time"
)

func TestTimeFormatParse(t *testing.T) {
	utc := time.UTC
	ts := time.Date(2024, 3, 15, 13, 45, 56, 123456789, utc)
	if got := FormatDate(ts); got != "2024-03-15" {
		t.Fatalf("FormatDate = %q", got)
	}
	if got := FormatDateTime(ts); got != "2024-03-15 13:45:56" {
		t.Fatalf("FormatDateTime = %q", got)
	}
	if got := Format(ts, ""); got != FormatDateTime(ts) {
		t.Fatalf("Format default = %q", got)
	}
	if got := Format(ts, TimeLayout); got != "13:45:56" {
		t.Fatalf("Format time = %q", got)
	}

	parsed, err := ParseDate("2024-03-15", utc)
	if err != nil || FormatDate(parsed) != "2024-03-15" || parsed.Location() != utc {
		t.Fatalf("ParseDate = %v, %v", parsed, err)
	}
	parsed, err = ParseDateTime(" 2024-03-15 13:45:56 ", utc)
	if err != nil || parsed.Hour() != 13 || parsed.Minute() != 45 || parsed.Second() != 56 {
		t.Fatalf("ParseDateTime = %v, %v", parsed, err)
	}
	zone := time.FixedZone("UTC+8", 8*3600)
	parsed, err = ParseLayout("2024-03-15 08:00:00", DateTimeLayout, zone)
	if err != nil || parsed.Location() != zone || parsed.Hour() != 8 {
		t.Fatalf("ParseLayout location = %v, %v", parsed, err)
	}
	if _, err := ParseDate("2024/03/15", utc); err == nil {
		t.Fatal("ParseDate invalid should fail")
	}
}

func TestTimeBoundariesAndRanges(t *testing.T) {
	utc := time.UTC
	ts := time.Date(2024, 2, 15, 13, 45, 56, 123, utc)
	start := StartOfDay(ts)
	if start.Hour() != 0 || start.Minute() != 0 || start.Second() != 0 || start.Nanosecond() != 0 {
		t.Fatalf("StartOfDay = %v", start)
	}
	end := EndOfDay(ts)
	if end.Hour() != 23 || end.Minute() != 59 || end.Second() != 59 || end.Nanosecond() != 999999999 {
		t.Fatalf("EndOfDay = %v", end)
	}
	if FormatDate(StartOfMonth(ts)) != "2024-02-01" {
		t.Fatalf("StartOfMonth = %v", StartOfMonth(ts))
	}
	if FormatDate(EndOfMonth(ts)) != "2024-02-29" || EndOfMonth(ts).Hour() != 23 {
		t.Fatalf("EndOfMonth leap = %v", EndOfMonth(ts))
	}
	nonLeap := time.Date(2023, 2, 10, 0, 0, 0, 0, utc)
	if FormatDate(EndOfMonth(nonLeap)) != "2023-02-28" {
		t.Fatalf("EndOfMonth non-leap = %v", EndOfMonth(nonLeap))
	}
	if !IsSameDay(ts, time.Date(2024, 2, 15, 23, 0, 0, 0, utc)) || IsSameDay(ts, time.Date(2024, 2, 16, 0, 0, 0, 0, utc)) {
		t.Fatal("IsSameDay mismatch")
	}
	if got := DaysBetween(time.Date(2024, 2, 28, 23, 0, 0, 0, time.FixedZone("x", 3600)), time.Date(2024, 3, 1, 1, 0, 0, 0, utc)); got != 2 {
		t.Fatalf("DaysBetween = %d", got)
	}
	if got := DaysBetween(time.Date(2024, 3, 1, 0, 0, 0, 0, utc), time.Date(2024, 2, 28, 0, 0, 0, 0, utc)); got != -2 {
		t.Fatalf("DaysBetween negative = %d", got)
	}
	if got := DaysBetween(time.Date(1700, 1, 1, 0, 0, 0, 0, utc), time.Date(2024, 1, 1, 0, 0, 0, 0, utc)); got != 118338 {
		t.Fatalf("DaysBetween long range = %d, want 118338", got)
	}
	if got := AddDays(ts, 2); FormatDate(got) != "2024-02-17" {
		t.Fatalf("AddDays = %v", got)
	}
}

func TestUnixHelpers(t *testing.T) {
	ts := time.Date(2024, 1, 2, 3, 4, 5, 6000000, time.UTC)
	sec := ToUnix(ts)
	ms := ToUnixMilli(ts)
	if got := UnixToTime(sec); !got.Equal(ts.Truncate(time.Second)) {
		t.Fatalf("UnixToTime = %v", got)
	}
	if got := UnixMilliToTime(ms); !got.Equal(ts) {
		t.Fatalf("UnixMilliToTime = %v", got)
	}
}

func TestLocationOrDefaultAndExplicitApplicationTimezone(t *testing.T) {
	oldLocal := time.Local
	t.Cleanup(func() { time.Local = oldLocal })
	time.Local = time.FixedZone("LocalShim", -7*3600)

	if LocationOrDefault(nil) != time.Local {
		t.Fatal("nil location should preserve time.Local compatibility shim")
	}
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	if LocationOrDefault(shanghai) != shanghai {
		t.Fatal("explicit location was not returned")
	}
	utcParsed, err := ParseDate("2024-01-01", time.UTC)
	if err != nil || utcParsed.Location() != time.UTC {
		t.Fatalf("ParseDate UTC = %v, %v", utcParsed, err)
	}
	shParsed, err := ParseDateTime("2024-01-01 08:30:00", shanghai)
	if err != nil || shParsed.Location() != shanghai || shParsed.Hour() != 8 {
		t.Fatalf("ParseDateTime Asia/Shanghai = %v, %v", shParsed, err)
	}
	defaultParsed, err := ParseDate("2024-01-01", nil)
	if err != nil || defaultParsed.Location() != time.Local {
		t.Fatalf("nil location should follow time.Local shim: %v, %v", defaultParsed, err)
	}
}
