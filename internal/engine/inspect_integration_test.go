//go:build integration

package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestIntegrationDescribeSamplingAndCollectionStates(t *testing.T) {
	sess, eng, buf, dbName := setupIntegrationEngine(t)

	mustEval(t, eng, buf, `db.full_users.insertMany([
		{ _id: 1, name: "Alice", profile: { city: "Beijing" }, tags: ["go", "mongo"] },
		{ _id: 2, name: "Bob", profile: { city: "Shanghai" }, age: NumberInt(30) },
		{ _id: 3, name: "Carol", profile: { city: "Shenzhen" } },
		{ _id: 4, name: "Dave", profile: { city: "Chengdu" } },
		{ _id: 5, name: "Eve", profile: { city: "Hangzhou" } }
	])`)

	// 1. M <= N full scan branch: cursor exhausted, exact total, full scan label (no ~).
	out := mustEval(t, eng, buf, `DESCRIBE full_users LIMIT 10`)
	if !strings.Contains(out, "Sampled 5 of 5 documents (full scan)") {
		t.Fatalf("expected exact full scan summary:\n%s", out)
	}
	if !strings.Contains(out, "profile.city") {
		t.Fatalf("expected dotted nested field path in DESCRIBE output:\n%s", out)
	}

	// M == N boundary: N+1 probe returns exactly N docs => exhausted, exact full scan.
	out = mustEval(t, eng, buf, `DESCRIBE full_users LIMIT 5`)
	if !strings.Contains(out, "Sampled 5 of 5 documents (full scan)") {
		t.Fatalf("expected exact full scan at M == N boundary:\n%s", out)
	}

	// 2. M > N default fast branch: reads latest N docs via _id desc and labels latest sample.
	mustEval(t, eng, buf, `
		var docs = [];
		for (var i = 1; i <= 12; i++) {
			docs.push({ _id: i, i: i, tag: "t" + i, nested: { a: i }, items: [{ sku: "S" + i }] });
		}
		db.sample_users.insertMany(docs);
	`)
	out = mustEval(t, eng, buf, `DESCRIBE sample_users LIMIT 3`)
	if !strings.Contains(out, "Sampled 3 of ~") || !strings.Contains(out, "(latest sample)") {
		t.Fatalf("expected estimate-based latest sample summary:\n%s", out)
	}
	if strings.Contains(out, "(full scan)") || strings.Contains(out, "(random sample)") {
		t.Fatalf("default fast sample output must not claim full scan or random sample:\n%s", out)
	}
	if !strings.Contains(out, "nested.a") || !strings.Contains(out, "items.sku") {
		t.Fatalf("expected nested and array-object dotted paths:\n%s", out)
	}

	// Explicit SAMPLE branch: triggers MongoDB $sample and labels random sample.
	out = mustEval(t, eng, buf, `DESCRIBE sample_users SAMPLE 3`)
	if !strings.Contains(out, "Sampled 3 of ~") || !strings.Contains(out, "(random sample)") {
		t.Fatalf("expected estimate-based random sample summary:\n%s", out)
	}

	backend, err := eng.getInspectBackend()
	if err != nil {
		t.Fatalf("getInspectBackend: %v", err)
	}
	ctx, cancel := sess.OpContext()
	defer cancel()

	latestRes, err := backend.SampleDocuments(ctx, dbName, "sample_users", 3, false)
	if err != nil {
		t.Fatalf("SampleDocuments(sample_users, 3, false): %v", err)
	}
	if len(latestRes.Docs) != 3 || !latestRes.LatestSample || latestRes.RandomSample || latestRes.PartialScan {
		t.Fatalf("unexpected latest sample result: docs=%d latest=%v random=%v partial=%v", len(latestRes.Docs), latestRes.LatestSample, latestRes.RandomSample, latestRes.PartialScan)
	}
	if !latestRes.TotalEstimated || latestRes.TotalDocs < 12 {
		t.Fatalf("expected estimated total >= 12, got total=%d estimated=%v", latestRes.TotalDocs, latestRes.TotalEstimated)
	}
	// Verify _id descending order returned the newest documents (12, 11, 10).
	if gotID := docField(latestRes.Docs[0], "_id"); fmt.Sprint(gotID) != "12" {
		t.Fatalf("expected newest _id=12 first in latest sample, got %v", gotID)
	}

	sampleRes, err := backend.SampleDocuments(ctx, dbName, "sample_users", 3, true)
	if err != nil {
		t.Fatalf("SampleDocuments(sample_users, 3, true): %v", err)
	}
	if len(sampleRes.Docs) != 3 || !sampleRes.RandomSample || sampleRes.LatestSample || sampleRes.PartialScan {
		t.Fatalf("unexpected random sample result: docs=%d random=%v latest=%v partial=%v", len(sampleRes.Docs), sampleRes.RandomSample, sampleRes.LatestSample, sampleRes.PartialScan)
	}
	if !sampleRes.TotalEstimated || sampleRes.TotalDocs < 12 {
		t.Fatalf("expected estimated total >= 12, got total=%d estimated=%v", sampleRes.TotalDocs, sampleRes.TotalEstimated)
	}

	fullRes, err := backend.SampleDocuments(ctx, dbName, "full_users", 10, false)
	if err != nil {
		t.Fatalf("SampleDocuments(full_users, 10, false): %v", err)
	}
	if len(fullRes.Docs) != 5 || fullRes.TotalDocs != 5 || fullRes.TotalEstimated || fullRes.PartialScan || fullRes.RandomSample || fullRes.LatestSample {
		t.Fatalf("unexpected full scan result: %+v", fullRes)
	}

	// 3. Empty collection: friendly message, no error.
	mustEval(t, eng, buf, `db.createCollection("empty_inspect")`)
	out = mustEval(t, eng, buf, `DESCRIBE empty_inspect`)
	wantEmpty := fmt.Sprintf(`Collection "%s.empty_inspect" is empty (0 documents).`, dbName)
	if strings.TrimSpace(out) != wantEmpty {
		t.Fatalf("empty collection output = %q, want %q", strings.TrimSpace(out), wantEmpty)
	}

	// 4. Nonexistent collection: not-found error (caller maps to exit 1 + stderr).
	buf.Reset()
	_, err = eng.Eval(`DESCRIBE missing_inspect`)
	wantMissing := fmt.Sprintf(`Collection "%s.missing_inspect" not found.`, dbName)
	if err == nil || err.Error() != wantMissing {
		t.Fatalf("nonexistent DESCRIBE error = %v, want %q", err, wantMissing)
	}

	// 5. View branch: EstimatedDocumentCount may not be supported, fallback find
	// must still describe the view; also verify a cancelled context surfaces an error.
	mustEval(t, eng, buf, `db.runCommand({ create: "full_users_view", viewOn: "full_users", pipeline: [] })`)
	out = mustEval(t, eng, buf, `DESCRIBE full_users_view`)
	if !strings.Contains(out, "Sampled ") || !strings.Contains(out, "profile.city") {
		t.Fatalf("expected view DESCRIBE output through fallback/sampling:\n%s", out)
	}

	cancelledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := backend.SampleDocuments(cancelledCtx, dbName, "full_users", 10, false); err == nil {
		t.Fatal("expected cancelled context error from SampleDocuments")
	}
}

