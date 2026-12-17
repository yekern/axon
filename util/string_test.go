package util

import (
	"reflect"
	"testing"
)

func TestStringHelpers(t *testing.T) {
	if !IsBlank(" \t\n") || IsBlank("x") {
		t.Fatal("IsBlank mismatch")
	}
	if got := Default("  ", "fallback"); got != "fallback" {
		t.Fatalf("Default blank = %q", got)
	}
	if got := Default(" value ", "fallback"); got != " value " {
		t.Fatalf("Default non-blank = %q", got)
	}

	if got := Truncate("你好世界", 3, "…"); got != "你好…" {
		t.Fatalf("Truncate unicode = %q", got)
	}
	if got := Truncate("你好世界", 1, "…"); got != "你" {
		t.Fatalf("Truncate suffix budget = %q", got)
	}
	if got := Truncate("ab", 5, "…"); got != "ab" {
		t.Fatalf("Truncate short = %q", got)
	}
	if got := Truncate("ab", 0, "…"); got != "" {
		t.Fatalf("Truncate zero = %q", got)
	}

	got := SplitAndTrim(" a, b , ,c ", ",")
	if !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Fatalf("SplitAndTrim = %#v", got)
	}
	if got := SplitAndTrim("", ","); len(got) != 0 || got == nil {
		t.Fatalf("SplitAndTrim empty = %#v", got)
	}
	if got := JoinNonEmpty("/", "a", "", " ", "b"); got != "a/b" {
		t.Fatalf("JoinNonEmpty = %q", got)
	}
	if !HasAnyPrefix("image/png", "video/", "image/") || HasAnyPrefix("image/png", "video/") {
		t.Fatal("HasAnyPrefix mismatch")
	}
	if !HasAnySuffix("report.pdf", ".txt", ".pdf") || HasAnySuffix("report.pdf", ".txt") {
		t.Fatal("HasAnySuffix mismatch")
	}
	if !ContainsAny("hello world", "xyz", "world") || ContainsAny("hello", "xyz") {
		t.Fatal("ContainsAny mismatch")
	}
	if got := ReverseString("你好ab"); got != "ba好你" {
		t.Fatalf("ReverseString = %q", got)
	}
}

func TestCaseConversion(t *testing.T) {
	snakeCases := []struct{ in, want string }{
		{"User", "user"},
		{"UserOrder", "user_order"},
		{"user_order", "user_order"},
		{"user", "user"},
		{"HTTPServer", "http_server"},
		{"userID", "user_id"},
		{"user-order", "user_order"},
		{"user name", "user_name"},
		{"  Order2Item  ", "order2_item"},
	}
	for _, tc := range snakeCases {
		if got := ToSnakeCase(tc.in); got != tc.want {
			t.Errorf("ToSnakeCase(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	pascalCases := []struct{ in, want string }{
		{"User", "User"},
		{"UserOrder", "UserOrder"},
		{"user_order", "UserOrder"},
		{"user", "User"},
		{"HTTPServer", "HTTPServer"},
		{"userID", "UserID"},
		{"user-order name", "UserOrderName"},
	}
	for _, tc := range pascalCases {
		if got := ToPascalCase(tc.in); got != tc.want {
			t.Errorf("ToPascalCase(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := ToCamelCase("user_order"); got != "userOrder" {
		t.Fatalf("ToCamelCase = %q", got)
	}
	if got := ToCamelCase(""); got != "" {
		t.Fatalf("ToCamelCase empty = %q", got)
	}
	if got := ToKebabCase("UserOrder"); got != "user-order" {
		t.Fatalf("ToKebabCase = %q", got)
	}
}
