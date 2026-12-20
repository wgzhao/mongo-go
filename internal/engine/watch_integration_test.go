//go:build integration

package engine

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestIntegrationWatchSQLFormatsLimitTiming(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)
	eng.SetInteractive(false)
	eng.watchWait = func(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }

	mustEval(t, eng, buf, `db.watch_items.insertMany([
		{_id: 1, label: "item-1"},
		{_id: 2, label: "item-2"},
		{_id: 3, label: "item-3"}
	])`)

	t.Run("format_limit_timing_each_round", func(t *testing.T) {
		mustEval(t, eng, buf, `\format table`)
		mustEval(t, eng, buf, `\limit 2`)
		mustEval(t, eng, buf, `\timing on`)
		if _, err := eng.Eval(`SELECT _id, label FROM watch_items ORDER BY _id`); err != nil {
			t.Fatalf("initial SELECT: %v", err)
		}
		round := 0
		eng.watchWait = func(ctx context.Context, d time.Duration) bool {
			round++
			eng.sqlFormat = "json"
			eng.maxRows = 1
			return ctx.Err() == nil
		}
		buf.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		got := buf.String()
		if strings.Count(got, "[watch] interval=0.01s |") != 2 {
			t.Fatalf("expected 2 headers:\n%s", got)
		}
		if strings.Count(got, "Time: ") != 2 {
			t.Fatalf("expected per-round timing lines:\n%s", got)
		}
		if !strings.Contains(got, "item-1") || !strings.Contains(got, "item-2") || strings.Contains(got, "item-3") {
			t.Fatalf("round 1 table/limit 2 output wrong:\n%s", got)
		}
		if !strings.Contains(got, `"label": "item-1"`) || strings.Contains(got, `"label": "item-2"`) {
			t.Fatalf("round 2 json/limit 1 output wrong:\n%s", got)
		}
		mustEval(t, eng, buf, `\timing off`)
		eng.SetMaxRows(0)
		eng.sqlFormat = "table"
	})

	t.Run("all_formats", func(t *testing.T) {
		cases := []struct {
			format string
			wants  []string
		}{
			{"table", []string{"| _id", "item-1"}},
			{"json", []string{`"_id": 1`, `"label": "item-1"`}},
			{"csv", []string{"_id,label", "1,item-1"}},
			{"tsv", []string{"_id\tlabel", "1\titem-1"}},
			{"markdown", []string{"| _id", "| 1 | item-1 |"}},
			{"vertical", []string{"1. row", "label: item-1"}},
		}
		for _, tc := range cases {
			t.Run(tc.format, func(t *testing.T) {
				mustEval(t, eng, buf, `\format `+tc.format)
				if _, err := eng.Eval(`SELECT _id, label FROM watch_items ORDER BY _id`); err != nil {
					t.Fatalf("initial SELECT: %v", err)
				}
				buf.Reset()
				if _, err := eng.Eval(`\watch 0.01 1`); err != nil {
					t.Fatalf("\\watch (%s): %v", tc.format, err)
				}
				got := buf.String()
				if !strings.Contains(got, "[watch] interval=0.01s |") {
					t.Fatalf("%s watch missing header:\n%s", tc.format, got)
				}
				for _, want := range tc.wants {
					if !strings.Contains(got, want) {
						t.Fatalf("%s watch output missing %q:\n%s", tc.format, want, got)
					}
				}
			})
		}
		mustEval(t, eng, buf, `\format table`)
	})

	t.Run("json_rounds_separated_by_header", func(t *testing.T) {
		mustEval(t, eng, buf, `\format json`)
		if _, err := eng.Eval(`SELECT _id, label FROM watch_items ORDER BY _id`); err != nil {
			t.Fatalf("initial SELECT: %v", err)
		}
		buf.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch: %v", err)
		}
		got := buf.String()
		if strings.Count(got, "[watch] interval=0.01s |") != 2 {
			t.Fatalf("expected two header separators:\n%s", got)
		}
		// Each round is its own JSON array separated by the header line.
		parts := strings.Split(got, "\n[watch]")
		if len(parts) != 2 {
			t.Fatalf("expected two header-separated JSON rounds:\n%s", got)
		}
		for i, part := range parts {
			if !strings.Contains(part, "[") || !strings.Contains(part, "]") || !strings.Contains(part, `"label"`) {
				t.Fatalf("JSON round %d malformed:\n%s", i+1, part)
			}
		}
		mustEval(t, eng, buf, `\format table`)
	})

	t.Run("explain_replay", func(t *testing.T) {
		if _, err := eng.Eval(`EXPLAIN SELECT label FROM watch_items WHERE _id = 1`); err != nil {
			t.Fatalf("EXPLAIN: %v", err)
		}
		buf.Reset()
		if _, err := eng.Eval(`\watch 0.01 2`); err != nil {
			t.Fatalf("\\watch EXPLAIN: %v", err)
		}
		if strings.Count(buf.String(), "[watch]") != 2 || strings.Count(buf.String(), "db.watch_items.find") != 2 {
			t.Fatalf("EXPLAIN watch output wrong:\n%s", buf.String())
		}
	})
}

