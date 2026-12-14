package bsonutil

import (
	"fmt"
	"math"
	"time"
)

var isoDateLayouts = []string{
	time.RFC3339Nano,
	time.RFC3339,
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
	"2006-01-02",
}

// ParseISODate parses an ISO-8601 date/time string into UTC time.Time.
func ParseISODate(s string) (time.Time, error) {
	for _, layout := range isoDateLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized ISO-8601 date format")
}

// ExactInt64 converts exact integer Go/BSON values (int, int32, int64) to int64.
// Floating-point values return (0, false) so callers can preserve exact vs float semantics.
func ExactInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

// ToInt64 converts integer or finite in-range float64 Go/BSON numeric values to int64.
func ToInt64(v any) (int64, bool) {
	if n, ok := ExactInt64(v); ok {
		return n, true
	}
	if f, ok := v.(float64); ok && !math.IsNaN(f) && !math.IsInf(f, 0) && f >= float64(math.MinInt64) && f < float64(math.MaxInt64) {
		return int64(f), true
	}
	return 0, false
}
