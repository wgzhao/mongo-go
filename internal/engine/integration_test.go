//go:build integration

package engine

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func setupIntegrationEngine(t *testing.T) (*client.Session, *Engine, *bytes.Buffer, string) {
	t.Helper()
	uri := os.Getenv("MONGO_TEST_URI")
	if uri == "" {
		t.Skip("MONGO_TEST_URI not set; skipping integration test")
	}

	opts, _, err := config.Parse([]string{uri})
	if err != nil {
		t.Fatalf("config.Parse(%q): %v", uri, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	sess, err := client.Connect(ctx, opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}

	dbName := fmt.Sprintf("mongo_go_it_%d", time.Now().UnixNano())
	sess.UseDB(dbName)

	var buf bytes.Buffer
	eng := New(sess, output.New(&buf, "", false))
	eng.SetConnectBase(opts)

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		_ = sess.SiblingDB(dbName).Drop(cleanupCtx)
		_ = sess.Close(cleanupCtx)
	})

	return sess, eng, &buf, dbName
}

func mustEval(t *testing.T, eng *Engine, buf *bytes.Buffer, code string) string {
	t.Helper()
	buf.Reset()
	if _, err := eng.Eval(code); err != nil {
		t.Fatalf("Eval(%q) failed: %v", code, err)
	}
	return buf.String()
}

func TestIntegrationCRUDAndBSONTypes(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)

	// insertOne with BSON helper types
	out := mustEval(t, eng, buf, `db.users.insertOne({
		_id: ObjectId("656565656565656565656565"),
		name: "Alice",
		age: NumberInt(28),
		score: NumberLong(9000000000),
		balance: Decimal128("19.99"),
		createdAt: ISODate("2026-01-15T10:00:00Z")
	})`)
	if !strings.Contains(out, "acknowledged: true") || !strings.Contains(out, "ObjectId('656565656565656565656565')") {
		t.Fatalf("unexpected insertOne output:\n%s", out)
	}

	// insertMany
	out = mustEval(t, eng, buf, `db.users.insertMany([
		{ name: "Bob", age: 22 },
		{ name: "Albert", age: 35 },
		{ name: "Charlie", age: 30 }
	])`)
	if !strings.Contains(out, "acknowledged: true") {
		t.Fatalf("unexpected insertMany output:\n%s", out)
	}

	// findOne with regex literal and $gt
	out = mustEval(t, eng, buf, `db.users.findOne({ name: /^ali/i, age: { $gt: 25 } })`)
	for _, want := range []string{
		"ObjectId('656565656565656565656565')",
		"name: 'Alice'",
		"age: 28",
		"Long('9000000000')",
		"Decimal128('19.99')",
		"ISODate('2026-01-15T10:00:00Z')",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("findOne output missing %q:\n%s", want, out)
		}
	}

	// updateOne
	out = mustEval(t, eng, buf, `db.users.updateOne({ name: "Bob" }, { $set: { age: 23 } })`)
	if !strings.Contains(out, "matchedCount: 1") || !strings.Contains(out, "modifiedCount: 1") {
		t.Fatalf("unexpected updateOne output:\n%s", out)
	}

	// updateMany
	out = mustEval(t, eng, buf, `db.users.updateMany({ age: { $gte: 28 } }, { $set: { senior: true } })`)
	if !strings.Contains(out, "modifiedCount: 3") {
		t.Fatalf("unexpected updateMany output:\n%s", out)
	}

	// findOneAndUpdate with returnDocument: "after"
	out = mustEval(t, eng, buf, `db.users.findOneAndUpdate({ name: "Charlie" }, { $inc: { age: 1 } }, { returnDocument: "after" })`)
	if !strings.Contains(out, "age: 31") {
		t.Fatalf("unexpected findOneAndUpdate output:\n%s", out)
	}

	// replaceOne
	out = mustEval(t, eng, buf, `db.users.replaceOne({ name: "Bob" }, { name: "Bob", age: 24, replaced: true })`)
	if !strings.Contains(out, "modifiedCount: 1") {
		t.Fatalf("unexpected replaceOne output:\n%s", out)
	}

	// bulkWrite
	out = mustEval(t, eng, buf, `db.users.bulkWrite([
		{ insertOne: { document: { name: "Diana", age: 40 } } },
		{ updateOne: { filter: { name: "Diana" }, update: { $set: { age: 41 } } } },
		{ deleteOne: { filter: { name: "Bob" } } }
	])`)
	if !strings.Contains(out, "insertedCount: 1") || !strings.Contains(out, "deletedCount: 1") {
		t.Fatalf("unexpected bulkWrite output:\n%s", out)
	}

	// deleteOne & countDocuments
	out = mustEval(t, eng, buf, `db.users.deleteOne({ name: "Diana" })`)
	if !strings.Contains(out, "deletedCount: 1") {
		t.Fatalf("unexpected deleteOne output:\n%s", out)
	}

	out = mustEval(t, eng, buf, `db.users.countDocuments()`)
	if strings.TrimSpace(out) != "3" {
		t.Fatalf("expected countDocuments=3, got %q", strings.TrimSpace(out))
	}

	// Regression: int64 max/min precision round-trip & ObjectId.toString()
	mustEval(t, eng, buf, `db.longs.insertOne({ max: NumberLong("9223372036854775807"), min: NumberLong("-9223372036854775808") })`)
	out = mustEval(t, eng, buf, `var d = db.longs.findOne({}); d.max.toString() + "|" + d.min.toString() + "|" + ObjectId.isValid(d._id.toString())`)
	if !strings.Contains(out, "9223372036854775807|-9223372036854775808|true") {
		t.Fatalf("int64/ObjectId regression failed:\n%s", out)
	}
}

func TestIntegrationCursorsAndPagination(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)

	// Insert 25 documents using JS loop
	mustEval(t, eng, buf, `
		var docs = [];
		for (var i = 1; i <= 25; i++) {
			docs.push({ idx: i, group: i % 2 === 0 ? "even" : "odd" });
		}
		db.items.insertMany(docs);
	`)

	// Chained cursor: sort + skip + limit + projection + toArray
	out := mustEval(t, eng, buf, `db.items.find({ group: "even" }, { _id: 0, idx: 1 }).sort({ idx: -1 }).skip(1).limit(2).toArray()`)
	if !strings.Contains(out, "idx: 22") || !strings.Contains(out, "idx: 20") {
		t.Fatalf("unexpected chained cursor output:\n%s", out)
	}

	// forEach & map
	out = mustEval(t, eng, buf, `
		var sum = 0;
		db.items.find({ idx: { $lte: 5 } }).forEach(function(d) { sum += d.idx; });
		sum
	`)
	if strings.TrimSpace(out) != "15" {
		t.Fatalf("expected forEach sum=15, got %q", strings.TrimSpace(out))
	}

	out = mustEval(t, eng, buf, `db.items.find({ idx: { $lte: 3 } }).sort({ idx: 1 }).map(function(d) { return d.idx * 10; })`)
	if !strings.Contains(out, "[ 10, 20, 30 ]") {
		t.Fatalf("unexpected map output:\n%s", out)
	}

	// Regression: forEach / map respect cursor offset after next()
	out = mustEval(t, eng, buf, `
		var c = db.items.find().sort({ idx: 1 }).limit(5);
		c.next();
		var n = 0;
		c.forEach(function() { n++; });
		n
	`)
	if strings.TrimSpace(out) != "4" {
		t.Fatalf("expected forEach after next() to visit 4 docs, got %q", strings.TrimSpace(out))
	}

	// explain with hint()
	out = mustEval(t, eng, buf, `db.items.find({ idx: 10 }).hint({ _id: 1 }).explain("queryPlanner")`)
	if !strings.Contains(out, "queryPlanner") || !strings.Contains(out, "_id_") {
		t.Fatalf("expected queryPlanner and _id_ hint in explain output:\n%s", out)
	}

	// Default 20-doc pagination + "it"
	out = mustEval(t, eng, buf, `db.items.find().sort({ idx: 1 })`)
	if !strings.Contains(out, `Type "it" for more`) || !strings.Contains(out, "idx: 20") || strings.Contains(out, "idx: 21") {
		t.Fatalf("unexpected first cursor batch:\n%s", out)
	}

	out = mustEval(t, eng, buf, `it`)
	if strings.Contains(out, `Type "it" for more`) || !strings.Contains(out, "idx: 21") || !strings.Contains(out, "idx: 25") {
		t.Fatalf("unexpected second cursor batch via it:\n%s", out)
	}
}

