//go:build integration

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

func seedSQLCoverageData(t *testing.T, eng *Engine, buf *bytes.Buffer) {
	t.Helper()
	mustEval(t, eng, buf, `db.cov_users.insertMany([
		{_id:1, name:"Alice", dept:"eng", age:30, salary:120, role:"admin", addr:{city:"Beijing"}, note:"a.b-one", tag:"100%"},
		{_id:2, name:"bob", dept:"eng", age:25, role:"dev", addr:{city:"Shanghai"}, note:"axb-two", tag:"100x"},
		{_id:3, name:"Charlie", dept:"sales", age:35, salary:90, role:null, addr:{city:"Beijing"}, note:null, tag:"100%"},
		{_id:4, name:"Diana", dept:"ops", age:28, salary:110, addr:{city:null}, note:"a.b-three"},
		{_id:5, name:"Eve", dept:"ops", age:null, salary:null, role:"guest", note:"100%literal", tag:"100%"},
		{_id:6, name:"张三", dept:"研发", age:40, salary:130, role:"dev", addr:{city:"北京"}, note:"a.b-中文", tag:"100%"}
	])`)
	mustEval(t, eng, buf, `db.cov_logic.insertMany([
		{_id:1, a:1, b:1},
		{_id:2, a:1, b:null},
		{_id:3, a:null, b:1},
		{_id:4, a:null, b:null},
		{_id:5, a:2, b:2},
		{_id:6}
	])`)
	mustEval(t, eng, buf, `db.cov_orders.insertMany([
		{_id:101, userId:1, amount:50, status:"paid"},
		{_id:102, userId:1, amount:75, status:"paid"},
		{_id:103, userId:2, amount:40, status:"pending"},
		{_id:104, userId:9, amount:10, status:"paid"}
	])`)
	mustEval(t, eng, buf, `db.cov_banned.insertMany([{userId:2},{userId:null}])`)
}

func evalSQLJSONRows(t *testing.T, eng *Engine, buf *bytes.Buffer, query string) []map[string]any {
	t.Helper()
	buf.Reset()
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("\\format json: %v", err)
	}
	buf.Reset()
	if _, err := eng.Eval(query); err != nil {
		t.Fatalf("Eval(%q): %v", query, err)
	}
	raw := strings.TrimSpace(buf.String())
	rows := []map[string]any{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &rows); err != nil {
			t.Fatalf("invalid JSON for %q: %v\n%s", query, err, raw)
		}
	}
	buf.Reset()
	if _, err := eng.Eval(`\format table`); err != nil {
		t.Fatalf("restore \\format table: %v", err)
	}
	return rows
}

func decodeManualDocs(t *testing.T, docs []bson.D) []map[string]any {
	t.Helper()
	out := make([]map[string]any, 0, len(docs))
	for _, doc := range docs {
		raw, err := bson.MarshalExtJSON(doc, false, false)
		if err != nil {
			t.Fatalf("MarshalExtJSON: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("json.Unmarshal manual doc: %v\n%s", err, raw)
		}
		out = append(out, m)
	}
	return out
}

func manualFindRows(t *testing.T, eng *Engine, coll string, filter bson.D, projection bson.D, sortDoc bson.D, skip, limit *int64) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	opts := options.Find()
	if len(projection) > 0 {
		opts.SetProjection(projection)
	}
	if len(sortDoc) > 0 {
		opts.SetSort(sortDoc)
	}
	if skip != nil {
		opts.SetSkip(*skip)
	}
	if limit != nil {
		opts.SetLimit(*limit)
	}
	cur, err := eng.session.Database().Collection(coll).Find(ctx, filter, opts)
	if err != nil {
		t.Fatalf("manual find: %v", err)
	}
	var docs []bson.D
	if err := cur.All(ctx, &docs); err != nil {
		t.Fatalf("manual find All: %v", err)
	}
	return decodeManualDocs(t, docs)
}

