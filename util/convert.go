// Package util provides small, dependency-free helpers commonly used by web
// applications: string processing, slice utilities, date/time formatting and
// parsing, number helpers, and flexible scalar conversions (for query/form
// parameters, JSON numbers, environment values, etc.).
package util

import (
	"encoding"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
)

const (
	minInt64Float = -9223372036854775808.0 // -2^63
	maxInt64Float = 9223372036854775808.0  // 2^63 (exclusive)
	maxUint64F    = 18446744073709551616.0 // 2^64 (exclusive)
)

// ToString converts a scalar value to its string representation. nil and typed
// nil pointers return "". []byte is treated as a UTF-8 string; time.Time uses
// RFC3339; bool uses "true"/"false"; fmt.Stringer and encoding.TextMarshaler
// are honored for other types.
func ToString(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int8:
		return strconv.FormatInt(int64(x), 10)
	case int16:
		return strconv.FormatInt(int64(x), 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case int64:
		return strconv.FormatInt(x, 10)
	case uint:
		return strconv.FormatUint(uint64(x), 10)
	case uint8:
		return strconv.FormatUint(uint64(x), 10)
	case uint16:
		return strconv.FormatUint(uint64(x), 10)
	case uint32:
		return strconv.FormatUint(uint64(x), 10)
	case uint64:
		return strconv.FormatUint(x, 10)
	case uintptr:
		return strconv.FormatUint(uint64(x), 10)
	case float32:
		return strconv.FormatFloat(float64(x), 'f', -1, 32)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case time.Time:
		return x.Format(time.RFC3339)
	case fmt.Stringer:
		if isNilValue(x) {
			return ""
		}
		return x.String()
	case encoding.TextMarshaler:
		if isNilValue(x) {
			return ""
		}
		if b, err := x.MarshalText(); err == nil {
			return string(b)
		}
	}
	if isNilValue(v) {
		return ""
	}
	return fmt.Sprint(v)
}

// ToInt converts v to int. Strings are parsed as base-10 integers; numeric
// types are range-checked; floats must be integral and finite; bool is rejected.
func ToInt(v any) (int, error) {
	switch x := v.(type) {
	case string:
		n, err := parseIntText(x, strconv.IntSize)
		if err != nil {
			return 0, err
		}
		return int(n), nil
	case []byte:
		n, err := parseIntText(string(x), strconv.IntSize)
		if err != nil {
			return 0, err
		}
		return int(n), nil
	case json.Number:
		n, err := parseIntText(x.String(), strconv.IntSize)
		if err != nil {
			return 0, err
		}
		return int(n), nil
	case int:
		return x, nil
	case int8:
		return int(x), nil
	case int16:
		return int(x), nil
	case int32:
		return int(x), nil
	case int64:
		if strconv.IntSize == 32 && (x < math.MinInt32 || x > math.MaxInt32) {
			return 0, overflowErr(v, "int")
		}
		return int(x), nil
	case uint:
		if uint64(x) > uint64(math.MaxInt) {
			return 0, overflowErr(v, "int")
		}
		return int(x), nil
	case uint8:
		return int(x), nil
	case uint16:
		return int(x), nil
	case uint32:
		if uint64(x) > uint64(math.MaxInt) {
			return 0, overflowErr(v, "int")
		}
		return int(x), nil
	case uint64:
		if x > uint64(math.MaxInt) {
			return 0, overflowErr(v, "int")
		}
		return int(x), nil
	case float32:
		return floatToInt(float64(x), v, "int")
	case float64:
		return floatToInt(x, v, "int")
	default:
		return 0, invalidErr(v, "int")
	}
}

