package bsonutil

import (
	"math"
	"testing"
	"time"
)

func TestParseISODate(t *testing.T) {
	cases := []struct {
		in   string
		want time.Time
	}{
		{"2026-01-02T03:04:05.123Z", time.Date(2026, 1, 2, 3, 4, 5, 123000000, time.UTC)},
		{"2026-01-02T03:04:05Z", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		{"2026-01-02T03:04:05", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		{"2026-01-02 03:04:05", time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)},
		{"2026-01-02", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		got, err := ParseISODate(tc.in)
		if err != nil {
			t.Fatalf("ParseISODate(%q) failed: %v", tc.in, err)
		}
		if !got.Equal(tc.want) {
			t.Fatalf("ParseISODate(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	if _, err := ParseISODate("not-a-date"); err == nil {
		t.Fatal("expected error for invalid date")
	}
}

func TestInt64Conversions(t *testing.T) {
	if n, ok := ExactInt64(int32(42)); !ok || n != 42 {
		t.Fatalf("ExactInt64(int32) = (%d, %v)", n, ok)
	}
	if n, ok := ExactInt64(int64(99)); !ok || n != 99 {
		t.Fatalf("ExactInt64(int64) = (%d, %v)", n, ok)
	}
	if _, ok := ExactInt64(float64(1.5)); ok {
		t.Fatal("ExactInt64 must reject float64")
	}
	if n, ok := ToInt64(float64(3600.0)); !ok || n != 3600 {
		t.Fatalf("ToInt64(float64) = (%d, %v)", n, ok)
	}
	if _, ok := ToInt64(math.NaN()); ok {
		t.Fatal("ToInt64 must reject NaN")
	}
	if _, ok := ToInt64(math.Inf(1)); ok {
		t.Fatal("ToInt64 must reject +Inf")
	}
	if _, ok := ToInt64("123"); ok {
		t.Fatal("ToInt64 must reject string")
	}
}
