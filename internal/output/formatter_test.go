package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestPrettyAndEJSONFormat(t *testing.T) {
	oid, _ := bson.ObjectIDFromHex("656565656565656565656565")
	doc := bson.D{
		{Key: "_id", Value: oid},
		{Key: "name", Value: "alice"},
		{Key: "tags", Value: bson.A{"go", "mongo"}},
	}

	var buf bytes.Buffer
	f := New(&buf, "", false)
	pretty := f.Format(doc)
	if !strings.Contains(pretty, "ObjectId('656565656565656565656565')") {
		t.Fatalf("expected ObjectId in pretty output, got:\n%s", pretty)
	}
	if !strings.Contains(pretty, "[ 'go', 'mongo' ]") {
		t.Fatalf("expected compact primitive array, got:\n%s", pretty)
	}

	ef := New(&buf, "relaxed", false)
	ejson := ef.Format(doc)
	if !strings.Contains(ejson, `"$oid": "656565656565656565656565"`) {
		t.Fatalf("expected $oid in relaxed EJSON, got:\n%s", ejson)
	}

	arrJSON := ef.Format([]bson.D{doc})
	if !strings.HasPrefix(arrJSON, "[\n") || !strings.Contains(arrJSON, `"$oid": "656565656565656565656565"`) {
		t.Fatalf("expected JSON array in relaxed EJSON for []bson.D, got:\n%s", arrJSON)
	}
}

func TestRelaxedEJSONDateMilliseconds(t *testing.T) {
	tZero := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tOne := time.Date(2026, 1, 2, 3, 4, 5, 100*int(time.Millisecond), time.UTC)
	tFull := time.Date(2026, 1, 2, 3, 4, 5, 123*int(time.Millisecond), time.UTC)

	doc := bson.D{
		{Key: "zero", Value: bson.NewDateTimeFromTime(tZero)},
		{Key: "one", Value: bson.NewDateTimeFromTime(tOne)},
		{Key: "full", Value: bson.NewDateTimeFromTime(tFull)},
	}

	var buf bytes.Buffer
	relaxed := New(&buf, "relaxed", false).Format(doc)
	if !strings.Contains(relaxed, `"$date": "2026-01-02T03:04:05.000Z"`) {
		t.Fatalf("expected .000Z in relaxed EJSON, got:\n%s", relaxed)
	}
	if !strings.Contains(relaxed, `"$date": "2026-01-02T03:04:05.100Z"`) {
		t.Fatalf("expected .100Z in relaxed EJSON, got:\n%s", relaxed)
	}
	if !strings.Contains(relaxed, `"$date": "2026-01-02T03:04:05.123Z"`) {
		t.Fatalf("expected .123Z in relaxed EJSON, got:\n%s", relaxed)
	}

	arrRelaxed := New(&buf, "relaxed", false).Format([]bson.D{doc})
	if !strings.Contains(arrRelaxed, `"$date": "2026-01-02T03:04:05.000Z"`) {
		t.Fatalf("expected .000Z in relaxed EJSON slice, got:\n%s", arrRelaxed)
	}

	canonical := New(&buf, "canonical", false).Format(doc)
	if !strings.Contains(canonical, `"$numberLong"`) {
		t.Fatalf("expected canonical $date with $numberLong, got:\n%s", canonical)
	}
}

func TestPrettyDeterministicMapOrder(t *testing.T) {
	f := New(&bytes.Buffer{}, "", false)
	m1 := bson.M{"zeta": 1, "alpha": 2, "mid": 3, "beta": 4}
	m2 := map[string]any{"zeta": 1, "alpha": 2, "mid": 3, "beta": 4}
	want := "{\n  alpha: 2,\n  beta: 4,\n  mid: 3,\n  zeta: 1\n}"
	for i := 0; i < 20; i++ {
		if got := f.Format(m1); got != want {
			t.Fatalf("bson.M non-deterministic output:\ngot:\n%s\nwant:\n%s", got, want)
		}
		if got := f.Format(m2); got != want {
			t.Fatalf("map[string]any non-deterministic output:\ngot:\n%s\nwant:\n%s", got, want)
		}
	}
}

func TestExtJSONSafetyAndStreamError(t *testing.T) {
	ef := New(&bytes.Buffer{}, "relaxed", false)

	// Unmarshalable values in formatExtJSON must still yield valid JSON (never raw %v).
	unmarshalable := func() {}
	outScalar := ef.Format(unmarshalable)
	if !json.Valid([]byte(outScalar)) {
		t.Fatalf("formatExtJSON produced invalid JSON for func value: %q", outScalar)
	}
	outSlice := ef.Format([]bson.D{{{Key: "bad", Value: unmarshalable}}})
	if !json.Valid([]byte(outSlice)) {
		t.Fatalf("formatExtJSON produced invalid JSON for []bson.D with unmarshalable field: %q", outSlice)
	}

	// JSONStreamWriter.Write must return an error on marshal failure without corrupting output.
	var streamBuf bytes.Buffer
	jw := NewJSONStreamWriter(&streamBuf, false)
	if err := jw.Write(bson.D{{Key: "ok", Value: int32(1)}}); err != nil {
		t.Fatalf("valid doc Write failed: %v", err)
	}
	beforeErr := streamBuf.String()
	if err := jw.Write(bson.D{{Key: "bad", Value: unmarshalable}}); err == nil {
		t.Fatal("expected error when streaming unmarshalable BSON document")
	}
	if streamBuf.String() != beforeErr {
		t.Fatalf("failed Write mutated stream buffer:\nbefore: %q\nafter:  %q", beforeErr, streamBuf.String())
	}
}

func TestWriteArrayVisibleWidthWithANSI(t *testing.T) {
	// 6 short strings: visible length is "[ 'alpha', 'beta', 'gamma', 'delta', 'epsil', 'zeta' ]" = 54 <= 80,
	// while raw length with ANSI color escapes exceeds 80 bytes.
	arr := bson.A{"alpha", "beta", "gamma", "delta", "epsil", "zeta"}
	plain := New(&bytes.Buffer{}, "", false).Format(arr)
	colored := New(&bytes.Buffer{}, "", true).Format(arr)
	if strings.Contains(plain, "\n") {
		t.Fatalf("expected plain short array on single line, got:\n%s", plain)
	}
	if strings.Contains(colored, "\n") {
		t.Fatalf("expected colored short array to stay on single line (visible width <= 80), got:\n%q", colored)
	}
}
