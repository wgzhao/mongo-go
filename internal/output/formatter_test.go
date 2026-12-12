package output

import (
	"bytes"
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
