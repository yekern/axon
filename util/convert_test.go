package util

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"
)

type testStringer struct{ v string }

func (s *testStringer) String() string { return s.v }

func TestToString(t *testing.T) {
	now := time.Date(2024, 3, 15, 13, 45, 56, 0, time.UTC)
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"nil", nil, ""},
		{"string", "hello", "hello"},
		{"bytes", []byte("hi"), "hi"},
		{"bool", true, "true"},
		{"int", int(-42), "-42"},
		{"int8", int8(-8), "-8"},
		{"int16", int16(16), "16"},
		{"int32", int32(32), "32"},
		{"int64", int64(64), "64"},
		{"uint", uint(7), "7"},
		{"uint8", uint8(8), "8"},
		{"uint16", uint16(16), "16"},
		{"uint32", uint32(32), "32"},
		{"uint64", uint64(64), "64"},
		{"float32", float32(1.5), "1.5"},
		{"float64", 2.25, "2.25"},
		{"json number", json.Number("123.5"), "123.5"},
		{"time", now, "2024-03-15T13:45:56Z"},
		{"stringer", &testStringer{v: "via-stringer"}, "via-stringer"},
		{"typed nil stringer", (*testStringer)(nil), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ToString(tc.in); got != tc.want {
				t.Fatalf("ToString(%T) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestToInt(t *testing.T) {
	valid := []struct {
		in   any
		want int
	}{
		{"42", 42},
		{" -7 ", -7},
		{[]byte("8"), 8},
		{json.Number("9"), 9},
		{int8(3), 3},
		{int64(123), 123},
		{uint32(5), 5},
		{float64(2.0), 2},
		{float32(-4), -4},
	}
	for _, tc := range valid {
		got, err := ToInt(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ToInt(%#v) = %d, %v; want %d, nil", tc.in, got, err, tc.want)
		}
	}

	invalid := []any{
		nil, "", "  ", "abc", "1.5", true, []string{"1"},
		float64(1.5), math.NaN(), math.Inf(1), math.Inf(-1),
		uint64(math.MaxUint64), math.Ldexp(1, 63),
	}
	for _, in := range invalid {
		if got, err := ToInt(in); err == nil {
			t.Fatalf("ToInt(%#v) = %d, want error", in, got)
		}
	}
	if got := ToIntDefault("bad", 99); got != 99 {
		t.Fatalf("ToIntDefault fallback = %d", got)
	}
	if got := ToIntDefault("12", 99); got != 12 {
		t.Fatalf("ToIntDefault valid = %d", got)
	}
}

func TestToInt64(t *testing.T) {
	got, err := ToInt64("9223372036854775807")
	if err != nil || got != math.MaxInt64 {
		t.Fatalf("ToInt64 max = %d, %v", got, err)
	}
	got, err = ToInt64(float64(-9223372036854775808.0))
	if err != nil || got != math.MinInt64 {
		t.Fatalf("ToInt64 min float = %d, %v", got, err)
	}
	for _, in := range []any{
		"9223372036854775808", uint64(math.MaxUint64),
		math.Ldexp(1, 63), math.Nextafter(-9223372036854775808.0, math.Inf(-1)),
	} {
		if _, err := ToInt64(in); err == nil {
			t.Fatalf("ToInt64(%#v) should fail", in)
		}
	}
	if got := ToInt64Default("bad", 7); got != 7 {
		t.Fatalf("ToInt64Default = %d", got)
	}
}

func TestToUint(t *testing.T) {
	if got, err := ToUint("42"); err != nil || got != 42 {
		t.Fatalf("ToUint = %d, %v", got, err)
	}
	if got, err := ToUint64(uint64(math.MaxUint64)); err != nil || got != math.MaxUint64 {
		t.Fatalf("ToUint64 max = %d, %v", got, err)
	}
	if got, err := ToUint64(2.0); err != nil || got != 2 {
		t.Fatalf("ToUint64 float = %d, %v", got, err)
	}
	for _, in := range []any{
		-1, int64(-1), "-1", -0.5, 1.5, math.NaN(), math.Inf(1),
		math.Ldexp(1, 64), true, nil, "x",
	} {
		if _, err := ToUint64(in); err == nil {
			t.Fatalf("ToUint64(%#v) should fail", in)
		}
	}
}

func TestToFloat64(t *testing.T) {
	valid := []struct {
		in   any
		want float64
	}{
		{"3.14", 3.14},
		{" -2.5 ", -2.5},
		{[]byte("1e2"), 100},
		{json.Number("0.5"), 0.5},
		{int(2), 2},
		{int8(-3), -3},
		{uint8(4), 4},
		{float32(1.5), 1.5},
	}
	for _, tc := range valid {
		got, err := ToFloat64(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ToFloat64(%#v) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
	for _, in := range []any{
		nil, "", "abc", "NaN", "Inf", "+Inf", math.NaN(), math.Inf(-1), true,
	} {
		if _, err := ToFloat64(in); err == nil {
			t.Fatalf("ToFloat64(%#v) should fail", in)
		}
	}
	if got := ToFloat64Default("bad", 1.5); got != 1.5 {
		t.Fatalf("ToFloat64Default = %v", got)
	}
}

func TestToBool(t *testing.T) {
	trueInputs := []any{true, "true", " TRUE ", "1", "yes", "Y", "on", 1, uint8(1), 1.0}
	for _, in := range trueInputs {
		if got, err := ToBool(in); err != nil || !got {
			t.Fatalf("ToBool(%#v) = %v, %v; want true", in, got, err)
		}
	}
	falseInputs := []any{false, "false", " 0 ", "no", "N", "off", 0, uint8(0), 0.0}
	for _, in := range falseInputs {
		if got, err := ToBool(in); err != nil || got {
			t.Fatalf("ToBool(%#v) = %v, %v; want false", in, got, err)
		}
	}
	for _, in := range []any{nil, "", "maybe", "2", 2, -1, 0.5, math.NaN()} {
		if _, err := ToBool(in); err == nil {
			t.Fatalf("ToBool(%#v) should fail", in)
		}
	}
	if got := ToBoolDefault("bad", true); !got {
		t.Fatal("ToBoolDefault should return fallback true")
	}
}

func TestConversionErrorsMentionTarget(t *testing.T) {
	if _, err := ToInt("not-a-number"); err == nil || !strings.Contains(err.Error(), "int") {
		t.Fatalf("unexpected error: %v", err)
	}
}
