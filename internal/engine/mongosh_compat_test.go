package engine

import (
	"strings"
	"testing"
)

func TestGetMongoConnectionHandle(t *testing.T) {
	eng, out, errOut := newInspectTestEngine(t)

	_, err := eng.Eval(`var m = db.getMongo(); var shop = m.getDB("shop"); var before = shop.getName(); use other; print("HANDLE=" + before + "|" + shop.getName() + "|" + db.getName() + "|" + typeof shop.users.find + "|" + typeof m.getDBNames + "|" + (db.getMongo() === m));`)
	if err != nil {
		t.Fatalf("getMongo handle eval failed: %v", err)
	}
	if got := out.String(); !strings.Contains(got, "HANDLE=shop|shop|other|function|function|true") {
		t.Fatalf("getMongo handle output = %q, stderr=%q", got, errOut.String())
	}

	// getDB returns the same DB object behavior as db: query methods route through
	// the collection engine (offline this reports the clear --nodb connection error).
	_, err = eng.Eval(`db.getMongo().getDB("shop").users.find({})`)
	if err == nil || !strings.Contains(err.Error(), "not connected to a MongoDB server (--nodb mode)") {
		t.Fatalf("getDB find error = %v, want clear --nodb connection error", err)
	}
	if out.Len() != 0 {
		out.Reset()
	}

	// getDBNames is a real method and reports a clear connection error offline.
	_, err = eng.Eval(`db.getMongo().getDBNames()`)
	if err == nil || !strings.Contains(err.Error(), "not connected to a MongoDB server (--nodb mode)") {
		t.Fatalf("getDBNames error = %v", err)
	}
	if strings.Contains(err.Error(), "undefined") || strings.Contains(err.Error(), "github.com/") {
		t.Fatalf("getDBNames error is not clean: %q", err.Error())
	}
}

func TestGetMongoInvalidAndUnimplementedMethods(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)

	cases := []struct {
		name string
		expr string
		want []string
	}{
		{
			name: "getDB_missing_arg",
			expr: `db.getMongo().getDB()`,
			want: []string{"Mongo.getDB requires a database name"},
		},
		{
			name: "getDB_non_string",
			expr: `db.getMongo().getDB(123)`,
			want: []string{"Mongo.getDB requires a string database name"},
		},
		{
			name: "getDB_empty",
			expr: `db.getMongo().getDB("")`,
			want: []string{"Mongo.getDB requires a non-empty database name"},
		},
		{
			name: "known_unimplemented_setReadPref",
			expr: `db.getMongo().setReadPref("secondary")`,
			want: []string{"Mongo.setReadPref is not supported yet", "暂不支持", "docs/mongosh-compat.md", "read preference"},
		},
		{
			name: "unknown_unimplemented",
			expr: `db.getMongo().frobnicate()`,
			want: []string{"Mongo.frobnicate is not supported yet", "暂不支持", "docs/mongosh-compat.md", "getDB(name)", "getDBNames()"},
		},
		{
			name: "unimplemented_watch",
			expr: `db.getMongo().watch()`,
			want: []string{"Mongo.watch is not supported yet", "docs/mongosh-compat.md", "change streams"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out.Reset()
			_, err := eng.Eval(tc.expr)
			if err == nil {
				t.Fatalf("Eval(%q) expected error", tc.expr)
			}
			msg := err.Error()
			for _, want := range tc.want {
				if !strings.Contains(msg, want) {
					t.Fatalf("Eval(%q) error = %q, want substring %q", tc.expr, msg, want)
				}
			}
			for _, bad := range []string{"ReferenceError", "undefined", "GoError", " at <eval>:", "github.com/"} {
				if strings.Contains(msg, bad) {
					t.Fatalf("Eval(%q) error leaked %q: %q", tc.expr, bad, msg)
				}
			}
			if out.Len() != 0 {
				t.Fatalf("stdout should stay empty on error, got %q", out.String())
			}
		})
	}
}