func TestIntegrationAggregationIndexesAndShellCommands(t *testing.T) {
	sess, eng, buf, dbName := setupIntegrationEngine(t)

	mustEval(t, eng, buf, `db.orders.insertMany([
		{ customer: "A", amount: 100, status: "paid" },
		{ customer: "A", amount: 50, status: "paid" },
		{ customer: "B", amount: 200, status: "paid" },
		{ customer: "C", amount: 80, status: "pending" }
	])`)

	// aggregate
	out := mustEval(t, eng, buf, `db.orders.aggregate([
		{ $match: { status: "paid" } },
		{ $group: { _id: "$customer", total: { $sum: "$amount" } } },
		{ $sort: { total: -1 } }
	]).toArray()`)
	if !strings.Contains(out, "_id: 'B'") || !strings.Contains(out, "total: 200") || !strings.Contains(out, "total: 150") {
		t.Fatalf("unexpected aggregate output:\n%s", out)
	}

	// distinct
	out = mustEval(t, eng, buf, `db.orders.distinct("status")`)
	if !strings.Contains(out, "'paid'") || !strings.Contains(out, "'pending'") {
		t.Fatalf("unexpected distinct output:\n%s", out)
	}

	// indexes: createIndex -> getIndexes -> dropIndex (by name and by key spec) + TTL expireAfterSeconds
	out = mustEval(t, eng, buf, `db.orders.createIndex({ customer: 1 }, { name: "idx_customer" })`)
	if !strings.Contains(out, "'idx_customer'") {
		t.Fatalf("unexpected createIndex output:\n%s", out)
	}
	out = mustEval(t, eng, buf, `db.orders.getIndexes()`)
	if !strings.Contains(out, "name: 'idx_customer'") {
		t.Fatalf("expected idx_customer in getIndexes:\n%s", out)
	}
	out = mustEval(t, eng, buf, `db.orders.dropIndex("idx_customer")`)
	if !strings.Contains(out, "ok: 1") {
		t.Fatalf("unexpected dropIndex output:\n%s", out)
	}
	mustEval(t, eng, buf, `db.orders.createIndex({ status: 1 }, { expireAfterSeconds: NumberLong(3600) })`)
	out = mustEval(t, eng, buf, `db.orders.dropIndex({ status: 1 })`)
	if !strings.Contains(out, "ok: 1") {
		t.Fatalf("unexpected dropIndex(keySpec) output:\n%s", out)
	}
	// dropIndex by key spec: descending, compound, and 2dsphere indexes
	mustEval(t, eng, buf, `db.orders.createIndex({ amount: -1 })`)
	out = mustEval(t, eng, buf, `db.orders.dropIndex({ amount: -1 })`)
	if !strings.Contains(out, "ok: 1") {
		t.Fatalf("unexpected dropIndex(descending keySpec) output:\n%s", out)
	}
	mustEval(t, eng, buf, `db.orders.createIndex({ customer: 1, status: -1 })`)
	out = mustEval(t, eng, buf, `db.orders.dropIndex({ customer: 1, status: -1 })`)
	if !strings.Contains(out, "ok: 1") {
		t.Fatalf("unexpected dropIndex(compound keySpec) output:\n%s", out)
	}
	mustEval(t, eng, buf, `db.orders.createIndex({ loc: "2dsphere" })`)
	out = mustEval(t, eng, buf, `db.orders.dropIndex({ loc: "2dsphere" })`)
	if !strings.Contains(out, "ok: 1") {
		t.Fatalf("unexpected dropIndex(2dsphere keySpec) output:\n%s", out)
	}

	// collection stats via $collStats (populated, empty created, and nonexistent collections)
	out = mustEval(t, eng, buf, `db.orders.stats()`)
	if !strings.Contains(out, "ns: '"+dbName+".orders'") || !strings.Contains(out, "storageSize:") {
		t.Fatalf("unexpected db.orders.stats() output:\n%s", out)
	}
	out = mustEval(t, eng, buf, `[db.orders.dataSize() > 0, db.orders.storageSize() >= 0, db.orders.totalIndexSize() >= 0, db.orders.totalSize() >= 0, db.orders.isCapped()]`)
	if !strings.Contains(out, "[ true, true, true, true, false ]") {
		t.Fatalf("unexpected collection size/capped helpers output:\n%s", out)
	}
	mustEval(t, eng, buf, `db.createCollection("empty_stats_coll")`)
	out = mustEval(t, eng, buf, `db.empty_stats_coll.stats()`)
	if !strings.Contains(out, "ns: '"+dbName+".empty_stats_coll'") || !strings.Contains(out, "ok: 1") {
		t.Fatalf("unexpected empty collection stats() output:\n%s", out)
	}
	out = mustEval(t, eng, buf, `[db.empty_stats_coll.dataSize() === 0, db.empty_stats_coll.storageSize() >= 0, db.empty_stats_coll.totalIndexSize() >= 0, db.empty_stats_coll.totalSize() >= 0, db.empty_stats_coll.isCapped()]`)
	if !strings.Contains(out, "[ true, true, true, true, false ]") {
		t.Fatalf("unexpected empty collection size/capped helpers output:\n%s", out)
	}
	out = mustEval(t, eng, buf, `db.nonexistent_stats_coll.stats()`)
	if !strings.Contains(out, "ns: '"+dbName+".nonexistent_stats_coll'") || !strings.Contains(out, "ok: 1") {
		t.Fatalf("unexpected nonexistent collection stats() output:\n%s", out)
	}
	out = mustEval(t, eng, buf, `[db.nonexistent_stats_coll.dataSize(), db.nonexistent_stats_coll.storageSize(), db.nonexistent_stats_coll.totalIndexSize(), db.nonexistent_stats_coll.totalSize(), db.nonexistent_stats_coll.isCapped()]`)
	if !strings.Contains(out, "[ 0, 0, 0, 0, false ]") {
		t.Fatalf("unexpected nonexistent collection size/capped helpers output:\n%s", out)
	}

	// shell commands: show collections, show dbs, db.stats(), db.version(), db.runCommand()
	out = mustEval(t, eng, buf, `show collections`)
	if !strings.Contains(out, "orders") {
		t.Fatalf("expected orders in show collections:\n%s", out)
	}
	out = mustEval(t, eng, buf, `show dbs`)
	if !strings.Contains(out, dbName) {
		t.Fatalf("expected %s in show dbs:\n%s", dbName, out)
	}
	out = mustEval(t, eng, buf, `db.version()`)
	if strings.TrimSpace(out) == "" {
		t.Fatal("expected non-empty db.version()")
	}
	out = mustEval(t, eng, buf, `db.runCommand({ ping: 1 })`)
	if !strings.Contains(out, "ok: 1") {
		t.Fatalf("unexpected ping output:\n%s", out)
	}

	// Replica set helpers & prompt (when running against a replica set)
	if info := sess.ServerInfo(); info.ReplicaSetName != "" {
		wantPrompt := fmt.Sprintf("%s [%s] %s> ", info.ReplicaSetName, info.Role, dbName)
		if got := sess.Prompt(); got != wantPrompt {
			t.Fatalf("unexpected RS prompt: got %q, want %q", got, wantPrompt)
		}
		out = mustEval(t, eng, buf, `rs.status()`)
		if !strings.Contains(out, "set: '"+info.ReplicaSetName+"'") {
			t.Fatalf("unexpected rs.status() output:\n%s", out)
		}
		out = mustEval(t, eng, buf, `rs.conf()`)
		if !strings.Contains(out, "_id: '"+info.ReplicaSetName+"'") {
			t.Fatalf("unexpected rs.conf() output:\n%s", out)
		}
	}

	// drop collection (destructive: requires --yes outside the REPL)
	eng.SetSafetyPolicy(SafetyPolicy{Yes: true})
	out = mustEval(t, eng, buf, `db.orders.drop()`)
	eng.SetSafetyPolicy(SafetyPolicy{})
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("expected drop()=true, got %q", strings.TrimSpace(out))
	}
}