func manualAggregateRows(t *testing.T, eng *Engine, coll string, pipeline bson.A) []map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cur, err := eng.session.Database().Collection(coll).Aggregate(ctx, pipeline)
	if err != nil {
		t.Fatalf("manual aggregate: %v", err)
	}
	var docs []bson.D
	if err := cur.All(ctx, &docs); err != nil {
		t.Fatalf("manual aggregate All: %v", err)
	}
	return decodeManualDocs(t, docs)
}

func canonicalRows(rows []map[string]any) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		b, _ := json.Marshal(row)
		out = append(out, string(b))
	}
	sort.Strings(out)
	return out
}

func assertSameRowSet(t *testing.T, got, want []map[string]any) {
	t.Helper()
	g, w := canonicalRows(got), canonicalRows(want)
	if strings.Join(g, "\n") != strings.Join(w, "\n") {
		t.Fatalf("row set mismatch:\ngot:  %v\nwant: %v", g, w)
	}
}

func rowValues(rows []map[string]any, key string) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		v, ok := row[key]
		if !ok {
			out = append(out, "<missing>")
			continue
		}
		b, _ := json.Marshal(v)
		out = append(out, string(b))
	}
	return out
}

func TestIntegrationSQLCoverageConditionsNullsLikAndThreeValuedLogic(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	seedSQLCoverageData(t, eng, buf)

	// !=/<> exclude NULL/missing, matching three-valued SQL semantics.
	for _, q := range []string{
		`SELECT name FROM cov_users WHERE role != 'admin' ORDER BY _id`,
		`SELECT name FROM cov_users WHERE role <> 'admin' ORDER BY _id`,
	} {
		got := evalSQLJSONRows(t, eng, buf, q)
		want := manualFindRows(t, eng, "cov_users",
			bson.D{{Key: "$and", Value: bson.A{
				bson.D{{Key: "role", Value: bson.D{{Key: "$ne", Value: "admin"}}}},
				bson.D{{Key: "role", Value: bson.D{{Key: "$ne", Value: nil}}}},
			}}},
			bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}},
			bson.D{{Key: "_id", Value: 1}}, nil, nil)
		assertSameRowSet(t, got, want)
		if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"bob","Eve","张三"` {
			t.Fatalf("unexpected != rows: %v", vals)
		}
	}

	// NULL comparisons never match; IS [NOT] NULL treats null and missing alike.
	for _, q := range []string{
		`SELECT name FROM cov_users WHERE role = NULL`,
		`SELECT name FROM cov_users WHERE role != NULL`,
		`SELECT name FROM cov_users WHERE role IN (NULL)`,
		`SELECT name FROM cov_users WHERE role NOT IN ('admin', NULL)`,
		`SELECT name FROM cov_users WHERE role NOT IN ('admin', 'dev', NULL)`,
	} {
		if got := evalSQLJSONRows(t, eng, buf, q); len(got) != 0 {
			t.Fatalf("query %q expected zero rows, got %#v", q, got)
		}
	}
	got := evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE role IS NULL ORDER BY _id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Charlie","Diana"` {
		t.Fatalf("IS NULL rows = %v", vals)
	}
	got = evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE role IS NOT NULL ORDER BY _id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Alice","bob","Eve","张三"` {
		t.Fatalf("IS NOT NULL rows = %v", vals)
	}

	// IN/NOT IN NULL boundaries compared with equivalent manual filters.
	got = evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE role IN ('admin', NULL) ORDER BY _id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Alice"` {
		t.Fatalf("IN with NULL rows = %v", vals)
	}
	got = evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE role NOT IN ('admin', 'dev') ORDER BY _id`)
	want := manualFindRows(t, eng, "cov_users",
		bson.D{{Key: "$and", Value: bson.A{
			bson.D{{Key: "role", Value: bson.D{{Key: "$nin", Value: bson.A{"admin", "dev"}}}}},
			bson.D{{Key: "role", Value: bson.D{{Key: "$ne", Value: nil}}}},
		}}},
		bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}},
		bson.D{{Key: "_id", Value: 1}}, nil, nil)
	assertSameRowSet(t, got, want)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Eve"` {
		t.Fatalf("NOT IN without NULL rows = %v", vals)
	}

	// BETWEEN / NOT BETWEEN including NULL bounds.
	got = evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE age BETWEEN 26 AND 30 ORDER BY _id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Alice","Diana"` {
		t.Fatalf("BETWEEN rows = %v", vals)
	}
	got = evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE age NOT BETWEEN 26 AND 30 ORDER BY _id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"bob","Charlie","张三"` {
		t.Fatalf("NOT BETWEEN rows = %v", vals)
	}
	got = evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE age NOT BETWEEN NULL AND 30 ORDER BY _id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Charlie","张三"` {
		t.Fatalf("NOT BETWEEN NULL bound rows = %v", vals)
	}

	// NOT / NOT (a AND b) / NOT (a OR b) three-valued behavior compared with
	// hand-written Mongo $expr filters that spell out SQL NULL handling.
	// Under three-valued logic:
	//   NOT (A AND B) is TRUE iff A is FALSE or B is FALSE, i.e. (a exists,
	//   non-null, != 1) OR (b exists, non-null, != 1).
	//   NOT (A OR B)  is TRUE iff both A and B are FALSE.
	nonNullNotEq := func(field string, v any) bson.D {
		src := "$" + field
		return bson.D{{Key: "$and", Value: bson.A{
			bson.D{{Key: "$ne", Value: bson.A{bson.D{{Key: "$type", Value: src}}, "missing"}}},
			bson.D{{Key: "$ne", Value: bson.A{src, nil}}},
			bson.D{{Key: "$ne", Value: bson.A{src, v}}},
		}}}
	}
	for _, tc := range []struct {
		sql        string
		manualExpr bson.D
	}{
		{`SELECT _id FROM cov_logic WHERE NOT (a = 1 AND b = 1) ORDER BY _id`,
			bson.D{{Key: "$expr", Value: bson.D{{Key: "$or", Value: bson.A{
				nonNullNotEq("a", 1),
				nonNullNotEq("b", 1),
			}}}}}},
		{`SELECT _id FROM cov_logic WHERE NOT (a = 1 OR b = 1) ORDER BY _id`,
			bson.D{{Key: "$expr", Value: bson.D{{Key: "$and", Value: bson.A{
				nonNullNotEq("a", 1),
				nonNullNotEq("b", 1),
			}}}}}},
	} {
		got := evalSQLJSONRows(t, eng, buf, tc.sql)
		if vals := rowValues(got, "_id"); strings.Join(vals, ",") != "5" {
			t.Fatalf("query %q expected only _id 5, got %v", tc.sql, vals)
		}
		want := manualFindRows(t, eng, "cov_logic", tc.manualExpr,
			bson.D{{Key: "_id", Value: 1}}, bson.D{{Key: "_id", Value: 1}}, nil, nil)
		assertSameRowSet(t, got, want)
	}

	// LIKE escaping, anchors, ESCAPE, Unicode, and NOT LIKE NULL boundaries.
	likeCases := []struct {
		sql          string
		wantNames    []string
		manualFilter bson.D
	}{
		{
			sql:          `SELECT name FROM cov_users WHERE note LIKE 'a.b%' ORDER BY _id`,
			wantNames:    []string{"Alice", "Diana", "张三"},
			manualFilter: bson.D{{Key: "note", Value: bson.Regex{Pattern: `^a\.b.*$`}}},
		},
		{
			sql:          `SELECT name FROM cov_users WHERE note LIKE '100!%literal' ESCAPE '!' ORDER BY _id`,
			wantNames:    []string{"Eve"},
			manualFilter: bson.D{{Key: "note", Value: bson.Regex{Pattern: `^100%literal$`}}},
		},
		{
			sql:          `SELECT name FROM cov_users WHERE tag LIKE '100!%' ESCAPE '!' ORDER BY _id`,
			wantNames:    []string{"Alice", "Charlie", "Eve", "张三"},
			manualFilter: bson.D{{Key: "tag", Value: bson.Regex{Pattern: `^100%$`}}},
		},
		{
			sql:          `SELECT name FROM cov_users WHERE addr.city LIKE '北%' ORDER BY _id`,
			wantNames:    []string{"张三"},
			manualFilter: bson.D{{Key: "addr.city", Value: bson.Regex{Pattern: `^北.*$`}}},
		},
		{
			sql:       `SELECT name FROM cov_users WHERE note NOT LIKE 'a.b%' ORDER BY _id`,
			wantNames: []string{"bob", "Eve"},
			manualFilter: bson.D{{Key: "$and", Value: bson.A{
				bson.D{{Key: "note", Value: bson.D{{Key: "$type", Value: "string"}}}},
				bson.D{{Key: "note", Value: bson.D{{Key: "$not", Value: bson.Regex{Pattern: `^a\.b.*$`}}}}},
			}}},
		},
	}
	for _, tc := range likeCases {
		got := evalSQLJSONRows(t, eng, buf, tc.sql)
		want := manualFindRows(t, eng, "cov_users", tc.manualFilter,
			bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}},
			bson.D{{Key: "_id", Value: 1}}, nil, nil)
		assertSameRowSet(t, got, want)
		if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"`+strings.Join(tc.wantNames, `","`)+`"` {
			t.Fatalf("query %q rows = %v, want %v", tc.sql, vals, tc.wantNames)
		}
	}

	// Type mismatch: comparing a numeric field with a string finds nothing; LIKE on a number is a compile error.
	if got := evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE age = 'thirty'`); len(got) != 0 {
		t.Fatalf("type mismatch equality expected zero rows, got %#v", got)
	}
	if _, err := eng.Eval(`SELECT name FROM cov_users WHERE age LIKE 123`); err == nil {
		t.Fatal("expected compile error for numeric LIKE pattern")
	}
}

