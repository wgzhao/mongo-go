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

func TestStreamWriters(t *testing.T) {
	docs := []bson.D{
		{{Key: "name", Value: "Alice"}, {Key: "age", Value: int32(30)}},
		{{Key: "name", Value: "Bob"}, {Key: "age", Value: int32(25)}},
	}

	// JSONStreamWriter matches Format([]bson.D) byte-for-byte
	var jsonBuf strings.Builder
	jw := NewJSONStreamWriter(&jsonBuf, false)
	for _, d := range docs {
		if err := jw.Write(d); err != nil {
			t.Fatalf("JSONStreamWriter.Write: %v", err)
		}
	}
	if err := jw.Close(); err != nil {
		t.Fatalf("JSONStreamWriter.Close: %v", err)
	}
	wantJSON := New(nil, "relaxed", false).Format(docs) + "\n"
	if jsonBuf.String() != wantJSON {
		t.Fatalf("JSONStreamWriter mismatch:\ngot:\n%s\nwant:\n%s", jsonBuf.String(), wantJSON)
	}

	var emptyJSON strings.Builder
	ejw := NewJSONStreamWriter(&emptyJSON, false)
	if err := ejw.Close(); err != nil {
		t.Fatalf("empty JSONStreamWriter.Close: %v", err)
	}
	if emptyJSON.String() != "[]\n" {
		t.Fatalf("expected []\\n, got %q", emptyJSON.String())
	}

	// CSVStreamWriter with header discovery across > defaultHeaderSampleSize rows
	var csvBuf strings.Builder
	cw := NewCSVStreamWriter(&csvBuf, nil)
	for i := 0; i < 120; i++ {
		if err := cw.Write(bson.D{{Key: "k", Value: int32(i)}, {Key: "v", Value: "row"}}); err != nil {
			t.Fatalf("CSVStreamWriter.Write: %v", err)
		}
	}
	if err := cw.Close(); err != nil {
		t.Fatalf("CSVStreamWriter.Close: %v", err)
	}
	csvLines := strings.Split(strings.TrimSuffix(csvBuf.String(), "\n"), "\n")
	if len(csvLines) != 121 || csvLines[0] != "k,v" || csvLines[120] != "119,row" {
		t.Fatalf("unexpected CSV stream output: lines=%d first=%q last=%q", len(csvLines), csvLines[0], csvLines[len(csvLines)-1])
	}

	// TSVStreamWriter
	var tsvBuf strings.Builder
	tw := NewTSVStreamWriter(&tsvBuf, []string{"name", "age"})
	for _, d := range docs {
		if err := tw.Write(d); err != nil {
			t.Fatalf("TSVStreamWriter.Write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("TSVStreamWriter.Close: %v", err)
	}
	if got := strings.TrimSuffix(tsvBuf.String(), "\n"); got != FormatTSV(docs, []string{"name", "age"}) {
		t.Fatalf("TSVStreamWriter mismatch:\ngot:\n%s\nwant:\n%s", got, FormatTSV(docs, []string{"name", "age"}))
	}

	// MarkdownStreamWriter (non-empty and empty)
	var mdBuf strings.Builder
	mw := NewMarkdownStreamWriter(&mdBuf, nil)
	for _, d := range docs {
		if err := mw.Write(d); err != nil {
			t.Fatalf("MarkdownStreamWriter.Write: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("MarkdownStreamWriter.Close: %v", err)
	}
	if got := strings.TrimSuffix(mdBuf.String(), "\n"); got != FormatMarkdown(docs, nil) {
		t.Fatalf("MarkdownStreamWriter mismatch:\ngot:\n%s\nwant:\n%s", got, FormatMarkdown(docs, nil))
	}

	var emptyMD strings.Builder
	emw := NewMarkdownStreamWriter(&emptyMD, nil)
	if err := emw.Close(); err != nil {
		t.Fatalf("empty MarkdownStreamWriter.Close: %v", err)
	}
	if emptyMD.String() != "(0 rows)\n" {
		t.Fatalf("expected (0 rows)\\n, got %q", emptyMD.String())
	}

	// FormatTableWithFooter
	tbl := FormatTableWithFooter(docs, []string{"name"}, "(rows 1-2)")
	if !strings.HasSuffix(tbl, "(rows 1-2)") {
		t.Fatalf("expected custom footer (rows 1-2), got:\n%s", tbl)
	}
}

func TestStreamWritersEmptyDocsBoundedSampling(t *testing.T) {
	// Writing > defaultHeaderSampleSize empty documents must not grow the header
	// sample buffer unboundedly; sampling stops once the cap is reached.
	const totalDocs = defaultHeaderSampleSize + 50

	var csvBuf strings.Builder
	cw := NewCSVStreamWriter(&csvBuf, nil)
	for i := 0; i < totalDocs; i++ {
		if err := cw.Write(bson.D{}); err != nil {
			t.Fatalf("CSVStreamWriter.Write(%d): %v", i, err)
		}
	}
	if !cw.base.samplingDone || len(cw.base.buf) != 0 {
		t.Fatalf("expected CSV samplingDone=true and cleared buf, got samplingDone=%v len(buf)=%d", cw.base.samplingDone, len(cw.base.buf))
	}
	if err := cw.Close(); err != nil {
		t.Fatalf("CSVStreamWriter.Close: %v", err)
	}
	if csvBuf.String() != "" {
		t.Fatalf("expected empty CSV output for all-empty docs, got %q", csvBuf.String())
	}

	var tsvBuf strings.Builder
	tw := NewTSVStreamWriter(&tsvBuf, nil)
	for i := 0; i < totalDocs; i++ {
		if err := tw.Write(bson.D{}); err != nil {
			t.Fatalf("TSVStreamWriter.Write(%d): %v", i, err)
		}
	}
	if !tw.base.samplingDone || len(tw.base.buf) != 0 {
		t.Fatalf("expected TSV samplingDone=true and cleared buf, got samplingDone=%v len(buf)=%d", tw.base.samplingDone, len(tw.base.buf))
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("TSVStreamWriter.Close: %v", err)
	}
	if tsvBuf.String() != "" {
		t.Fatalf("expected empty TSV output for all-empty docs, got %q", tsvBuf.String())
	}

	var mdBuf strings.Builder
	mw := NewMarkdownStreamWriter(&mdBuf, nil)
	for i := 0; i < totalDocs; i++ {
		if err := mw.Write(bson.D{}); err != nil {
			t.Fatalf("MarkdownStreamWriter.Write(%d): %v", i, err)
		}
	}
	if !mw.base.samplingDone || len(mw.base.buf) != 0 {
		t.Fatalf("expected Markdown samplingDone=true and cleared buf, got samplingDone=%v len(buf)=%d", mw.base.samplingDone, len(mw.base.buf))
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("MarkdownStreamWriter.Close: %v", err)
	}
	if mdBuf.String() != "(0 rows)\n" {
		t.Fatalf("expected (0 rows)\\n for all-empty Markdown docs, got %q", mdBuf.String())
	}
}

func TestIndexedFieldLookupAndWideDocuments(t *testing.T) {
	// 1. Direct dotted top-level key takes precedence over nested sub-document;
	//    duplicate top-level keys resolve to the first occurrence.
	doc := bson.D{
		{Key: "dup", Value: "first"},
		{Key: "dup", Value: "second"},
		{Key: "a.b", Value: "literal"},
		{Key: "a", Value: bson.D{{Key: "b", Value: "nested"}, {Key: "c", Value: bson.D{{Key: "d", Value: int32(42)}}}}},
		{Key: "scalar", Value: "not-a-doc"},
	}

	cols := []string{"dup", "a.b", "a.c.d", "scalar.sub", "missing", "a.missing"}
	got := extractRowCells(doc, cols, false)
	want := []string{"first", "literal", "42", "", "", ""}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("col %q: got %q, want %q", cols[i], got[i], want[i])
		}
	}

	// 2. Wide documents across FormatTable, FormatCSV, and streaming writers.
	const numCols = 60
	const numRows = 50
	wideCols := make([]string, numCols)
	for c := 0; c < numCols; c++ {
		wideCols[c] = "c" + string(rune('A'+(c%26))) + "_" + strings.Repeat("x", c/26) + string(rune('0'+(c%10)))
	}
	wideDocs := make([]bson.D, numRows)
	for r := 0; r < numRows; r++ {
		d := make(bson.D, 0, numCols)
		for c := 0; c < numCols; c++ {
			d = append(d, bson.E{Key: wideCols[c], Value: int32(r*numCols + c)})
		}
		wideDocs[r] = d
	}

	csvBatch := FormatCSV(wideDocs, nil)
	var csvStream strings.Builder
	cw := NewCSVStreamWriter(&csvStream, nil)
	for _, d := range wideDocs {
		if err := cw.Write(d); err != nil {
			t.Fatalf("CSVStreamWriter.Write: %v", err)
		}
	}
	if err := cw.Close(); err != nil {
		t.Fatalf("CSVStreamWriter.Close: %v", err)
	}
	if strings.TrimSuffix(csvStream.String(), "\n") != csvBatch {
		t.Fatalf("streaming wide CSV did not match batch FormatCSV")
	}
}

func TestFormatVerticalAndStreamWriter(t *testing.T) {
	docs := []bson.D{
		{
			{Key: "history_id", Value: int64(1496090036309987328)},
			{Key: "sentiment", Value: "负面"},
			{Key: "score", Value: float64(3.0)},
			{Key: "analyzed_at", Value: "2026-12-14 16:06:44"},
			{Key: "model", Value: "qwen3.5-9b"},
		},
	}
	cols := []string{"history_id", "sentiment", "score", "analyzed_at", "model"}

	want := strings.Join([]string{
		"*************************** 1. row ***************************",
		" history_id: 1496090036309987328",
		"  sentiment: 负面",
		"      score: 3",
		"analyzed_at: 2026-12-14 16:06:44",
		"      model: qwen3.5-9b",
		"(1 row)",
	}, "\n")

	if got := FormatVertical(docs, cols); got != want {
		t.Fatalf("FormatVertical mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}

	// Empty docs
	if got := FormatVertical(nil, cols); got != "(0 rows)" {
		t.Fatalf("FormatVertical(nil) = %q, want (0 rows)", got)
	}

	// Custom startRow + footer (multi-page continuation) + nested dotted column + CJK key alignment
	multiDocs := []bson.D{
		{
			{Key: "名称", Value: "苹果"},
			{Key: "meta", Value: bson.D{{Key: "city", Value: "北京"}}},
		},
		{
			{Key: "名称", Value: "香蕉"},
		},
	}
	gotPaged := FormatVerticalWithFooter(multiDocs, []string{"名称", "meta.city"}, 51, "(rows 51-52, 52 total)")
	wantPaged := strings.Join([]string{
		"*************************** 51. row ***************************",
		"     名称: 苹果",
		"meta.city: 北京",
		"*************************** 52. row ***************************",
		"     名称: 香蕉",
		"meta.city: ",
		"(rows 51-52, 52 total)",
	}, "\n")
	if gotPaged != wantPaged {
		t.Fatalf("FormatVerticalWithFooter mismatch:\ngot:\n%s\nwant:\n%s", gotPaged, wantPaged)
	}

	// VerticalStreamWriter parity with FormatVertical (both explicit columns and nil columns)
	for _, tc := range []struct {
		name string
		cols []string
	}{
		{"explicit_cols", cols},
		{"auto_doc_cols", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sb strings.Builder
			vw := NewVerticalStreamWriter(&sb, tc.cols)
			for _, d := range docs {
				if err := vw.Write(d); err != nil {
					t.Fatalf("Write: %v", err)
				}
			}
			if err := vw.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			if got := strings.TrimSuffix(sb.String(), "\n"); got != FormatVertical(docs, tc.cols) {
				t.Fatalf("VerticalStreamWriter mismatch:\ngot:\n%s\nwant:\n%s", got, FormatVertical(docs, tc.cols))
			}
		})
	}

	// Empty VerticalStreamWriter
	var emptyBuf strings.Builder
	evw := NewVerticalStreamWriter(&emptyBuf, nil)
	if err := evw.Close(); err != nil {
		t.Fatalf("empty Close: %v", err)
	}
	if emptyBuf.String() != "(0 rows)\n" {
		t.Fatalf("empty VerticalStreamWriter = %q, want (0 rows)\\n", emptyBuf.String())
	}
}