func TestIntegrationSQLQueries(t *testing.T) {
	sess, eng, buf, _ := setupIntegrationEngine(t)
	_ = sess

	// Seed users and orders collections for SQL queries.
	mustEval(t, eng, buf, `db.sql_users.insertMany([
		{ _id: 1, name: "Alice", dept: "eng", age: 30, salary: 120 },
		{ _id: 2, name: "Bob", dept: "eng", age: 25, salary: 100 },
		{ _id: 3, name: "Charlie", dept: "sales", age: 35, salary: 90 },
		{ _id: 4, name: "Diana", dept: "ops", age: 28, salary: 110 }
	])`)
	mustEval(t, eng, buf, `db.sql_orders.insertMany([
		{ _id: 101, userId: 1, amount: 50, status: "paid" },
		{ _id: 102, userId: 1, amount: 75, status: "paid" },
		{ _id: 103, userId: 2, amount: 40, status: "pending" }
	])`)

	// 1. Basic SELECT / WHERE / ORDER BY / LIMIT / OFFSET (table view)
	out := mustEval(t, eng, buf, `SELECT name, age FROM sql_users WHERE age >= 25 ORDER BY age DESC LIMIT 2 OFFSET 1`)
	if !strings.Contains(out, "| Alice") || !strings.Contains(out, "| Diana") || !strings.Contains(out, "(2 rows)") {
		t.Fatalf("unexpected basic SQL table output:\n%s", out)
	}

	// 2. GROUP BY + HAVING + COUNT/SUM/AVG/MIN/MAX
	out = mustEval(t, eng, buf, `SELECT dept, COUNT(*) AS cnt, SUM(salary) AS total, AVG(salary) AS avg_sal, MIN(salary) AS min_sal, MAX(salary) AS max_sal FROM sql_users GROUP BY dept HAVING COUNT(*) >= 2 ORDER BY total DESC`)
	if !strings.Contains(out, "| eng") || !strings.Contains(out, "| 220") || !strings.Contains(out, "| 110") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("unexpected GROUP BY SQL output:\n%s", out)
	}

	// 3. INNER JOIN
	out = mustEval(t, eng, buf, `SELECT u.name, o.amount FROM sql_users u INNER JOIN sql_orders o ON u._id = o.userId WHERE o.status = 'paid' ORDER BY o.amount DESC`)
	if !strings.Contains(out, "| Alice") || !strings.Contains(out, "| 75") || !strings.Contains(out, "| 50") || !strings.Contains(out, "(2 rows)") {
		t.Fatalf("unexpected INNER JOIN SQL output:\n%s", out)
	}

	// 4. LEFT JOIN (includes Diana/Charlie with no orders)
	out = mustEval(t, eng, buf, `SELECT u.name, o.amount FROM sql_users u LEFT JOIN sql_orders o ON u._id = o.userId WHERE u.dept = 'ops'`)
	if !strings.Contains(out, "| Diana") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("unexpected LEFT JOIN SQL output:\n%s", out)
	}

	// 5. EXPLAIN SELECT prints compiled pipeline
	out = mustEval(t, eng, buf, `EXPLAIN SELECT dept, COUNT(*) AS cnt FROM sql_users GROUP BY dept`)
	if !strings.Contains(out, "db.sql_users.aggregate([") || !strings.Contains(out, `"$group"`) {
		t.Fatalf("unexpected EXPLAIN SQL output:\n%s", out)
	}

	// 6. Toggle JSON format (strict Extended JSON)
	mustEval(t, eng, buf, `\format json`)
	out = mustEval(t, eng, buf, `SELECT name FROM sql_users WHERE _id = 1`)
	if !strings.Contains(out, `"name": "Alice"`) {
		t.Fatalf("expected strict JSON output after \\format json, got:\n%s", out)
	}
	mustEval(t, eng, buf, `\format table`)
}

