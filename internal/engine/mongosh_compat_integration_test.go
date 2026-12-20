//go:build integration

package engine

import (
	"strings"
	"testing"
)

func TestIntegrationMongoshCompatAPIs(t *testing.T) {
	_, eng, buf, dbName := setupIntegrationEngine(t)

	mustEval(t, eng, buf, `db.compat.insertOne({_id: ObjectId("507f1f77bcf86cd799439011"), name: "alpha"})`)

	out := mustEval(t, eng, buf, `var q = EJSON.parse('{"_id":{"$oid":"507f1f77bcf86cd799439011"}}'); var d = db.compat.findOne(q); print(d.name + "|" + ObjectId.isValid(d._id) + "|" + new ObjectId().toString().length)`)
	if !strings.Contains(out, "alpha|true|24") {
		t.Fatalf("EJSON.parse query condition result = %q", out)
	}

	out = mustEval(t, eng, buf, `print(db.getMongo().getDBNames().indexOf("`+dbName+`") >= 0)`)
	if strings.TrimSpace(out) != "true" {
		t.Fatalf("getDBNames should include current DB %q, got %q", dbName, out)
	}

	out = mustEval(t, eng, buf, `var h = db.getMongo(); var target = h.getDB("`+dbName+`"); use other_temp; print(target.compat.countDocuments({name: "alpha"}) + "|" + target.getName() + "|" + db.getName())`)
	if !strings.Contains(out, "1|"+dbName+"|other_temp") {
		t.Fatalf("getDB fixed DB behavior = %q", out)
	}
}
