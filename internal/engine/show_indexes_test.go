package engine

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

func sampleIndexDocs() []bson.D {
	return []bson.D{
		{
			{Key: "v", Value: int32(2)},
			{Key: "key", Value: bson.D{{Key: "_id", Value: int32(1)}}},
			{Key: "name", Value: "_id_"},
		},
		{
			{Key: "v", Value: int32(2)},
			{Key: "key", Value: bson.D{
				{Key: "email", Value: int32(1)},
				{Key: "createdAt", Value: int32(-1)},
			}},
			{Key: "name", Value: "uniq_email"},
			{Key: "unique", Value: true},
			{Key: "sparse", Value: true},
		},
		{
			{Key: "v", Value: int32(3)},
			{Key: "key", Value: bson.D{{Key: "expiresAt", Value: int32(1)}}},
			{Key: "name", Value: "ttl_partial"},
			{Key: "expireAfterSeconds", Value: int64(3600)},
			{Key: "partialFilterExpression", Value: bson.D{{Key: "status", Value: "active"}}},
			{Key: "hidden", Value: true},
		},
	}
}

func TestFormatIndexKeyPreservesOrder(t *testing.T) {
	cases := []struct {
		name string
		key  any
		want string
	}{
		{
			name: "composite_bson_d_order",
			key: bson.D{
				{Key: "z", Value: int32(1)},
				{Key: "a", Value: int32(-1)},
				{Key: "m", Value: int32(1)},
			},
			want: `{ z: 1, a: -1, m: 1 }`,
		},
		{
			name: "float_integral_and_text_index",
			key: bson.D{
				{Key: "_id", Value: 1.0},
				{Key: "bio", Value: "text"},
			},
			want: `{ _id: 1, bio: "text" }`,
		},
		{
			name: "quoted_key_with_space",
			key:  bson.D{{Key: "first name", Value: int32(1)}},
			want: `{ "first name": 1 }`,
		},
		{
			name: "bson_m_sorted",
			key: bson.M{
				"b": int32(-1),
				"a": int32(1),
			},
			want: `{ a: 1, b: -1 }`,
		},
		{
			name: "empty",
			key:  bson.D{},
			want: `{}`,
		},
		{
			name: "nil",
			key:  nil,
			want: `{}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatIndexKey(tc.key); got != tc.want {
				t.Fatalf("FormatIndexKey() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFormatIndexRowsColumnsAndValues(t *testing.T) {
	rows := FormatIndexRows(sampleIndexDocs())
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	wantColumns := []string{
		"name", "key", "unique", "sparse",
		"expireAfterSeconds", "partialFilterExpression", "v", "hidden",
	}
	for _, row := range rows {
		if len(row) != len(wantColumns) {
			t.Fatalf("row has %d columns, want %d: %#v", len(row), len(wantColumns), row)
		}
		for i, col := range wantColumns {
			if row[i].Key != col {
				t.Fatalf("row column[%d] = %q, want %q", i, row[i].Key, col)
			}
		}
	}

	// Default _id index: missing optional fields are blank, not zero-filled junk.
	row0 := rows[0]
	if docField(row0, "name") != "_id_" ||
		docField(row0, "key") != "{ _id: 1 }" ||
		docField(row0, "unique") != "" ||
		docField(row0, "sparse") != "" ||
		docField(row0, "expireAfterSeconds") != "" ||
		docField(row0, "partialFilterExpression") != "" ||
		docField(row0, "hidden") != "" ||
		docField(row0, "v") != int64(2) {
		t.Fatalf("unexpected _id_ row: %#v", row0)
	}

	// Composite unique + sparse index preserves key declaration order.
	row1 := rows[1]
	if docField(row1, "name") != "uniq_email" ||
		docField(row1, "key") != "{ email: 1, createdAt: -1 }" ||
		docField(row1, "unique") != true ||
		docField(row1, "sparse") != true {
		t.Fatalf("unexpected unique composite row: %#v", row1)
	}

	// TTL + partialFilterExpression + hidden + v.
	row2 := rows[2]
	if docField(row2, "name") != "ttl_partial" ||
		docField(row2, "key") != "{ expiresAt: 1 }" ||
		docField(row2, "expireAfterSeconds") != int64(3600) ||
		docField(row2, "partialFilterExpression") != `{"status":"active"}` ||
		docField(row2, "v") != int64(3) ||
		docField(row2, "hidden") != true {
		t.Fatalf("unexpected ttl/partial/hidden row: %#v", row2)
	}
}

func TestFormatPartialFilterExprVariants(t *testing.T) {
	if got := formatPartialFilterExpr(nil); got != "" {
		t.Fatalf("nil partial = %q, want empty", got)
	}
	if got := formatPartialFilterExpr(bson.D{}); got != "" {
		t.Fatalf("empty bson.D partial = %q, want empty", got)
	}
	if got := formatPartialFilterExpr(bson.M{"b": 2, "a": 1}); got != `{"a":1,"b":2}` {
		t.Fatalf("bson.M partial = %q, want deterministically sorted JSON", got)
	}
	if got := formatPartialFilterExpr(bson.D{{Key: "active", Value: true}, {Key: "age", Value: bson.D{{Key: "$gt", Value: 18}}}}); got != `{"active":true,"age":{"$gt":18}}` {
		t.Fatalf("nested partial = %q", got)
	}
}

func TestShowIndexesFormatsAndOutRedirect(t *testing.T) {
	formats := []string{"table", "json", "csv", "tsv", "markdown", "vertical"}
	wantHeader := strings.Join(showIndexesColumns, ",")
	if wantHeader != "name,key,unique,sparse,expireAfterSeconds,partialFilterExpression,v,hidden" {
		t.Fatalf("unexpected fixed columns: %q", wantHeader)
	}

	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			eng, out, errOut := newInspectTestEngine(t)
			backend := newMockInspectBackend()
			backend.indexes = sampleIndexDocs()
			eng.SetInspectBackend(backend)
			if _, err := eng.Eval(`\format ` + format); err != nil {
				t.Fatalf("format %s: %v", format, err)
			}
			out.Reset()
			errOut.Reset()

			if _, err := eng.Eval("SHOW INDEXES FROM users"); err != nil {
				t.Fatalf("SHOW INDEXES in %s: %v", format, err)
			}
			stdout := out.String()
			if backend.indexCalls != 1 || !backend.indexHasDeadline {
				t.Fatalf("expected ListIndexes once with deadline; calls=%d deadline=%v", backend.indexCalls, backend.indexHasDeadline)
			}
			if errOut.Len() != 0 {
				t.Fatalf("unexpected stderr: %q", errOut.String())
			}

			switch format {
			case "table":
				for _, want := range showIndexesColumns {
					if !strings.Contains(stdout, want) {
						t.Fatalf("table header missing %q:\n%s", want, stdout)
					}
				}
				if !strings.Contains(stdout, "uniq_email") || !strings.Contains(stdout, "ttl_partial") || !strings.Contains(stdout, "(3 indexes)") {
					t.Fatalf("unexpected table output:\n%s", stdout)
				}
			case "json":
				var rows []map[string]any
				if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
					t.Fatalf("json parse: %v\n%s", err, stdout)
				}
				if len(rows) != 3 || rows[1]["key"] != "{ email: 1, createdAt: -1 }" {
					t.Fatalf("unexpected json rows: %+v", rows)
				}
				// JSON column type consistency: booleans always bool, numbers number/null,
				// partialFilterExpression object/null.
				for i, row := range rows {
					for _, col := range []string{"unique", "sparse", "hidden"} {
						if _, ok := row[col].(bool); !ok {
							t.Fatalf("json row[%d].%s = %#v (%T), want bool", i, col, row[col], row[col])
						}
					}
					if _, ok := row["v"].(float64); !ok {
						t.Fatalf("json row[%d].v = %#v (%T), want number", i, row["v"], row["v"])
					}
				}
				if rows[0]["unique"] != false || rows[0]["sparse"] != false || rows[0]["hidden"] != false ||
					rows[0]["expireAfterSeconds"] != nil || rows[0]["partialFilterExpression"] != nil {
					t.Fatalf("default _id index json row should use false/null, got: %+v", rows[0])
				}
				if rows[1]["unique"] != true || rows[1]["sparse"] != true || rows[1]["hidden"] != false ||
					rows[1]["expireAfterSeconds"] != nil || rows[1]["partialFilterExpression"] != nil {
					t.Fatalf("unique/sparse json row types wrong: %+v", rows[1])
				}
				if rows[2]["unique"] != false || rows[2]["sparse"] != false || rows[2]["hidden"] != true {
					t.Fatalf("hidden json row types wrong: %+v", rows[2])
				}
				if exp, ok := rows[2]["expireAfterSeconds"].(float64); !ok || exp != 3600 {
					t.Fatalf("expireAfterSeconds json = %#v (%T), want number 3600", rows[2]["expireAfterSeconds"], rows[2]["expireAfterSeconds"])
				}
				pfe, ok := rows[2]["partialFilterExpression"].(map[string]any)
				if !ok || pfe["status"] != "active" {
					t.Fatalf("partialFilterExpression json = %#v (%T), want object {\"status\":\"active\"}", rows[2]["partialFilterExpression"], rows[2]["partialFilterExpression"])
				}
			case "csv":
				recs, err := csv.NewReader(strings.NewReader(stdout)).ReadAll()
				if err != nil {
					t.Fatalf("csv parse: %v\n%s", err, stdout)
				}
				if len(recs) != 4 || strings.Join(recs[0], ",") != wantHeader {
					t.Fatalf("unexpected csv rows: %+v", recs)
				}
			case "tsv":
				lines := strings.Split(strings.TrimSpace(stdout), "\n")
				if len(lines) != 4 || lines[0] != strings.Join(showIndexesColumns, "\t") {
					t.Fatalf("unexpected tsv output:\n%s", stdout)
				}
			case "markdown":
				if !strings.Contains(stdout, "| name | key | unique | sparse | expireAfterSeconds | partialFilterExpression | v | hidden |") {
					t.Fatalf("unexpected markdown output:\n%s", stdout)
				}
			case "vertical":
				if !strings.Contains(stdout, "uniq_email") || !strings.Contains(stdout, "1.") {
					t.Fatalf("unexpected vertical output:\n%s", stdout)
				}
			}

			// \out must contain pure formatted rows without terminal footer.
			filePath := filepath.Join(t.TempDir(), "indexes."+format)
			if _, err := eng.Eval(`\out ` + filePath); err != nil {
				t.Fatalf("out open: %v", err)
			}
			out.Reset()
			if _, err := eng.Eval("SHOW INDEXES ON users"); err != nil {
				t.Fatalf("SHOW INDEXES with out: %v", err)
			}
			if _, err := eng.Eval(`\out`); err != nil {
				t.Fatalf("out close: %v", err)
			}
			data, err := os.ReadFile(filePath)
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			fileOut := string(data)
			if !strings.Contains(fileOut, "uniq_email") {
				t.Fatalf("%s out file missing rows:\n%s", format, fileOut)
			}
			if strings.Contains(fileOut, "(3 indexes)") {
				t.Fatalf("%s out file should not include terminal footer:\n%s", format, fileOut)
			}
			switch format {
			case "json":
				if err := json.Unmarshal([]byte(fileOut), &[]map[string]any{}); err != nil {
					t.Fatalf("json out file invalid: %v\n%s", err, fileOut)
				}
			case "csv":
				if !strings.HasPrefix(fileOut, wantHeader+"\n") {
					t.Fatalf("csv out file missing header:\n%s", fileOut)
				}
			}
		})
	}
}

func TestShowIndexesEmptyMissingAndErrors(t *testing.T) {
	t.Run("no_indexes_existing_collection", func(t *testing.T) {
		eng, out, errOut := newInspectTestEngine(t)
		m := newMockInspectBackend()
		m.indexes = nil
		eng.SetInspectBackend(m)
		if _, err := eng.Eval("SHOW INDEXES FROM empty_coll"); err != nil {
			t.Fatalf("SHOW INDEXES empty: %v", err)
		}
		want := `No indexes found on collection "test.empty_coll".`
		if strings.TrimSpace(out.String()) != want {
			t.Fatalf("stdout = %q, want %q", out.String(), want)
		}
		if errOut.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("missing_collection_error", func(t *testing.T) {
		eng, out, errOut := newInspectTestEngine(t)
		m := newMockInspectBackend()
		m.exists = false
		eng.SetInspectBackend(m)
		_, err := eng.Eval("SHOW INDEXES FROM missing")
		if err == nil || err.Error() != `Collection "test.missing" not found.` {
			t.Fatalf("SHOW INDEXES missing error = %v, want exact not-found message", err)
		}
		if m.indexCalls != 0 {
			t.Fatalf("missing collection should not list indexes, calls=%d", m.indexCalls)
		}
		if out.Len() != 0 || errOut.Len() != 0 {
			t.Fatalf("engine should return error without writing output: out=%q err=%q", out.String(), errOut.String())
		}
	})

	t.Run("namespace_not_found_from_list_indexes", func(t *testing.T) {
		eng, out, _ := newInspectTestEngine(t)
		m := newMockInspectBackend()
		m.indexesErr = mongo.CommandError{Code: 26, Name: "NamespaceNotFound", Message: "ns not found"}
		eng.SetInspectBackend(m)
		_, err := eng.Eval("SHOW INDEXES users")
		if err == nil || err.Error() != `Collection "test.users" not found.` {
			t.Fatalf("SHOW INDEXES namespace-not-found error = %v, want exact not-found message", err)
		}
		if out.Len() != 0 {
			t.Fatalf("unexpected output: %q", out.String())
		}
	})

	t.Run("structured_empty_json_clean", func(t *testing.T) {
		eng, out, errOut := newInspectTestEngine(t)
		m := newMockInspectBackend()
		eng.SetInspectBackend(m)
		_, _ = eng.Eval(`\format json`)
		out.Reset()
		errOut.Reset()
		if _, err := eng.Eval("SHOW INDEXES users"); err != nil {
			t.Fatalf("SHOW INDEXES json: %v", err)
		}
		if strings.TrimSpace(out.String()) != "[]" {
			t.Fatalf("json stdout = %q, want []", out.String())
		}
		if !strings.Contains(errOut.String(), `No indexes found on collection "test.users".`) {
			t.Fatalf("json stderr = %q", errOut.String())
		}
	})

	t.Run("list_error_sanitizes_credentials", func(t *testing.T) {
		eng, _, _ := newInspectTestEngine(t)
		m := newMockInspectBackend()
		m.indexesErr = fmt.Errorf("failed using mongodb://bob:topSecret@localhost:27017/db: timeout")
		eng.SetInspectBackend(m)
		_, err := eng.Eval("SHOW INDEXES users")
		if err == nil {
			t.Fatal("expected error")
		}
		msg := err.Error()
		if strings.Contains(msg, "topSecret") {
			t.Fatalf("error leaked credentials: %q", msg)
		}
		if !strings.Contains(msg, "bob:****@") || !strings.Contains(msg, `show indexes on "users" failed:`) {
			t.Fatalf("unexpected error message: %q", msg)
		}
	})

	t.Run("usage_errors", func(t *testing.T) {
		eng, _, _ := newInspectTestEngine(t)
		eng.SetInspectBackend(newMockInspectBackend())
		if _, err := eng.Eval("SHOW INDEXES FROM"); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("expected usage error, got %v", err)
		}
	})
}

func TestGetIndexesJSBehaviorUnchanged(t *testing.T) {
	eng, _, _ := newInspectTestEngine(t)
	// The built-in JS method must remain registered and routed to JS, not to SHOW INDEXES.
	if _, err := eng.Eval("print(typeof db.users.getIndexes)"); err != nil {
		t.Fatalf("typeof db.users.getIndexes: %v", err)
	}
	if IsShowIndexesCommand("db.users.getIndexes()") || IsDescribeCommand("db.users.getIndexes()") {
		t.Fatal("db.users.getIndexes() must stay a JS call")
	}
	if IsShowIndexesCommand("db.desc.find()") || IsDescribeCommand("db.desc.find()") {
		t.Fatal("db.desc.find() must stay a JS call")
	}
	// db.desc.find() still executes through the JS collection proxy (not DESCRIBE/SHOW INDEXES).
	_, err := eng.Eval("db.desc.find()")
	if err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("db.desc.find() should route to JS collection proxy (not connected in --nodb), got %v", err)
	}
	_, err = eng.Eval("db.users.getIndexes()")
	if err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("db.users.getIndexes() should keep original JS behavior, got %v", err)
	}
}