func TestIntegrationSQLDML(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)

	// 1. Multi-row INSERT with nested field and ISODate
	out := mustEval(t, eng, buf, `INSERT INTO dml_users (_id, name, age, profile.city, createdAt) VALUES (1, 'Alice', 28, 'Beijing', ISODate('2026-01-02T03:04:05Z')), (2, 'Bob', 22, 'Shanghai', ISODate('2026-01-03T00:00:00Z'))`)
	if !strings.Contains(out, "insertedCount: 2") {
		t.Fatalf("expected insertedCount: 2, got:\n%s", out)
	}

	// 2. UPDATE with $set and $inc
	out = mustEval(t, eng, buf, `UPDATE dml_users SET profile.city = 'Shenzhen', age = age + 2 WHERE name = 'Alice'`)
	if !strings.Contains(out, "modifiedCount: 1") {
		t.Fatalf("expected modifiedCount: 1, got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT name, age, profile.city FROM dml_users WHERE _id = 1`)
	if !strings.Contains(out, "| 30") || !strings.Contains(out, "| Shenzhen") {
		t.Fatalf("unexpected updated row:\n%s", out)
	}

	// 3. UPDATE / DELETE without WHERE are WriteGuard destructive operations:
	// rejected in non-REPL mode without --yes.
	if _, err := eng.Eval(`UPDATE dml_users SET age = 99`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected UPDATE without WHERE to be a security refusal, got: %v", err)
	}
	if _, err := eng.Eval(`DELETE FROM dml_users`); err == nil || !IsSecurityError(err) {
		t.Fatalf("expected DELETE without WHERE to be a security refusal, got: %v", err)
	}

	// 4. Targeted DELETE (plain OpWrite, no --yes needed)
	out = mustEval(t, eng, buf, `DELETE FROM dml_users WHERE age < 25`)
	if !strings.Contains(out, "deletedCount: 1") {
		t.Fatalf("expected deletedCount: 1, got:\n%s", out)
	}

	// 5. Full-collection DELETE with WHERE 1 = 1 is destructive and requires --yes.
	eng.SetSafetyPolicy(SafetyPolicy{Yes: true})
	out = mustEval(t, eng, buf, `DELETE FROM dml_users WHERE 1 = 1`)
	if !strings.Contains(out, "deletedCount: 1") {
		t.Fatalf("expected deletedCount: 1 on remaining row, got:\n%s", out)
	}
	eng.SetSafetyPolicy(SafetyPolicy{})

	// 6. ObjectId _id auto-coercion with post-result warning vs explicit ObjectId()
	oidHex := "6b0e8c12dfabe30baed00c78"
	out = mustEval(t, eng, buf, `INSERT INTO dml_users (_id, name, age) VALUES (ObjectId('`+oidHex+`'), 'Carol', 33)`)
	if !strings.Contains(out, "acknowledged: true") {
		t.Fatalf("expected acknowledged insert, got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT name, age FROM dml_users WHERE _id = '`+oidHex+`'`)
	if !strings.Contains(out, "| Carol") || !strings.Contains(out, "(1 row)") || !strings.Contains(out, "Warning: auto-converted 24-char hex string") {
		t.Fatalf("expected matched row + post-result warning, got:\n%s", out)
	}
	if strings.Index(out, "(1 row)") > strings.Index(out, "Warning:") {
		t.Fatalf("expected warning after (1 row), got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `UPDATE dml_users SET age = 34 WHERE _id = '`+oidHex+`'`)
	if !strings.Contains(out, "modifiedCount: 1") || !strings.Contains(out, "Warning: auto-converted 24-char hex string") {
		t.Fatalf("expected UPDATE _id auto-coercion + warning, got:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT name, age FROM dml_users WHERE _id = ObjectId('`+oidHex+`')`)
	if !strings.Contains(out, "| 34") || strings.Contains(out, "Warning:") {
		t.Fatalf("expected matched row without warning for explicit ObjectId(), got:\n%s", out)
	}
}

func TestIntegrationProfileAppDBAuthSource(t *testing.T) {
	_, eng, buf, dbName := setupIntegrationEngine(t)

	baseURI := os.Getenv("MONGO_TEST_URI")
	uBase, err := url.Parse(baseURI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", baseURI, err)
	}
	uBase.Path = "/" + dbName
	targetURI := uBase.String()

	acct := "appuser"
	tok := fmt.Sprintf("it-%d", time.Now().UnixNano())
	mustEval(t, eng, buf, fmt.Sprintf(
		`db.runCommand({ createUser: %q, pwd: %q, roles: [{ role: "readWrite", db: %q }] })`,
		acct, tok, dbName,
	))
	t.Cleanup(func() {
		_, _ = eng.Eval(`db.runCommand({ dropAllUsersFromDatabase: 1 })`)
	})

	uCred, err := url.Parse(targetURI)
	if err != nil {
		t.Fatalf("url.Parse(%q): %v", targetURI, err)
	}
	uCred.User = url.UserPassword(acct, tok)

	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	store := &config.ProfileStore{
		Profiles: map[string]config.Profile{
			"uri_with_creds": {URI: uCred.String()},
			"uri_saved_user": {URI: targetURI, Username: acct},
		},
	}
	if err := config.SaveProfileStore(cfgPath, store); err != nil {
		t.Fatalf("SaveProfileStore: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// 1. URI profile with embedded credentials and no authSource authenticates against dbName.
	opts1, _, err := config.Parse([]string{"--config", cfgPath, "--profile", "uri_with_creds"})
	if err != nil {
		t.Fatalf("Parse(uri_with_creds): %v", err)
	}
	sess1, err := client.Connect(ctx, opts1)
	if err != nil {
		t.Fatalf("Connect(uri_with_creds) failed: %v", err)
	}
	_ = sess1.Close(ctx)

	// 2. URI profile with saved Username (no password in URI) resolves AuthDB=dbName
	// and authenticates against dbName once password is supplied (simulating prompt).
	opts2, _, err := config.Parse([]string{"--config", cfgPath, "--profile", "uri_saved_user"})
	if err != nil {
		t.Fatalf("Parse(uri_saved_user): %v", err)
	}
	if opts2.AuthDB != dbName || !opts2.PromptPassword {
		t.Fatalf("expected AuthDB=%q PromptPassword=true, got AuthDB=%q PromptPassword=%v", dbName, opts2.AuthDB, opts2.PromptPassword)
	}
	opts2.Password = tok
	sess2, err := client.Connect(ctx, opts2)
	if err != nil {
		t.Fatalf("Connect(uri_saved_user) failed: %v", err)
	}
	_ = sess2.Close(ctx)

	// 3. URI profile with --username override resolves AuthDB=dbName and authenticates.
	opts3, _, err := config.Parse([]string{"--config", cfgPath, "--profile", "uri_with_creds", "--username", acct})
	if err != nil {
		t.Fatalf("Parse(uri_with_creds --username): %v", err)
	}
	if opts3.AuthDB != dbName || !opts3.PromptPassword {
		t.Fatalf("expected AuthDB=%q PromptPassword=true, got AuthDB=%q PromptPassword=%v", dbName, opts3.AuthDB, opts3.PromptPassword)
	}
	opts3.Password = tok
	sess3, err := client.Connect(ctx, opts3)
	if err != nil {
		t.Fatalf("Connect(uri_with_creds --username) failed: %v", err)
	}
	_ = sess3.Close(ctx)
}

func TestIntegrationSQLCaseAndScalarFunctions(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)

	mustEval(t, eng, buf, `db.expr_orders.insertMany([
		{ _id: 1, customer: "  Alice ", dept: "eng", status: "paid", amount: 120.45, note: null, createdAt: ISODate("2025-03-15T10:30:00Z") },
		{ _id: 2, customer: "Bob", dept: "eng", status: "pending", amount: 45.0, note: "rush", createdAt: ISODate("2025-03-20T08:00:00Z") },
		{ _id: 3, customer: "Charlie", dept: "sales", status: "paid", amount: 300.0, note: null, createdAt: ISODate("2026-07-04T14:15:00Z") }
	])`)

	// 1. Searched & simple CASE WHEN + string functions + COALESCE + ROUND
	out := mustEval(t, eng, buf, `
		SELECT
			UPPER(TRIM(customer)) AS uname,
			SUBSTR(TRIM(customer), 1, 3) AS prefix,
			LENGTH(TRIM(customer)) AS clen,
			CONCAT(dept, ':', status) AS tag,
			COALESCE(note, 'none') AS n,
			ROUND(amount, 1) AS amt,
			CASE WHEN amount >= 200 THEN 'vip' WHEN amount >= 100 THEN 'mid' ELSE 'std' END AS tier,
			CASE status WHEN 'paid' THEN 1 ELSE 0 END AS is_paid
		FROM expr_orders
		WHERE LOWER(TRIM(customer)) = 'alice'
	`)
	for _, want := range []string{"| ALICE", "| Ali", "| 5", "| eng:paid", "| none", "| 120.5", "| mid", "| 1", "(1 row)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in CASE/string output:\n%s", want, out)
		}
	}

	// 2. Date functions: YEAR, MONTH, DAY, DATE_FORMAT, DATE_DIFF
	out = mustEval(t, eng, buf, `
		SELECT
			YEAR(createdAt) AS yr,
			MONTH(createdAt) AS mo,
			DAY(createdAt) AS dy,
			DATE_FORMAT(createdAt, '%Y-%m-%d') AS dstr,
			DATE_DIFF(DATE_ADD(createdAt, 5, 'day'), createdAt, 'day') AS diff_days
		FROM expr_orders
		WHERE _id = 3
	`)
	for _, want := range []string{"| 2026", "| 7", "| 4", "| 2026-07-04", "| 5", "(1 row)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in date output:\n%s", want, out)
		}
	}

	// 3. GROUP BY expression alias + conditional SUM(CASE ...) & COUNT(CASE ...)
	out = mustEval(t, eng, buf, `
		SELECT
			YEAR(createdAt) AS yr,
			COUNT(*) AS total_cnt,
			COUNT(CASE WHEN status = 'paid' THEN 1 END) AS paid_cnt,
			SUM(CASE WHEN status = 'paid' THEN amount ELSE 0 END) AS paid_amt
		FROM expr_orders
		GROUP BY yr
		ORDER BY yr ASC
	`)
	for _, want := range []string{"| 2025", "| 2", "| 120.45", "| 2026", "| 300", "(2 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in grouped CASE/YEAR output:\n%s", want, out)
		}
	}

	// 4. SELECT *, <expr> preserves all document fields alongside computed column
	out = mustEval(t, eng, buf, `SELECT *, LOWER(TRIM(customer)) AS lname FROM expr_orders WHERE _id = 1`)
	for _, want := range []string{"| eng", "| 120.45", "| alice", "(1 row)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in SELECT *, <expr> output:\n%s", want, out)
		}
	}

	// 5. ORDER BY expression referencing a SELECT alias sorts accurately
	out = mustEval(t, eng, buf, `SELECT TRIM(customer) AS cname, LOWER(TRIM(customer)) AS l FROM expr_orders ORDER BY UPPER(l) DESC`)
	idxCharlie := strings.Index(out, "Charlie")
	idxBob := strings.Index(out, "Bob")
	idxAlice := strings.Index(out, "Alice")
	if idxCharlie < 0 || idxBob < 0 || idxAlice < 0 || !(idxCharlie < idxBob && idxBob < idxAlice) {
		t.Fatalf("expected descending order Charlie, Bob, Alice for ORDER BY UPPER(l) DESC:\n%s", out)
	}

	// 6. Bare boolean-valued CASE expression as HAVING root
	out = mustEval(t, eng, buf, `SELECT dept, COUNT(*) AS cnt FROM expr_orders GROUP BY dept HAVING CASE WHEN COUNT(*) > 1 THEN true ELSE false END`)
	if !strings.Contains(out, "| eng") || strings.Contains(out, "| sales") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("unexpected HAVING bare CASE output:\n%s", out)
	}
}