func TestIntegrationSQLCoverageProjectionAggregationSortingAndPaging(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	seedSQLCoverageData(t, eng, buf)

	// Expression projection + alias ordering compared with an equivalent manual pipeline.
	got := evalSQLJSONRows(t, eng, buf, `SELECT name, age + 10 AS next_age FROM cov_users WHERE role = 'dev' ORDER BY next_age DESC, name ASC`)
	want := manualAggregateRows(t, eng, "cov_users", bson.A{
		bson.D{{Key: "$match", Value: bson.D{{Key: "role", Value: "dev"}}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}, {Key: "next_age", Value: bson.D{{Key: "$add", Value: bson.A{"$age", 10}}}}}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "next_age", Value: -1}, {Key: "name", Value: 1}}}},
	})
	if strings.Join(canonicalRows(got), "\n") != strings.Join(canonicalRows(want), "\n") {
		t.Fatalf("projection alias mismatch:\ngot=%#v\nwant=%#v", got, want)
	}
	if len(got) != 2 || got[0]["name"] != "张三" || got[1]["name"] != "bob" {
		t.Fatalf("unexpected projection rows: %#v", got)
	}

	// DISTINCT.
	got = evalSQLJSONRows(t, eng, buf, `SELECT DISTINCT dept FROM cov_users ORDER BY dept ASC`)
	want = manualAggregateRows(t, eng, "cov_users", bson.A{
		bson.D{{Key: "$group", Value: bson.D{{Key: "_id", Value: "$dept"}}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "dept", Value: "$_id"}}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "dept", Value: 1}}}},
	})
	if strings.Join(rowValues(got, "dept"), ",") != strings.Join(rowValues(want, "dept"), ",") {
		t.Fatalf("DISTINCT rows mismatch: got=%v want=%v", rowValues(got, "dept"), rowValues(want, "dept"))
	}

	// WHERE before GROUP BY, multi-column GROUP BY results, aggregates with NULLs, HAVING, ORDER BY.
	sql := `SELECT dept, COUNT(*) AS cnt, COUNT(salary) AS with_salary, SUM(salary) AS total,
		AVG(salary) AS avg_sal, MIN(salary) AS mn, MAX(salary) AS mx
		FROM cov_users
		WHERE role IS NOT NULL
		GROUP BY dept
		HAVING COUNT(*) >= 1
		ORDER BY dept ASC`
	got = evalSQLJSONRows(t, eng, buf, sql)
	withSalaryCond := bson.D{{Key: "$cond", Value: bson.A{
		bson.D{{Key: "$and", Value: bson.A{
			bson.D{{Key: "$ne", Value: bson.A{bson.D{{Key: "$type", Value: "$salary"}}, "missing"}}},
			bson.D{{Key: "$ne", Value: bson.A{"$salary", nil}}},
		}}},
		int32(1),
		int32(0),
	}}}
	want = manualAggregateRows(t, eng, "cov_users", bson.A{
		bson.D{{Key: "$match", Value: bson.D{{Key: "role", Value: bson.D{{Key: "$ne", Value: nil}}}}}},
		bson.D{{Key: "$group", Value: bson.D{
			{Key: "_id", Value: "$dept"},
			{Key: "cnt", Value: bson.D{{Key: "$sum", Value: int32(1)}}},
			{Key: "with_salary", Value: bson.D{{Key: "$sum", Value: withSalaryCond}}},
			{Key: "total", Value: bson.D{{Key: "$sum", Value: "$salary"}}},
			{Key: "avg_sal", Value: bson.D{{Key: "$avg", Value: "$salary"}}},
			{Key: "mn", Value: bson.D{{Key: "$min", Value: "$salary"}}},
			{Key: "mx", Value: bson.D{{Key: "$max", Value: "$salary"}}},
		}}},
		bson.D{{Key: "$addFields", Value: bson.D{
			{Key: "total", Value: bson.D{{Key: "$cond", Value: bson.A{
				bson.D{{Key: "$eq", Value: bson.A{"$with_salary", 0}}}, nil, "$total",
			}}}},
		}}},
		bson.D{{Key: "$match", Value: bson.D{{Key: "cnt", Value: bson.D{{Key: "$gte", Value: 1}}}}}},
		bson.D{{Key: "$project", Value: bson.D{
			{Key: "_id", Value: 0}, {Key: "dept", Value: "$_id"}, {Key: "cnt", Value: 1},
			{Key: "with_salary", Value: 1}, {Key: "total", Value: 1}, {Key: "avg_sal", Value: 1},
			{Key: "mn", Value: 1}, {Key: "mx", Value: 1},
		}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "dept", Value: 1}}}},
	})
	assertSameRowSet(t, got, want)
	byDept := map[string]map[string]any{}
	for _, r := range got {
		byDept[r["dept"].(string)] = r
	}
	if row := byDept["ops"]; row == nil || row["cnt"] != float64(1) || row["with_salary"] != float64(0) || row["total"] != nil {
		t.Fatalf("ops group should have SUM/AVG/MIN/MAX NULL for all-NULL input, got %#v", row)
	}
	if row := byDept["eng"]; row == nil || row["cnt"] != float64(2) || row["total"] != float64(120) {
		t.Fatalf("eng group unexpected: %#v", row)
	}
	if _, ok := byDept["sales"]; ok {
		t.Fatalf("sales should be filtered by WHERE role IS NOT NULL: %#v", got)
	}

	// HAVING on aggregate alias and WHERE-vs-GROUP stage ordering.
	got = evalSQLJSONRows(t, eng, buf, `SELECT dept, COUNT(*) AS cnt FROM cov_users GROUP BY dept HAVING cnt >= 2 ORDER BY dept`)
	if vals := rowValues(got, "dept"); strings.Join(vals, ",") != `"eng","ops"` {
		t.Fatalf("HAVING alias rows = %v", vals)
	}
	got = evalSQLJSONRows(t, eng, buf, `SELECT dept, COUNT(*) AS cnt FROM cov_users WHERE role IS NOT NULL GROUP BY dept HAVING COUNT(*) = 1 ORDER BY dept`)
	if vals := rowValues(got, "dept"); strings.Join(vals, ",") != `"ops","研发"` {
		t.Fatalf("HAVING after WHERE rows = %v", vals)
	}

	// LIMIT/OFFSET with multi-column ORDER BY compared with manual find skip/limit.
	got = evalSQLJSONRows(t, eng, buf, `SELECT name, age FROM cov_users WHERE age IS NOT NULL ORDER BY age DESC, name ASC LIMIT 2 OFFSET 2`)
	skip, limit := int64(2), int64(2)
	wantFind := manualFindRows(t, eng, "cov_users",
		bson.D{{Key: "age", Value: bson.D{{Key: "$ne", Value: nil}}}},
		bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}, {Key: "age", Value: 1}},
		bson.D{{Key: "age", Value: -1}, {Key: "name", Value: 1}}, &skip, &limit)
	if strings.Join(canonicalRows(got), "\n") != strings.Join(canonicalRows(wantFind), "\n") {
		t.Fatalf("ORDER BY/LIMIT/OFFSET mismatch:\ngot=%v\nwant=%v", canonicalRows(got), canonicalRows(wantFind))
	}
	if len(got) != 2 || got[0]["name"] != "Alice" || got[1]["name"] != "Diana" {
		t.Fatalf("unexpected OFFSET rows: %#v", got)
	}

	// Dotted fields and _id alias ObjectId coercion.
	got = evalSQLJSONRows(t, eng, buf, `SELECT name, addr.city AS city FROM cov_users WHERE addr.city IS NOT NULL ORDER BY _id`)
	if len(got) != 4 || got[0]["city"] != "Beijing" || got[3]["city"] != "北京" {
		t.Fatalf("unexpected dotted projection rows: %#v", got)
	}
	mustEval(t, eng, buf, `db.cov_oid.insertOne({_id: ObjectId('6b0e8c12dfabe30baed00c78'), name: 'OidUser'})`)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)
	got = evalSQLJSONRows(t, eng, buf, `SELECT u.name FROM cov_oid u WHERE u._id = '6b0e8c12dfabe30baed00c78'`)
	if len(got) != 1 || got[0]["name"] != "OidUser" {
		t.Fatalf("dotted alias _id coercion rows = %#v", got)
	}
}

