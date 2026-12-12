package output

import (
	"bytes"
	"strings"
	"testing"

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