func TestIntegrationSQLUnnest(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)

	mustEval(t, eng, buf, `db.unnest_orders.insertMany([
		{ _id: 1, customer: "Alice", csv: "go,mongo", tags: ["vip", "fast"], items: [
			{ sku: "A1", qty: 2, labels: ["hot", "new"] },
			{ sku: "B2", qty: 1, labels: ["sale"] }
		]},
		{ _id: 2, customer: "Bob", csv: "sql", tags: ["std"], items: [
			{ sku: "A1", qty: 3, labels: ["hot"] }
		]},
		{ _id: 3, customer: "Charlie", csv: "", tags: [], items: [] }
	])`)

	// 1. Comma-separated scalar array UNNEST (INNER semantics drops empty tags)
	out := mustEval(t, eng, buf, `SELECT o.customer, tag FROM unnest_orders o, UNNEST(o.tags) AS tag ORDER BY o._id ASC, tag ASC`)
	for _, want := range []string{"| Alice", "| fast", "| vip", "| Bob", "| std", "(3 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in scalar UNNEST output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Charlie") {
		t.Fatalf("expected INNER UNNEST to drop Charlie with empty tags:\n%s", out)
	}

	// 2. Subdocument array UNNEST + GROUP BY + SUM
	out = mustEval(t, eng, buf, `
		SELECT item.sku, SUM(item.qty) AS total_qty
		FROM unnest_orders o
		CROSS JOIN UNNEST(o.items) AS item
		GROUP BY item.sku
		ORDER BY total_qty DESC
	`)
	for _, want := range []string{"| A1", "| 5", "| B2", "| 1", "(2 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in grouped UNNEST output:\n%s", want, out)
		}
	}

	// 3. LEFT JOIN UNNEST WITH ORDINALITY AS t(tag, pos) preserves empty array with null pos and 1-based positions
	out = mustEval(t, eng, buf, `
		SELECT o.customer, t.tag, t.pos
		FROM unnest_orders o
		LEFT JOIN UNNEST(o.tags) WITH ORDINALITY AS t(tag, pos) ON true
		ORDER BY o._id ASC, t.pos ASC
	`)
	for _, want := range []string{"| Alice", "| vip", "| 1", "| fast", "| 2", "| Bob", "| std", "| Charlie", "| null", "(4 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in LEFT JOIN UNNEST WITH ORDINALITY output:\n%s", want, out)
		}
	}

	// 4. WITH OFFSET AS idx (0-based)
	out = mustEval(t, eng, buf, `
		SELECT o.customer, tag, idx
		FROM unnest_orders o
		CROSS JOIN UNNEST(o.tags) AS tag WITH OFFSET AS idx
		WHERE o._id = 1
		ORDER BY idx ASC
	`)
	for _, want := range []string{"| vip", "| 0", "| fast", "| 1", "(2 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in WITH OFFSET output:\n%s", want, out)
		}
	}

	// 5. UNNEST(SPLIT(...)) expression
	out = mustEval(t, eng, buf, `
		SELECT o.customer, part
		FROM unnest_orders o, UNNEST(SPLIT(o.csv, ',')) AS part
		WHERE o._id = 1
		ORDER BY part ASC
	`)
	for _, want := range []string{"| go", "| mongo", "(2 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in UNNEST(SPLIT) output:\n%s", want, out)
		}
	}

	// 6. Chained nested UNNEST
	out = mustEval(t, eng, buf, `
		SELECT lbl, COUNT(*) AS cnt
		FROM unnest_orders o
		CROSS JOIN UNNEST(o.items) AS item
		CROSS JOIN UNNEST(item.labels) AS lbl
		GROUP BY lbl
		ORDER BY cnt DESC, lbl ASC
	`)
	for _, want := range []string{"| hot", "| 2", "| new", "| sale", "(3 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in chained UNNEST output:\n%s", want, out)
		}
	}
}

