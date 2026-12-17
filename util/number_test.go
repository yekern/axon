package util

import (
	"math"
	"testing"
)

func TestClamp(t *testing.T) {
	if got := Clamp(5, 1, 10); got != 5 {
		t.Fatalf("Clamp inside = %d", got)
	}
	if got := Clamp(-1, 1, 10); got != 1 {
		t.Fatalf("Clamp low = %d", got)
	}
	if got := Clamp(11, 1, 10); got != 10 {
		t.Fatalf("Clamp high = %d", got)
	}
	if got := Clamp(5, 10, 1); got != 5 {
		t.Fatalf("Clamp swapped bounds = %d", got)
	}
	if got := Clamp(1.5, 0.0, 1.0); got != 1.0 {
		t.Fatalf("Clamp float = %v", got)
	}
}

func TestRoundFloorCeil(t *testing.T) {
	cases := []struct {
		name string
		got  float64
		want float64
	}{
		{"round 2", Round(1.2345, 2), 1.23},
		{"round up", Round(1.235, 2), 1.24},
		{"round 0", Round(12.6, 0), 13},
		{"round negative", Round(1234, -2), 1200},
		{"floor 2", Floor(1.239, 2), 1.23},
		{"ceil 2", Ceil(1.231, 2), 1.24},
		{"floor negative", Floor(1299, -2), 1200},
		{"ceil negative", Ceil(1201, -2), 1300},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %v, want %v", tc.name, tc.got, tc.want)
		}
	}
	if math.IsNaN(Round(math.NaN(), 2)) == false {
		t.Error("Round(NaN) should stay NaN")
	}
	if !math.IsInf(Round(math.Inf(1), 2), 1) {
		t.Error("Round(+Inf) should stay +Inf")
	}
	if got := Round(1e308, 2); math.IsInf(got, 0) || got != 1e308 {
		t.Fatalf("Round(large finite) = %v, want 1e308", got)
	}
	if got := Floor(-1e308, 2); math.IsInf(got, 0) || got != -1e308 {
		t.Fatalf("Floor(large negative) = %v, want -1e308", got)
	}
}

func TestFormatFloatAndThousands(t *testing.T) {
	if got := FormatFloat(1.2, 2); got != "1.20" {
		t.Fatalf("FormatFloat = %q", got)
	}
	if got := FormatFloat(1.239, 2); got != "1.24" {
		t.Fatalf("FormatFloat round = %q", got)
	}
	if got := FormatFloat(12.6, -1); got != "13" {
		t.Fatalf("FormatFloat negative places = %q", got)
	}
	thousands := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{12, "12"},
		{123, "123"},
		{1234, "1,234"},
		{1234567, "1,234,567"},
		{-1234, "-1,234"},
		{math.MinInt64, "-9,223,372,036,854,775,808"},
	}
	for _, tc := range thousands {
		if got := FormatThousands(tc.in); got != tc.want {
			t.Errorf("FormatThousands(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestDivide(t *testing.T) {
	if got, err := Divide(7, 2); err != nil || got != 3.5 {
		t.Fatalf("Divide = %v, %v", got, err)
	}
	if _, err := Divide(1, 0); err == nil {
		t.Fatal("Divide by zero should error")
	}
}
