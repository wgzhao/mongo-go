package output

import (
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestFormatTable(t *testing.T) {
	if got := FormatTable(nil, nil); got != "(0 rows)" {
		t.Fatalf("expected (0 rows), got %q", got)
	}

	docs := []bson.D{
		{
			{Key: "name", Value: "Alice"},
			{Key: "age", Value: int32(28)},
			{Key: "profile", Value: bson.D{{Key: "city", Value: "北京"}}},
			{Key: "createdAt", Value: bson.NewDateTimeFromTime(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))},
		},
		{
			{Key: "name", Value: "Bob"},
			{Key: "age", Value: int32(31)},
			{Key: "profile", Value: bson.D{{Key: "city", Value: "Shanghai"}}},
			{Key: "createdAt", Value: nil},
		},
	}

	table := FormatTable(docs, []string{"name", "age", "profile.city", "createdAt"})
	for _, want := range []string{
		"| name",
		"| profile.city",
		"| Alice",
		"| 北京",
		"| 2026-01-02T03:04:05.000Z",
		"| null",
		"(2 rows)",
	} {
		if !strings.Contains(table, want) {
			t.Fatalf("expected %q in table output:\n%s", want, table)
		}
	}
}