func TestIntegrationSQLUpsert(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)

	// 1. Single-row ON CONFLICT (_id) DO NOTHING: first inserts, second is ignored
	out := mustEval(t, eng, buf, `INSERT INTO upsert_users (_id, name, role, visits) VALUES (1, 'Alice', 'member', 1) ON CONFLICT (_id) DO NOTHING`)
	if !strings.Contains(out, "upsertedCount: 1") {
		t.Fatalf("expected upsertedCount: 1 on first DO NOTHING:\n%s", out)
	}
	out = mustEval(t, eng, buf, `INSERT INTO upsert_users (_id, name, role, visits) VALUES (1, 'Alice-Overwrite', 'admin', 99) ON CONFLICT (_id) DO NOTHING`)
	if !strings.Contains(out, "matchedCount: 1") || !strings.Contains(out, "modifiedCount: 0") || !strings.Contains(out, "upsertedCount: 0") {
		t.Fatalf("expected no-op on conflicting DO NOTHING:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT _id, name, role, visits FROM upsert_users WHERE _id = 1`)
	for _, want := range []string{"| Alice", "| member", "| 1", "(1 row)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected original row preserved after DO NOTHING (%q):\n%s", want, out)
		}
	}

	// 2. DO UPDATE SET with EXCLUDED.<col>, literal, $inc, and $setOnInsert preservation
	out = mustEval(t, eng, buf, `
		INSERT INTO upsert_users (_id, name, role, visits)
		VALUES (1, 'Alice v2', 'should_not_change', 2)
		ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.name, visits = visits + EXCLUDED.visits, status = 'active'
	`)
	if !strings.Contains(out, "matchedCount: 1") || !strings.Contains(out, "modifiedCount: 1") {
		t.Fatalf("expected matchedCount: 1 modifiedCount: 1 on DO UPDATE:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT _id, name, role, visits, status FROM upsert_users WHERE _id = 1`)
	for _, want := range []string{"| Alice v2", "| member", "| 3", "| active"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected updated fields + preserved role (%q):\n%s", want, out)
		}
	}

	// 3. Multi-row batch UPSERT (1 update + 1 insert)
	out = mustEval(t, eng, buf, `
		INSERT INTO upsert_users (_id, name, role, visits)
		VALUES (1, 'Alice v3', 'ignored', 1), (2, 'Bob', 'editor', 5)
		ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.name, visits = visits + EXCLUDED.visits
	`)
	if !strings.Contains(out, "matchedCount: 1") || !strings.Contains(out, "upsertedCount: 1") {
		t.Fatalf("expected 1 match + 1 upsert in batch UPSERT:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT _id, name, role, visits FROM upsert_users ORDER BY _id ASC`)
	for _, want := range []string{"| Alice v3", "| member", "| 4", "| Bob", "| editor", "| 5", "(2 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q after batch UPSERT:\n%s", want, out)
		}
	}

	// 4. Mismatched initial value with hits = hits + 1 (pipeline upsert preserves initial 10 on insert, then increments to 11)
	mustEval(t, eng, buf, `INSERT INTO upsert_counters (_id, hits, label) VALUES ('home', 10, 'main') ON CONFLICT (_id) DO UPDATE SET hits = hits + 1`)
	out = mustEval(t, eng, buf, `SELECT _id, hits, label FROM upsert_counters WHERE _id = 'home'`)
	for _, want := range []string{"| home", "| 10", "| main"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected initial hits=10 on first pipeline upsert (%q):\n%s", want, out)
		}
	}
	mustEval(t, eng, buf, `INSERT INTO upsert_counters (_id, hits, label) VALUES ('home', 10, 'other') ON CONFLICT (_id) DO UPDATE SET hits = hits + 1`)
	out = mustEval(t, eng, buf, `SELECT _id, hits, label FROM upsert_counters WHERE _id = 'home'`)
	for _, want := range []string{"| home", "| 11", "| main"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected incremented hits=11 and preserved label=main (%q):\n%s", want, out)
		}
	}

	// 5. Existing matched doc missing the incremented field gets 0 + delta (not VALUES init 10)
	mustEval(t, eng, buf, `db.upsert_counters.insertOne({ _id: "nohits", label: "existing" })`)
	mustEval(t, eng, buf, `INSERT INTO upsert_counters (_id, hits, label) VALUES ('nohits', 10, 'new') ON CONFLICT (_id) DO UPDATE SET hits = hits + 1`)
	out = mustEval(t, eng, buf, `SELECT _id, hits, label FROM upsert_counters WHERE _id = 'nohits'`)
	for _, want := range []string{"| nohits", "| 1", "| existing"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected hits=1 (0+delta) on existing doc missing hits (%q):\n%s", want, out)
		}
	}

	// 6. SET literal differing from VALUES + SET-only field: insert uses VALUES (and omits SET-only), conflict applies SET
	mustEval(t, eng, buf, `INSERT INTO upsert_roles (_id, role) VALUES (1, 'member') ON CONFLICT (_id) DO UPDATE SET role = 'admin', promoted = true`)
	out = mustEval(t, eng, buf, `SELECT _id, role, promoted FROM upsert_roles WHERE _id = 1`)
	if !strings.Contains(out, "| member") || strings.Contains(out, "admin") || strings.Contains(out, "true") {
		t.Fatalf("expected insert path to store role=member and omit promoted:\n%s", out)
	}
	mustEval(t, eng, buf, `INSERT INTO upsert_roles (_id, role) VALUES (1, 'member') ON CONFLICT (_id) DO UPDATE SET role = 'admin', promoted = true`)
	out = mustEval(t, eng, buf, `SELECT _id, role, promoted FROM upsert_roles WHERE _id = 1`)
	for _, want := range []string{"| admin", "| true"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected conflict path to update role=admin and promoted=true (%q):\n%s", want, out)
		}
	}

	// 7. Duplicate conflict keys within one multi-row statement are applied sequentially
	mustEval(t, eng, buf, `INSERT INTO upsert_dup (_id, visits) VALUES (1, 1), (1, 2) ON CONFLICT (_id) DO UPDATE SET visits = visits + EXCLUDED.visits`)
	out = mustEval(t, eng, buf, `SELECT _id, visits FROM upsert_dup WHERE _id = 1`)
	if !strings.Contains(out, "| 3") {
		t.Fatalf("expected sequential application visits=3 for duplicate keys in one batch:\n%s", out)
	}

	// 8. Existing document containing ONLY _id must take the conflict update path (not fresh insert)
	mustEval(t, eng, buf, `db.upsert_counters.insertOne({ _id: "onlyid" })`)
	mustEval(t, eng, buf, `INSERT INTO upsert_counters (_id, hits, label) VALUES ('onlyid', 10, 'new') ON CONFLICT (_id) DO UPDATE SET hits = hits + 1`)
	out = mustEval(t, eng, buf, `SELECT _id, hits, label FROM upsert_counters WHERE _id = 'onlyid'`)
	if !strings.Contains(out, "| onlyid") || !strings.Contains(out, "| 1") || strings.Contains(out, "new") {
		t.Fatalf("expected conflict path (hits=1, no label='new') on _id-only existing doc:\n%s", out)
	}

	// 9. Two-phase _id upsert must surface duplicate key errors from another unique index (never silently succeed)
	mustEval(t, eng, buf, `db.upsert_uniq.createIndex({ email: 1 }, { unique: true })`)
	mustEval(t, eng, buf, `db.upsert_uniq.insertOne({ _id: 1, email: "alice@example.com", hits: 1 })`)
	buf.Reset()
	if _, err := eng.Eval(`INSERT INTO upsert_uniq (_id, email, hits) VALUES (2, 'alice@example.com', 10) ON CONFLICT (_id) DO UPDATE SET hits = hits + 1`); err == nil {
		t.Fatalf("expected duplicate key error on secondary unique index email, got output:\n%s", buf.String())
	}
	out = mustEval(t, eng, buf, `SELECT COUNT(*) AS cnt FROM upsert_uniq`)
	if !strings.Contains(out, "| 1") {
		t.Fatalf("expected only original row to remain after unique email conflict:\n%s", out)
	}

	// 10. Composite conflict target ON CONFLICT (_id, slug) with colliding _id and different slug must surface duplicate key error
	mustEval(t, eng, buf, `db.upsert_comp.insertOne({ _id: 1, slug: "orig", hits: 5 })`)
	buf.Reset()
	if _, err := eng.Eval(`INSERT INTO upsert_comp (_id, slug, hits) VALUES (1, 'other', 10) ON CONFLICT (_id, slug) DO UPDATE SET hits = hits + 1`); err == nil {
		t.Fatalf("expected duplicate key error on composite (_id, slug) mismatch, got output:\n%s", buf.String())
	}
	out = mustEval(t, eng, buf, `SELECT _id, slug, hits FROM upsert_comp WHERE _id = 1`)
	if !strings.Contains(out, "| orig") || !strings.Contains(out, "| 5") {
		t.Fatalf("expected original composite doc preserved after duplicate _id error:\n%s", out)
	}
}