func TestUnsupportedMongoshFeatureHints(t *testing.T) {
	cases := []struct {
		name string
		expr string
		want string
	}{
		{"sh_addShard", `sh.addShard("rs0/host:27017")`, "sharding administration is not available"},
		{"sh_shardCollection", `sh.shardCollection("shop.users", {_id: 1})`, "sharding administration is not available"},
		{"rs_initiate", `rs.initiate()`, "replica set administration is not available"},
		{"rs_reconfig", `rs.reconfig({})`, "replica set administration is not available"},
		{"connect_global", `connect("mongodb://localhost:27017")`, "interactive connect() is not available"},
		{"startSession_global", `startSession()`, "sessions and transactions are not available"},
		{"Mongo_ctor", `new Mongo("mongodb://localhost")`, "Mongo constructor is not available"},
		{"GridFSBucket_global", `GridFSBucket()`, "GridFS is not available"},
		{"require_node", `require("fs")`, "Node.js require() is not available"},
		{"process_node", `process.exit(0)`, "Node.js process object is not available"},
		{"setTimeout_node", `setTimeout(function(){}, 10)`, "Node.js timers are not available"},
		{"printjsononeline", `printjsononeline({a:1})`, "use print(EJSON.stringify(value))"},
		{"Int32_helper", `Int32(1)`, "use NumberInt(n)"},
		{"DBRef_helper", `DBRef("a", ObjectId())`, "DBRef is not available"},
		{"watch_method", `db.users.watch()`, "change streams are not available"},
		{"mongo_startSession", `db.getMongo().startSession()`, "sessions and transactions are not available"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, out, errOut := newInspectTestEngine(t)
			_, err := eng.Eval(tc.expr)
			if err == nil {
				t.Fatalf("Eval(%q) expected unsupported-feature error", tc.expr)
			}
			msg := err.Error()
			for _, want := range []string{tc.want, "not supported yet", "暂不支持", "docs/mongosh-compat.md"} {
				if !strings.Contains(msg, want) {
					t.Fatalf("Eval(%q) error = %q, want substring %q", tc.expr, msg, want)
				}
			}
			for _, bad := range []string{"ReferenceError", "GoError", " at <eval>:", "github.com/", "is not defined"} {
				if strings.Contains(msg, bad) {
					t.Fatalf("Eval(%q) error is not actionable (%q): %q", tc.expr, bad, msg)
				}
			}
			if out.Len() != 0 {
				t.Fatalf("stdout should be empty, got %q", out.String())
			}
			if errOut.Len() != 0 {
				t.Fatalf("engine Eval should return the error for the caller to print on stderr, got %q", errOut.String())
			}
		})
	}
}

func TestEngineEJSONObjectIdGetMongoOffline(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	_, err := eng.Eval(`(function() {
		var id = new ObjectId("507F1F77BCF86CD799439011");
		var doc = EJSON.parse(EJSON.stringify({ _id: id, big: NumberLong("9007199254740993"), dec: Decimal128("1.25") }));
		print("CHECK=" + ObjectId.isValid(id) + "|" + ObjectId.isValid("bad") + "|" + doc._id.toString() + "|" + doc.big.toString() + "|" + doc.dec.toString() + "|" + db.getMongo().getDB("shop").getName());
	})()`)
	if err != nil {
		t.Fatalf("offline compat eval failed: %v", err)
	}
	want := "CHECK=true|false|507f1f77bcf86cd799439011|9007199254740993|1.25|shop"
	if got := strings.TrimSpace(out.String()); got != want {
		t.Fatalf("offline compat output = %q, want %q", got, want)
	}
}
func TestReceiverScopedUnsupportedMethodHints(t *testing.T) {
	t.Run("rs_generic_methods_keep_replica_set_hint", func(t *testing.T) {
		for _, expr := range []string{`rs.add("host:27017")`, `rs.remove("host:27017")`, `rs.initiate()`} {
			eng, _, _ := newInspectTestEngine(t)
			_, err := eng.Eval(expr)
			if err == nil {
				t.Fatalf("Eval(%q) expected unsupported error", expr)
			}
			msg := err.Error()
			for _, want := range []string{"not supported yet", "暂不支持", "replica set administration is not available", "docs/mongosh-compat.md"} {
				if !strings.Contains(msg, want) {
					t.Fatalf("Eval(%q) error = %q, want substring %q", expr, msg, want)
				}
			}
		}
	})

	t.Run("generic_add_remove_other_receivers_not_misreported", func(t *testing.T) {
		cases := []struct {
			name      string
			expr      string
			wantAny   []string
			forbidAny []string
		}{
			{
				name:      "collection_add",
				expr:      `db.users.add()`,
				wantAny:   []string{"Available collection methods:"},
				forbidAny: []string{"replica set administration", "docs/mongosh-compat.md"},
			},
			{
				name:      "db_add",
				expr:      `db.add()`,
				wantAny:   []string{"Available db methods:"},
				forbidAny: []string{"replica set administration"},
			},
			{
				name:      "cursor_add",
				expr:      `db.users.find().add()`,
				wantAny:   []string{"Available cursor methods:"},
				forbidAny: []string{"replica set administration"},
			},
			{
				name:      "cursor_remove",
				expr:      `db.users.find().remove()`,
				wantAny:   []string{"Available cursor methods:"},
				forbidAny: []string{"replica set administration"},
			},
			{
				name:      "mongo_add",
				expr:      `db.getMongo().add()`,
				wantAny:   []string{"Mongo.add is not supported yet", "getDB(name)"},
				forbidAny: []string{"replica set administration"},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				eng, _, _ := newInspectTestEngine(t)
				_, err := eng.Eval(tc.expr)
				if err == nil {
					t.Fatalf("Eval(%q) expected error", tc.expr)
				}
				msg := err.Error()
				matchedWant := false
				for _, want := range tc.wantAny {
					if strings.Contains(msg, want) {
						matchedWant = true
						break
					}
				}
				if !matchedWant {
					t.Fatalf("Eval(%q) error = %q, want one of %v", tc.expr, msg, tc.wantAny)
				}
				for _, bad := range tc.forbidAny {
					if strings.Contains(msg, bad) {
						t.Fatalf("Eval(%q) error = %q, must not contain %q", tc.expr, msg, bad)
					}
				}
			})
		}
	})
}