func TestIntegrationShowIndexesAndMissingCollection(t *testing.T) {
	sess, eng, buf, dbName := setupIntegrationEngine(t)

	mustEval(t, eng, buf, `db.idx_coll.insertOne({ z: 1, a: 2, status: "active", expiresAt: ISODate("2030-01-01T00:00:00Z") })`)

	// Collection exists with no user-created indexes (only the default _id index):
	// SHOW INDEXES succeeds and exposes all fixed columns.
	out := mustEval(t, eng, buf, `SHOW INDEXES FROM idx_coll`)
	for _, col := range showIndexesColumns {
		if !strings.Contains(out, col) {
			t.Fatalf("SHOW INDEXES table missing column %q:\n%s", col, out)
		}
	}
	if !strings.Contains(out, "_id_") || !strings.Contains(out, "{ _id: 1 }") || !strings.Contains(out, "(1 index)") {
		t.Fatalf("unexpected default-index SHOW INDEXES output:\n%s", out)
	}

	// Create real indexes covering unique + sparse compound, TTL, and
	// partialFilterExpression + hidden (raw createIndexes command for hidden/partial).
	mustEval(t, eng, buf, `db.idx_coll.createIndex({ z: 1, a: -1 }, { name: "uniq_za", unique: true, sparse: true })`)
	mustEval(t, eng, buf, `db.idx_coll.createIndex({ expiresAt: 1 }, { name: "ttl_exp", expireAfterSeconds: NumberLong(3600) })`)
	mustEval(t, eng, buf, `db.runCommand({
		createIndexes: "idx_coll",
		indexes: [{
			key: { status: 1 },
			name: "partial_hidden",
			hidden: true,
			partialFilterExpression: { status: "active" }
		}]
	})`)

	out = mustEval(t, eng, buf, `SHOW INDEXES ON idx_coll`)
	for _, want := range []string{
		"_id_", "uniq_za", "{ z: 1, a: -1 }", "ttl_exp", "partial_hidden",
		`{"status":"active"}`, "(4 indexes)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("SHOW INDEXES output missing %q:\n%s", want, out)
		}
	}

	// Verify exact column order/values via backend + JSON row conversion.
	backend, err := eng.getInspectBackend()
	if err != nil {
		t.Fatalf("getInspectBackend: %v", err)
	}
	ctx, cancel := sess.OpContext()
	defer cancel()
	idxs, err := backend.ListIndexes(ctx, dbName, "idx_coll")
	if err != nil {
		t.Fatalf("ListIndexes: %v", err)
	}
	rows := FormatIndexRowsJSON(idxs)
	byName := make(map[string]bson.D, len(rows))
	for _, row := range rows {
		if len(row) != len(showIndexesColumns) {
			t.Fatalf("row column count = %d, want %d: %#v", len(row), len(showIndexesColumns), row)
		}
		for i, col := range showIndexesColumns {
			if row[i].Key != col {
				t.Fatalf("row column[%d] = %q, want %q", i, row[i].Key, col)
			}
		}
		name, _ := docField(row, "name").(string)
		byName[name] = row
	}

	uniqRow, ok := byName["uniq_za"]
	if !ok {
		t.Fatalf("missing uniq_za row in %+v", rows)
	}
	if docField(uniqRow, "key") != "{ z: 1, a: -1 }" ||
		docField(uniqRow, "unique") != true ||
		docField(uniqRow, "sparse") != true ||
		docField(uniqRow, "hidden") != false ||
		docField(uniqRow, "expireAfterSeconds") != nil ||
		docField(uniqRow, "partialFilterExpression") != nil {
		t.Fatalf("unexpected uniq_za row: %#v", uniqRow)
	}

	ttlRow, ok := byName["ttl_exp"]
	if !ok || docField(ttlRow, "expireAfterSeconds") != int64(3600) {
		t.Fatalf("unexpected ttl_exp row: %#v", ttlRow)
	}

	partialRow, ok := byName["partial_hidden"]
	if !ok {
		t.Fatalf("missing partial_hidden row in %+v", rows)
	}
	if docField(partialRow, "hidden") != true {
		t.Fatalf("partial_hidden hidden = %#v, want true", docField(partialRow, "hidden"))
	}
	pfe := docField(partialRow, "partialFilterExpression")
	if formatPartialFilterExpr(normalizePartialFilterValue(pfe)) != `{"status":"active"}` {
		t.Fatalf("partialFilterExpression = %#v, want {status: active}", pfe)
	}
	if _, isBool := docField(partialRow, "unique").(bool); !isBool {
		t.Fatalf("JSON unique column type = %T, want bool", docField(partialRow, "unique"))
	}
	if _, isNum := docField(partialRow, "v").(int64); !isNum {
		t.Fatalf("JSON v column type = %T, want numeric", docField(partialRow, "v"))
	}

	// Missing collection now errors with the same copy as DESCRIBE.
	buf.Reset()
	_, err = eng.Eval(`SHOW INDEXES FROM missing_idx_coll`)
	wantMissing := fmt.Sprintf(`Collection "%s.missing_idx_coll" not found.`, dbName)
	if err == nil || err.Error() != wantMissing {
		t.Fatalf("missing SHOW INDEXES error = %v, want %q", err, wantMissing)
	}
}