func TestIntegrationSQLCTEAndSubqueries(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)

	mustEval(t, eng, buf, `db.cte_users.insertMany([
		{ _id: 1, name: "Alice", dept: "eng", salary: 120 },
		{ _id: 2, name: "Bob", dept: "eng", salary: 80 },
		{ _id: 3, name: "Charlie", dept: "sales", salary: 150 },
		{ _id: 4, name: "Dave", dept: "ops", salary: 90 }
	])`)
	mustEval(t, eng, buf, `db.cte_orders.insertMany([
		{ _id: 101, userId: 1, status: "paid", amount: 200 },
		{ _id: 102, userId: 1, status: "paid", amount: 50 },
		{ _id: 103, userId: 2, status: "pending", amount: 300 },
		{ _id: 104, userId: 3, status: "paid", amount: 80 }
	])`)
	mustEval(t, eng, buf, `db.cte_banned.insertMany([{ _id: 1, userId: 3 }])`)

	// 1. Chained CTEs in FROM
	out := mustEval(t, eng, buf, `
		WITH paid AS (SELECT userId, amount FROM cte_orders WHERE status = 'paid'),
		     totals AS (SELECT userId, SUM(amount) AS total FROM paid GROUP BY userId)
		SELECT userId, total FROM totals WHERE total >= 100 ORDER BY total DESC
	`)
	for _, want := range []string{"| 1", "| 250", "(1 row)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in chained CTE output:\n%s", want, out)
		}
	}

	// 2. CTE in LEFT JOIN (user + aggregated spend)
	out = mustEval(t, eng, buf, `
		WITH spend AS (SELECT userId, SUM(amount) AS total FROM cte_orders WHERE status = 'paid' GROUP BY userId)
		SELECT u.name, COALESCE(s.total, 0) AS total
		FROM cte_users u
		LEFT JOIN spend s ON u._id = s.userId
		ORDER BY u._id ASC
	`)
	for _, want := range []string{"| Alice", "| 250", "| Bob", "| 0", "| Charlie", "| 80", "| Dave", "(4 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in CTE LEFT JOIN output:\n%s", want, out)
		}
	}

	// 3. Derived table in FROM
	out = mustEval(t, eng, buf, `
		SELECT sub.dept, sub.avg_sal
		FROM (SELECT dept, AVG(salary) AS avg_sal FROM cte_users GROUP BY dept) AS sub
		WHERE sub.avg_sal >= 100
		ORDER BY sub.avg_sal DESC
	`)
	for _, want := range []string{"| sales", "| 150", "| eng", "| 100", "(2 rows)"} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in FROM derived table output:\n%s", want, out)
		}
	}

	// 4. WHERE IN (SELECT ...) and NOT IN (SELECT ...) with CTE + SELECT * (no __sub_* leak)
	out = mustEval(t, eng, buf, `
		WITH paid_users AS (SELECT userId FROM cte_orders WHERE status = 'paid')
		SELECT * FROM cte_users
		WHERE _id IN (SELECT userId FROM paid_users)
		  AND _id NOT IN (SELECT userId FROM cte_banned)
		ORDER BY _id ASC
	`)
	if !strings.Contains(out, "| Alice") || strings.Contains(out, "Charlie") || strings.Contains(out, "__sub_") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("unexpected WHERE IN / NOT IN subquery output:\n%s", out)
	}

	// 5. LIMIT 0 inside derived table yields 0 rows (and COUNT(*) = 0)
	out = mustEval(t, eng, buf, `SELECT COUNT(*) AS cnt FROM (SELECT * FROM cte_users LIMIT 0) sub`)
	if !strings.Contains(out, "| 0") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("expected COUNT(*)=0 for LIMIT 0 derived table:\n%s", out)
	}

	// 6. Ungrouped aggregate over empty input inside CTE and derived table preserves synthesized row (cnt=0)
	out = mustEval(t, eng, buf, `WITH c AS (SELECT COUNT(*) AS cnt FROM cte_users WHERE _id = 999) SELECT * FROM c`)
	if !strings.Contains(out, "| 0") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("expected synthesized cnt=0 row from empty ungrouped-aggregate CTE:\n%s", out)
	}
	out = mustEval(t, eng, buf, `SELECT * FROM (SELECT COUNT(*) AS cnt FROM cte_users WHERE _id = 999) sub`)
	if !strings.Contains(out, "| 0") || !strings.Contains(out, "(1 row)") {
		t.Fatalf("expected synthesized cnt=0 row from empty ungrouped-aggregate derived table:\n%s", out)
	}
}

