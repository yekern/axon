package util

import (
	"errors"
	"math"
	"strconv"
	"strings"
)

// Integer is the constraint for all built-in integer types.
type Integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 |
		~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}

// Float is the constraint for built-in floating-point types.
type Float interface {
	~float32 | ~float64
}

// Number is the constraint for built-in numeric types.
type Number interface {
	Integer | Float
}

// Clamp limits value to [min, max]. If min > max they are swapped.
func Clamp[T Number](value, min, max T) T {
	if min > max {
		min, max = max, min
	}
	if value < min {
		return min
	}
	if value > max {
		return max
	}
	return value
}

// Round rounds value to the given number of decimal places. Negative places
// round to tens, hundreds, etc. NaN and infinities are returned unchanged.
func Round(value float64, places int) float64 {
	return roundWith(value, places, math.Round)
}

// Floor rounds value down to the given number of decimal places.
func Floor(value float64, places int) float64 {
	return roundWith(value, places, math.Floor)
}

// Ceil rounds value up to the given number of decimal places.
func Ceil(value float64, places int) float64 {
	return roundWith(value, places, math.Ceil)
}

func roundWith(value float64, places int, fn func(float64) float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return value
	}
	if places == 0 {
		return fn(value)
	}
	// Beyond float64's meaningful decimal precision, scaling overflows or is
	// meaningless; clamp the shift to a safe range.
	if places > 15 {
		places = 15
	}
	if places < -15 {
		places = -15
	}
	pow := math.Pow10(places)
	if pow == 0 || math.IsInf(pow, 0) {
		return value
	}
	scaled := value * pow
	if math.IsInf(scaled, 0) {
		// The value is already far coarser than the requested precision;
		// avoid turning a finite value into ±Inf through rounding.
		return value
	}
	return fn(scaled) / pow
}

// FormatFloat formats value with a fixed number of decimal places. Negative
// places is treated as zero.
func FormatFloat(value float64, places int) string {
	if places < 0 {
		places = 0
	}
	return strconv.FormatFloat(value, 'f', places, 64)
}

// FormatThousands formats an integer with comma thousands separators, e.g.
// 1234567 -> "1,234,567" and -1234 -> "-1,234".
func FormatThousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	sign := ""
	if strings.HasPrefix(s, "-") {
		sign = "-"
		s = s[1:]
	}
	if len(s) <= 3 {
		return sign + s
	}
	var b strings.Builder
	b.Grow(len(sign) + len(s) + (len(s)-1)/3)
	b.WriteString(sign)
	first := len(s) % 3
	if first == 0 {
		first = 3
	}
	b.WriteString(s[:first])
	for i := first; i < len(s); i += 3 {
		b.WriteByte(',')
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// Divide returns a/b, or an error when b is zero.
func Divide(a, b float64) (float64, error) {
	if b == 0 {
		return 0, errors.New("util: division by zero")
	}
	return a / b, nil
}