// ToInt64 converts v to int64 with the same rules as ToInt.
func ToInt64(v any) (int64, error) {
	switch x := v.(type) {
	case string:
		return parseIntText(x, 64)
	case []byte:
		return parseIntText(string(x), 64)
	case json.Number:
		return parseIntText(x.String(), 64)
	case int:
		return int64(x), nil
	case int8:
		return int64(x), nil
	case int16:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case int64:
		return x, nil
	case uint:
		if uint64(x) > math.MaxInt64 {
			return 0, overflowErr(v, "int64")
		}
		return int64(x), nil
	case uint8:
		return int64(x), nil
	case uint16:
		return int64(x), nil
	case uint32:
		return int64(x), nil
	case uint64:
		if x > math.MaxInt64 {
			return 0, overflowErr(v, "int64")
		}
		return int64(x), nil
	case float32:
		return floatToInt64(float64(x), v, "int64")
	case float64:
		return floatToInt64(x, v, "int64")
	default:
		return 0, invalidErr(v, "int64")
	}
}

// ToUint converts v to uint with the same rules as ToInt.
func ToUint(v any) (uint, error) {
	u, err := ToUint64(v)
	if err != nil {
		return 0, err
	}
	if strconv.IntSize == 32 && u > uint64(^uint32(0)) {
		return 0, overflowErr(v, "uint")
	}
	return uint(u), nil
}

// ToUint64 converts v to uint64. Negative numbers are rejected.
func ToUint64(v any) (uint64, error) {
	switch x := v.(type) {
	case string:
		return parseUintText(x)
	case []byte:
		return parseUintText(string(x))
	case json.Number:
		return parseUintText(x.String())
	case int:
		if x < 0 {
			return 0, overflowErr(v, "uint64")
		}
		return uint64(x), nil
	case int8:
		if x < 0 {
			return 0, overflowErr(v, "uint64")
		}
		return uint64(x), nil
	case int16:
		if x < 0 {
			return 0, overflowErr(v, "uint64")
		}
		return uint64(x), nil
	case int32:
		if x < 0 {
			return 0, overflowErr(v, "uint64")
		}
		return uint64(x), nil
	case int64:
		if x < 0 {
			return 0, overflowErr(v, "uint64")
		}
		return uint64(x), nil
	case uint:
		return uint64(x), nil
	case uint8:
		return uint64(x), nil
	case uint16:
		return uint64(x), nil
	case uint32:
		return uint64(x), nil
	case uint64:
		return x, nil
	case float32:
		return floatToUint64(float64(x), v)
	case float64:
		return floatToUint64(x, v)
	default:
		return 0, invalidErr(v, "uint64")
	}
}

// ToFloat64 converts v to float64. Strings are parsed with strconv.ParseFloat;
// NaN and +Inf/-Inf are rejected.
func ToFloat64(v any) (float64, error) {
	switch x := v.(type) {
	case string:
		return parseFloatText(x)
	case []byte:
		return parseFloatText(string(x))
	case json.Number:
		return parseFloatText(x.String())
	case int:
		return float64(x), nil
	case int8:
		return float64(x), nil
	case int16:
		return float64(x), nil
	case int32:
		return float64(x), nil
	case int64:
		return float64(x), nil
	case uint:
		return float64(x), nil
	case uint8:
		return float64(x), nil
	case uint16:
		return float64(x), nil
	case uint32:
		return float64(x), nil
	case uint64:
		return float64(x), nil
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, invalidErr(v, "float64")
		}
		return f, nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, invalidErr(v, "float64")
		}
		return x, nil
	default:
		return 0, invalidErr(v, "float64")
	}
}

// ToBool converts v to bool. Accepted string values (case-insensitive, trimmed)
// are true/false, 1/0, t/f, yes/no, y/n, on/off; numeric values accept only 0
// and 1.
func ToBool(v any) (bool, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		return parseBoolText(x)
	case []byte:
		return parseBoolText(string(x))
	case json.Number:
		return parseBoolText(x.String())
	case int:
		return intToBool(int64(x), v)
	case int8:
		return intToBool(int64(x), v)
	case int16:
		return intToBool(int64(x), v)
	case int32:
		return intToBool(int64(x), v)
	case int64:
		return intToBool(x, v)
	case uint:
		return uintToBool(uint64(x), v)
	case uint8:
		return uintToBool(uint64(x), v)
	case uint16:
		return uintToBool(uint64(x), v)
	case uint32:
		return uintToBool(uint64(x), v)
	case uint64:
		return uintToBool(x, v)
	case float32:
		return floatToBool(float64(x), v)
	case float64:
		return floatToBool(x, v)
	default:
		return false, invalidErr(v, "bool")
	}
}