func TestIntegrationSQLStreamingPaginationAndMaxRows(t *testing.T) {
	_, eng, buf, _ := setupIntegrationEngine(t)
	defer eng.Close()

	mustEval(t, eng, buf, `
		var docs = [];
		for (var i = 1; i <= 12; i++) {
			docs.push({ _id: i, n: i, label: "item-" + i });
		}
		db.stream_items.insertMany(docs);
	`)

	// 1. Interactive SQL pagination with "it" (pageSize=5 across 12 rows: 5 + 5 + 2)
	eng.SetInteractive(true)
	eng.SetSQLPageSize(5)
	eng.SetMaxRows(0)

	out := mustEval(t, eng, buf, `SELECT _id, label FROM stream_items ORDER BY _id ASC`)
	if !strings.Contains(out, "| item-1") || !strings.Contains(out, "| item-5") || strings.Contains(out, "| item-6") {
		t.Fatalf("unexpected page 1 rows:\n%s", out)
	}
	if !strings.Contains(out, "(rows 1-5)") || !strings.Contains(out, `Type "it" for more`) {
		t.Fatalf("expected page 1 footer and it prompt:\n%s", out)
	}

	out = mustEval(t, eng, buf, `it`)
	if !strings.Contains(out, "| item-6") || !strings.Contains(out, "| item-10") || !strings.Contains(out, "(rows 6-10)") || !strings.Contains(out, `Type "it" for more`) {
		t.Fatalf("unexpected page 2 output:\n%s", out)
	}

	out = mustEval(t, eng, buf, `it`)
	if !strings.Contains(out, "| item-11") || !strings.Contains(out, "| item-12") || !strings.Contains(out, "(rows 11-12, 12 total)") || strings.Contains(out, `Type "it" for more`) {
		t.Fatalf("unexpected final page 3 output:\n%s", out)
	}

	// 2. Default row cap (\limit 5) truncates with explicit warning; explicit LIMIT overrides \limit
	eng.SetInteractive(false)
	mustEval(t, eng, buf, `\limit 5`)
	out = mustEval(t, eng, buf, `SELECT _id, label FROM stream_items ORDER BY _id ASC`)
	if !strings.Contains(out, "(5 rows)") || strings.Contains(out, "item-6") || !strings.Contains(out, "Warning: result truncated at 5 rows") {
		t.Fatalf("expected truncation at 5 rows with warning:\n%s", out)
	}

	// Explicit LIMIT 8 overrides \limit 5 without truncation warning
	out = mustEval(t, eng, buf, `SELECT _id, label FROM stream_items ORDER BY _id ASC LIMIT 8`)
	if !strings.Contains(out, "(8 rows)") || !strings.Contains(out, "| item-8") || strings.Contains(out, "Warning: result truncated") {
		t.Fatalf("expected explicit LIMIT 8 to override \\limit 5:\n%s", out)
	}

	// Aggregate query also respects \limit 5
	out = mustEval(t, eng, buf, `SELECT _id, COUNT(*) AS cnt FROM stream_items GROUP BY _id ORDER BY _id ASC`)
	if !strings.Contains(out, "(5 rows)") || !strings.Contains(out, "Warning: result truncated at 5 rows") {
		t.Fatalf("expected aggregate query truncation at 5 rows:\n%s", out)
	}

	// 3. Streaming CSV, TSV, and JSON formats with \limit 0 (all 12 rows)
	mustEval(t, eng, buf, `\limit 0`)
	mustEval(t, eng, buf, `\format csv`)
	out = mustEval(t, eng, buf, `SELECT _id, label FROM stream_items ORDER BY _id ASC`)
	csvLines := strings.Split(strings.TrimSpace(out), "\n")
	if len(csvLines) != 13 || csvLines[0] != "_id,label" || csvLines[12] != "12,item-12" {
		t.Fatalf("unexpected streaming CSV output (lines=%d):\n%s", len(csvLines), out)
	}

	mustEval(t, eng, buf, `\format json`)
	out = mustEval(t, eng, buf, `SELECT _id, label FROM stream_items ORDER BY _id ASC`)
	if !strings.HasPrefix(strings.TrimSpace(out), "[") || !strings.HasSuffix(strings.TrimSpace(out), "]") || !strings.Contains(out, `"item-12"`) {
		t.Fatalf("unexpected streaming JSON output:\n%s", out)
	}

	// 4. Interactive markdown pagination emits page footers + "it" prompt
	eng.SetInteractive(true)
	eng.SetSQLPageSize(5)
	mustEval(t, eng, buf, `\format markdown`)
	out = mustEval(t, eng, buf, `SELECT _id, label FROM stream_items ORDER BY _id ASC`)
	if !strings.Contains(out, "| 1 | item-1 |") || !strings.Contains(out, "(rows 1-5)") || !strings.Contains(out, `Type "it" for more`) {
		t.Fatalf("unexpected interactive markdown page 1:\n%s", out)
	}
	out = mustEval(t, eng, buf, `it`)
	if !strings.Contains(out, "| 6 | item-6 |") || !strings.Contains(out, "(rows 6-10)") || !strings.Contains(out, `Type "it" for more`) {
		t.Fatalf("unexpected interactive markdown page 2:\n%s", out)
	}
	out = mustEval(t, eng, buf, `it`)
	if !strings.Contains(out, "| 12 | item-12 |") || !strings.Contains(out, "(rows 11-12, 12 total)") || strings.Contains(out, `Type "it" for more`) {
		t.Fatalf("unexpected interactive markdown final page:\n%s", out)
	}
	mustEval(t, eng, buf, `\format table`)
	eng.SetInteractive(false)

	// 5. ShellCursor.count() must NOT consume the cursor (find and aggregate)
	out = mustEval(t, eng, buf, `
		var c = db.stream_items.find().sort({ _id: 1 }).limit(5);
		[c.count(), c.toArray().length]
	`)
	if !strings.Contains(out, "[ 5, 5 ]") {
		t.Fatalf("expected find cursor count() to preserve toArray() (got [ 5, 5 ]):\n%s", out)
	}
	out = mustEval(t, eng, buf, `
		var c = db.stream_items.aggregate([{ $match: { _id: { $lte: 4 } } }]);
		[c.count(), c.toArray().length]
	`)
	if !strings.Contains(out, "[ 4, 4 ]") {
		t.Fatalf("expected aggregate cursor count() to preserve toArray() (got [ 4, 4 ]):\n%s", out)
	}
	// $out is destructive under WriteGuard; confirm with --yes for this test.
	eng.SetSafetyPolicy(SafetyPolicy{Yes: true})
	out = mustEval(t, eng, buf, `
		db.stream_items.aggregate([{ $match: { _id: { $lte: 2 } } }, { $out: "stream_items_out" }]).count()
	`)
	if strings.TrimSpace(out) != "0" {
		t.Fatalf("expected aggregate $out cursor count() to return 0 without error, got:\n%s", out)
	}

	// 6. Terminal-write ($merge) aggregate executes at most once across count()->toArray() and toArray()->count()
	mustEval(t, eng, buf, `db.merge_target.insertOne({ _id: 1, runs: 0 })`)
	out = mustEval(t, eng, buf, `
		var c1 = db.stream_items.aggregate([
			{ $match: { _id: 1 } },
			{ $project: { _id: 1 } },
			{ $merge: { into: "merge_target", on: "_id", whenMatched: [{ $set: { runs: { $add: ["$runs", 1] } } }], whenNotMatched: "discard" } }
		]);
		[c1.count(), c1.toArray().length, db.merge_target.findOne({ _id: 1 }).runs]
	`)
	if !strings.Contains(out, "[ 0, 0, 1 ]") {
		t.Fatalf("expected count()->toArray() on $merge to run exactly once ([ 0, 0, 1 ]):\n%s", out)
	}
	out = mustEval(t, eng, buf, `
		var c2 = db.stream_items.aggregate([
			{ $match: { _id: 1 } },
			{ $project: { _id: 1 } },
			{ $merge: { into: "merge_target", on: "_id", whenMatched: [{ $set: { runs: { $add: ["$runs", 1] } } }], whenNotMatched: "discard" } }
		]);
		[c2.toArray().length, c2.count(), db.merge_target.findOne({ _id: 1 }).runs]
	`)
	if !strings.Contains(out, "[ 0, 0, 2 ]") {
		t.Fatalf("expected toArray()->count() on $merge to run exactly once ([ 0, 0, 2 ]):\n%s", out)
	}
}
