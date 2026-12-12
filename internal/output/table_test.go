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

func TestFormatCSVTSVMarkdown(t *testing.T) {
	docs := []bson.D{
		{
			{Key: "name", Value: `Alice, "A"`},
			{Key: "note", Value: "line1\nline2|pipe"},
			{Key: "age", Value: int32(30)},
		},
		{
			{Key: "name", Value: "Bob\tB"},
			{Key: "note", Value: nil},
			{Key: "age", Value: int32(25)},
		},
	}
	cols := []string{"name", "note", "age"}

	csvOut := FormatCSV(docs, cols)
	if !strings.HasPrefix(csvOut, "name,note,age\n") {
		t.Fatalf("unexpected CSV header:\n%s", csvOut)
	}
	if !strings.Contains(csvOut, `"Alice, ""A"""`) {
		t.Fatalf("expected RFC4180 quoted CSV field:\n%s", csvOut)
	}
	if !strings.Contains(csvOut, "\"line1\nline2|pipe\"") {
		t.Fatalf("expected quoted newline in CSV:\n%s", csvOut)
	}
	if emptyCSV := FormatCSV(nil, cols); emptyCSV != "name,note,age" {
		t.Fatalf("empty CSV with columns expected header only, got %q", emptyCSV)
	}

	tsvOut := FormatTSV(docs, cols)
	if !strings.HasPrefix(tsvOut, "name\tnote\tage\n") {
		t.Fatalf("unexpected TSV header:\n%s", tsvOut)
	}
	if !strings.Contains(tsvOut, `Bob\tB`) || !strings.Contains(tsvOut, `line1\nline2|pipe`) {
		t.Fatalf("expected escaped tab/newline in TSV:\n%s", tsvOut)
	}

	mdOut := FormatMarkdown(docs, cols)
	if !strings.Contains(mdOut, "| name | note | age |\n| --- | --- | --- |\n") {
		t.Fatalf("unexpected Markdown header:\n%s", mdOut)
	}
	if !strings.Contains(mdOut, `line1\\nline2\|pipe`) {
		t.Fatalf("expected escaped backslash and pipe in Markdown:\n%s", mdOut)
	}
	if emptyMD := FormatMarkdown(nil, cols); emptyMD != "(0 rows)" {
		t.Fatalf("empty Markdown expected (0 rows), got %q", emptyMD)
	}

	// Single-column empty string row must not be stripped by FormatCSV.
	singleEmpty := FormatCSV([]bson.D{{{Key: "a", Value: ""}}}, []string{"a"})
	if singleEmpty != "a\n" {
		t.Fatalf("single-column empty CSV row expected %q, got %q", "a\n", singleEmpty)
	}

	// Backslash before pipe in Markdown must be escaped before pipe.
	bsPipeMD := FormatMarkdown([]bson.D{{{Key: "v", Value: `x\|y`}}}, []string{"v"})
	if !strings.Contains(bsPipeMD, `| x\\\|y |`) {
		t.Fatalf("expected escaped backslash+pipe in Markdown, got:\n%s", bsPipeMD)
	}
}