// ToIntDefault is ToInt returning fallback when conversion fails.
func ToIntDefault(v any, fallback int) int {
	if n, err := ToInt(v); err == nil {
		return n
	}
	return fallback
}

// ToInt64Default is ToInt64 returning fallback when conversion fails.
func ToInt64Default(v any, fallback int64) int64 {
	if n, err := ToInt64(v); err == nil {
		return n
	}
	return fallback
}

// ToFloat64Default is ToFloat64 returning fallback when conversion fails.
func ToFloat64Default(v any, fallback float64) float64 {
	if f, err := ToFloat64(v); err == nil {
		return f
	}
	return fallback
}

// ToBoolDefault is ToBool returning fallback when conversion fails.
func ToBoolDefault(v any, fallback bool) bool {
	if b, err := ToBool(v); err == nil {
		return b
	}
	return fallback
}

func parseIntText(text string, bitSize int) (int64, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return 0, invalidErr(text, "integer")
	}
	n, err := strconv.ParseInt(s, 10, bitSize)
	if err != nil {
		return 0, fmt.Errorf("util: convert %q to int%d: %w", text, bitSize, err)
	}
	return n, nil
}

func parseUintText(text string) (uint64, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return 0, invalidErr(text, "uint64")
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("util: convert %q to uint64: %w", text, err)
	}
	return n, nil
}

func parseFloatText(text string) (float64, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return 0, invalidErr(text, "float64")
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("util: convert %q to float64: %w", text, err)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, invalidErr(text, "float64")
	}
	return f, nil
}

func parseBoolText(text string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "1", "t", "true", "yes", "y", "on":
		return true, nil
	case "0", "f", "false", "no", "n", "off":
		return false, nil
	default:
		return false, fmt.Errorf("util: convert %q to bool: invalid value", text)
	}
}

func intToBool(n int64, v any) (bool, error) {
	switch n {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, invalidErr(v, "bool")
	}
}

func uintToBool(n uint64, v any) (bool, error) {
	switch n {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, invalidErr(v, "bool")
	}
}

func floatToBool(f float64, v any) (bool, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return false, invalidErr(v, "bool")
	}
	switch f {
	case 0:
		return false, nil
	case 1:
		return true, nil
	default:
		return false, invalidErr(v, "bool")
	}
}

func floatToInt(f float64, v any, target string) (int, error) {
	i, err := floatToInt64(f, v, target)
	if err != nil {
		return 0, err
	}
	if strconv.IntSize == 32 && (i < math.MinInt32 || i > math.MaxInt32) {
		return 0, overflowErr(v, target)
	}
	return int(i), nil
}

func floatToInt64(f float64, v any, target string) (int64, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, invalidErr(v, target)
	}
	if f < minInt64Float || f >= maxInt64Float {
		return 0, overflowErr(v, target)
	}
	return int64(f), nil
}

func floatToUint64(f float64, v any) (uint64, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, invalidErr(v, "uint64")
	}
	if f < 0 || f >= maxUint64F {
		return 0, overflowErr(v, "uint64")
	}
	return uint64(f), nil
}

func overflowErr(v any, target string) error {
	return fmt.Errorf("util: convert %T to %s: value out of range", v, target)
}

func invalidErr(v any, target string) error {
	return fmt.Errorf("util: cannot convert %T to %s", v, target)
}

func isNilValue(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return rv.IsNil()
	default:
		return false
	}
}