func TestIntegrationSQLCoverageJoinsAndSubqueries(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	seedSQLCoverageData(t, eng, buf)

	// INNER JOIN result compared with equivalent manual $lookup/$unwind pipeline.
	got := evalSQLJSONRows(t, eng, buf, `SELECT u.name AS name, o.amount AS amount FROM cov_users AS u INNER JOIN cov_orders AS o ON u._id = o.userId ORDER BY u.name, o.amount`)
	want := manualAggregateRows(t, eng, "cov_users", bson.A{
		bson.D{{Key: "$lookup", Value: bson.D{
			{Key: "from", Value: "cov_orders"},
			{Key: "localField", Value: "_id"},
			{Key: "foreignField", Value: "userId"},
			{Key: "as", Value: "o"},
		}}},
		bson.D{{Key: "$unwind", Value: bson.D{{Key: "path", Value: "$o"}, {Key: "preserveNullAndEmptyArrays", Value: false}}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "name", Value: 1}, {Key: "o.amount", Value: 1}}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}, {Key: "amount", Value: "$o.amount"}}}},
	})
	if strings.Join(canonicalRows(got), "\n") != strings.Join(canonicalRows(want), "\n") {
		t.Fatalf("INNER JOIN mismatch:\ngot=%v\nwant=%v", canonicalRows(got), canonicalRows(want))
	}
	if len(got) != 3 {
		t.Fatalf("INNER JOIN expected 3 rows, got %#v", got)
	}

	// LEFT JOIN preserves unmatched left rows; anti-join query finds users with no orders.
	got = evalSQLJSONRows(t, eng, buf, `SELECT u.name AS name, o.amount AS amount FROM cov_users AS u LEFT JOIN cov_orders AS o ON u._id = o.userId ORDER BY u.name, o.amount`)
	want = manualAggregateRows(t, eng, "cov_users", bson.A{
		bson.D{{Key: "$lookup", Value: bson.D{
			{Key: "from", Value: "cov_orders"},
			{Key: "localField", Value: "_id"},
			{Key: "foreignField", Value: "userId"},
			{Key: "as", Value: "o"},
		}}},
		bson.D{{Key: "$unwind", Value: bson.D{{Key: "path", Value: "$o"}, {Key: "preserveNullAndEmptyArrays", Value: true}}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "name", Value: 1}, {Key: "o.amount", Value: 1}}}},
		bson.D{{Key: "$project", Value: bson.D{{Key: "_id", Value: 0}, {Key: "name", Value: 1}, {Key: "amount", Value: "$o.amount"}}}},
	})
	if len(got) != 7 {
		t.Fatalf("LEFT JOIN expected 7 rows (2 Alice + 1 bob + 4 unmatched), got %d: %#v", len(got), got)
	}
	assertSameRowSet(t, got, want)

	got = evalSQLJSONRows(t, eng, buf, `SELECT u.name FROM cov_users u LEFT JOIN cov_orders o ON u._id = o.userId WHERE o._id IS NULL ORDER BY u._id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Charlie","Diana","Eve","张三"` {
		t.Fatalf("LEFT JOIN anti-join rows = %v", vals)
	}

	// IN subquery and NOT IN subquery NULL boundary.
	got = evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE _id IN (SELECT userId FROM cov_orders WHERE status = 'paid') ORDER BY _id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Alice"` {
		t.Fatalf("IN subquery rows = %v", vals)
	}
	if got := evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE _id NOT IN (SELECT userId FROM cov_banned) ORDER BY _id`); len(got) != 0 {
		t.Fatalf("NOT IN subquery with NULL result should return zero rows, got %#v", got)
	}
	got = evalSQLJSONRows(t, eng, buf, `SELECT name FROM cov_users WHERE _id NOT IN (SELECT userId FROM cov_banned WHERE userId IS NOT NULL) ORDER BY _id`)
	if vals := rowValues(got, "name"); strings.Join(vals, ",") != `"Alice","Charlie","Diana","Eve","张三"` {
		t.Fatalf("NOT IN subquery without NULL rows = %v", vals)
	}
}

func TestIntegrationSQLCoverageEntryPoints(t *testing.T) {
	_, eng, buf, dbName := setupIntegrationEngine(t)
	seedSQLCoverageData(t, eng, buf)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)

	// Script file (.sql) with new syntax.
	sqlFile := filepath.Join(t.TempDir(), "coverage.sql")
	if err := os.WriteFile(sqlFile, []byte("SELECT name FROM cov_users WHERE age BETWEEN 26 AND 30 ORDER BY age DESC;\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	buf.Reset()
	if err := eng.EvalFile(sqlFile); err != nil {
		t.Fatalf("EvalFile: %v", err)
	}
	if out := buf.String(); !strings.Contains(out, "Alice") || !strings.Contains(out, "Diana") {
		t.Fatalf("script output unexpected:\n%s", out)
	}

	// --eval-like entry via EvalAt with positioned errors.
	buf.Reset()
	if _, err := eng.EvalAt("SELECT name FROM cov_users WHERE role NOT IN ('admin', NULL)", 1, 1); err != nil {
		t.Fatalf("EvalAt NOT IN failed: %v", err)
	}
	if out := buf.String(); strings.TrimSpace(out) != "(0 rows)" {
		t.Fatalf("NOT IN NULL expected (0 rows), got %q", out)
	}
	if _, err := eng.EvalAt("SELECT COUNT(*) OVER (PARTITION BY dept) FROM cov_users", 1, 1); err == nil ||
		!strings.Contains(err.Error(), "line 1, column") || !strings.Contains(err.Error(), "docs/sql-support.md") {
		t.Fatalf("expected positioned unsupported syntax error, got %v", err)
	}

	// EXPLAIN ANALYZE with new syntax returns valid stats and plan stages.
	buf.Reset()
	if _, err := eng.Eval(`\format json`); err != nil {
		t.Fatalf("format json: %v", err)
	}
	buf.Reset()
	if _, err := eng.Eval(`EXPLAIN ANALYZE SELECT dept, COUNT(*) AS cnt FROM cov_users WHERE role IS NOT NULL GROUP BY dept HAVING COUNT(*) >= 1 ORDER BY cnt DESC LIMIT 5 OFFSET 0`); err != nil {
		t.Fatalf("EXPLAIN ANALYZE coverage query: %v", err)
	}
	obj := decodeExplainJSON(t, buf.String())
	if obj["nReturned"].(float64) < 1 {
		t.Fatalf("EXPLAIN ANALYZE expected rows, got %#v", obj)
	}
	stages := stageList(t, obj)
	// MongoDB 7 reports the classic pipeline stage "$group"; MongoDB 8 SBE can
	// report the equivalent uppercase "GROUP" stage name.
	hasGroup := false
	for _, st := range stages {
		if strings.Contains(strings.ToLower(st), "group") {
			hasGroup = true
			break
		}
	}
	if !hasGroup {
		t.Fatalf("EXPLAIN ANALYZE plan stages missing group stage: %v", stages)
	}
	buf.Reset()
	if _, err := eng.Eval(`\format table`); err != nil {
		t.Fatalf("format table: %v", err)
	}

	// \format variants and \out pure-data export with new syntax.
	for _, format := range []string{"table", "json", "csv", "tsv", "markdown", "vertical"} {
		mustEval(t, eng, buf, `\format `+format)
		out := mustEval(t, eng, buf, `SELECT name FROM cov_users WHERE age BETWEEN 26 AND 30 ORDER BY age DESC`)
		if !strings.Contains(out, "Alice") || !strings.Contains(out, "Diana") {
			t.Fatalf("format %s output unexpected:\n%s", format, out)
		}
	}
	mustEval(t, eng, buf, `\format json`)
	exportPath := filepath.Join(t.TempDir(), "coverage-export.json")
	mustEval(t, eng, buf, `\out `+exportPath)
	buf.Reset()
	if _, err := eng.Eval(`SELECT name FROM cov_users WHERE age BETWEEN 26 AND 30 ORDER BY age DESC`); err != nil {
		t.Fatalf("\\out query: %v", err)
	}
	mustEval(t, eng, buf, `\out`)
	exported, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatalf("ReadFile export: %v", err)
	}
	if !strings.Contains(string(exported), "Alice") || !strings.Contains(string(exported), "Diana") {
		t.Fatalf("\\out export unexpected:\n%s", string(exported))
	}
	mustEval(t, eng, buf, `\format table`)

	// \watch works with new read-only syntax and remains read-only.
	eng.SetInteractive(false)
	if _, err := eng.Eval(`SELECT name FROM cov_users WHERE role NOT IN ('admin') ORDER BY name`); err != nil {
		t.Fatalf("initial watch SELECT: %v", err)
	}
	buf.Reset()
	if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
		t.Fatalf("\\watch coverage query: %v", err)
	}
	if got := buf.String(); strings.Count(got, "[watch] interval=0.01s |") != 2 || !strings.Contains(got, "bob") {
		t.Fatalf("\\watch output unexpected:\n%s", got)
	}

	// Write guards: --readonly blocks and --dry-run previews new-syntax writes.
	eng.SetSafetyPolicy(SafetyPolicy{ReadOnly: true})
	if _, err := eng.Eval(`DELETE FROM cov_users WHERE role NOT IN ('admin')`); err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("expected --readonly refusal, got %v", err)
	}
	eng.SetSafetyPolicy(SafetyPolicy{DryRun: true})
	errOut.Reset()
	if _, err := eng.Eval(`UPDATE cov_users SET flagged = true WHERE age NOT BETWEEN 26 AND 30`); err != nil {
		t.Fatalf("dry-run update returned error: %v", err)
	}
	if !strings.Contains(errOut.String(), "[dry-run] NOT EXECUTED") {
		t.Fatalf("expected dry-run preview on stderr, got %q", errOut.String())
	}
	eng.SetSafetyPolicy(SafetyPolicy{})
	var remaining int64
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	remaining, err = eng.session.SiblingDB(dbName).Collection("cov_users").CountDocuments(ctx, bson.D{{Key: "flagged", Value: true}})
	if err != nil {
		t.Fatalf("CountDocuments: %v", err)
	}
	if remaining != 0 {
		t.Fatalf("dry-run must not modify documents, found %d flagged", remaining)
	}
}