func TestIntegrationWatchJSQueryAndReevaluation(t *testing.T) {
	sess, eng, buf, dbName := setupIntegrationEngine(t)
	var errOut bytes.Buffer
	eng.SetErrOut(&errOut)
	eng.SetInteractive(false)

	otherDB := dbName + "_other"
	t.Cleanup(func() {
		_ = sess.SiblingDB(otherDB).Drop(context.Background())
	})

	mustEval(t, eng, buf, `db.watch_js.insertMany([{_id: 1, v: "a"}, {_id: 2, v: "b"}])`)
	mustEval(t, eng, buf, `db.getSiblingDB("`+otherDB+`").watch_js.insertMany([{_id: 1, v: "oa"}, {_id: 2, v: "ob"}])`)

	if _, err := eng.Eval(`use ` + dbName + `; var targetId = 1; db.watch_js.find({ _id: targetId })`); err != nil {
		t.Fatalf("setup JS find: %v", err)
	}
	step := 0
	eng.watchWait = func(ctx context.Context, d time.Duration) bool {
		step++
		switch step {
		case 1:
			_ = eng.vm.Set("targetId", 2)
		case 2:
			sess.UseDB(otherDB)
		}
		return ctx.Err() == nil
	}
	buf.Reset()
	if _, err := eng.Eval(`\watch 0.01 3`); err != nil {
		t.Fatalf("\\watch JS find: %v", err)
	}
	got := buf.String()
	if strings.Count(got, "db.watch_js.find({ _id: targetId })") != 3 {
		t.Fatalf("query text must be replayed each round:\n%s", got)
	}
	for _, want := range []string{`v: 'a'`, `v: 'b'`, `v: 'ob'`} {
		if !strings.Contains(got, want) {
			t.Fatalf("re-evaluated JS find output missing %q:\n%s", want, got)
		}
	}
	sess.UseDB(dbName)
	_ = eng.vm.Set("targetId", 1)

	t.Run("readonly_query_shapes", func(t *testing.T) {
		eng.watchWait = func(ctx context.Context, d time.Duration) bool { return ctx.Err() == nil }
		queries := []struct {
			setup string
			watch string
			want  []string
		}{
			{
				setup: `db.watch_js.findOne({ _id: 1 })`,
				watch: `\watch 0.01 1`,
				want:  []string{`v: 'a'`},
			},
			{
				setup: `db.watch_js.aggregate([{$match: {_id: {$lte: 2}}}, {$sort: {_id: 1}}])`,
				watch: `\watch 0.01 1`,
				want:  []string{`v: 'a'`, `v: 'b'`},
			},
			{
				setup: `db.watch_js.countDocuments({})`,
				watch: `\watch 0.01 1`,
				want:  []string{"2"},
			},
			{
				setup: `db.watch_js.count({})`,
				watch: `\watch 0.01 1`,
				want:  []string{"2"},
			},
			{
				setup: `db.watch_js.estimatedDocumentCount()`,
				watch: `\watch 0.01 1`,
				want:  []string{"2"},
			},
		}
		for _, tc := range queries {
			if _, err := eng.Eval(tc.setup); err != nil {
				t.Fatalf("setup %q: %v", tc.setup, err)
			}
			buf.Reset()
			if _, err := eng.Eval(tc.watch); err != nil {
				t.Fatalf("watch after %q: %v", tc.setup, err)
			}
			out := buf.String()
			if !strings.Contains(out, "[watch]") {
				t.Fatalf("watch after %q missing header:\n%s", tc.setup, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Fatalf("watch after %q missing %q:\n%s", tc.setup, want, out)
				}
			}
		}
	})

	t.Run("previous_write_and_out_rejected", func(t *testing.T) {
		mustEval(t, eng, buf, `db.watch_js.insertOne({_id: 3, v: "c"})`)
		if _, err := eng.Eval(`\watch 0.01 1`); err == nil || !strings.Contains(err.Error(), `\watch 只重放只读查询`) {
			t.Fatalf("watch after write error = %v", err)
		}
		if _, err := eng.Eval(`db.watch_js.find({})`); err != nil {
			t.Fatalf("find: %v", err)
		}
		outPath := t.TempDir() + "/out.txt"
		mustEval(t, eng, buf, `\out `+outPath)
		if _, err := eng.Eval(`\watch 0.01 1`); err == nil || !strings.Contains(err.Error(), `\out`) {
			t.Fatalf("watch while out active error = %v", err)
		}
		mustEval(t, eng, buf, `\out`)
	})

	t.Run("query_failure_stops_loop", func(t *testing.T) {
		if _, err := eng.Eval(`use ` + dbName + `; var badId = 1; db.watch_js.find({ _id: badId })`); err != nil {
			t.Fatalf("setup: %v", err)
		}
		eng.watchWait = func(ctx context.Context, d time.Duration) bool {
			_, _ = eng.vm.RunString(`badId = { $invalidOp: 1 }`)
			return ctx.Err() == nil
		}
		buf.Reset()
		_, err := eng.Eval(`\watch 0.01 5`)
		if err == nil {
			t.Fatal("expected watch to stop with query error")
		}
		got := buf.String()
		if strings.Count(got, "[watch]") != 2 {
			t.Fatalf("expected exactly 2 rounds (first ok, second failing) before stop:\n%s", got)
		}
		if strings.Count(got, "[watch]") >= 5 {
			t.Fatalf("watch continued after query failure:\n%s", got)
		}
	})
}
