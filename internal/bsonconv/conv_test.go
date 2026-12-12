package bsonconv

import (
	"testing"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestHelpersAndOrderPreservation(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	val, err := vm.RunString(`({
		_id: ObjectId("656565656565656565656565"),
		created: ISODate("2026-12-12T00:00:00Z"),
		count: NumberInt(42),
		big: NumberLong(9000000000),
		price: Decimal128("19.99"),
		pattern: /^foo/i
	})`)
	if err != nil {
		t.Fatalf("RunString failed: %v", err)
	}

	doc, err := JSToDoc(vm, val)
	if err != nil {
		t.Fatalf("JSToDoc failed: %v", err)
	}
	if len(doc) != 6 {
		t.Fatalf("expected 6 keys, got %d", len(doc))
	}
	wantKeys := []string{"_id", "created", "count", "big", "price", "pattern"}
	for i, k := range wantKeys {
		if doc[i].Key != k {
			t.Fatalf("key[%d]: want %s, got %s", i, k, doc[i].Key)
		}
	}
	if _, ok := doc[0].Value.(bson.ObjectID); !ok {
		t.Fatalf("expected bson.ObjectID, got %T", doc[0].Value)
	}
	if _, ok := doc[1].Value.(bson.DateTime); !ok {
		t.Fatalf("expected bson.DateTime, got %T", doc[1].Value)
	}
	if n, ok := doc[2].Value.(int32); !ok || n != 42 {
		t.Fatalf("expected int32(42), got %T(%v)", doc[2].Value, doc[2].Value)
	}
	if _, ok := doc[3].Value.(int64); !ok {
		t.Fatalf("expected int64, got %T", doc[3].Value)
	}
	if _, ok := doc[4].Value.(bson.Decimal128); !ok {
		t.Fatalf("expected bson.Decimal128, got %T", doc[4].Value)
	}
	if re, ok := doc[5].Value.(bson.Regex); !ok || re.Pattern != "^foo" || re.Options != "i" {
		t.Fatalf("unexpected regex: %#v", doc[5].Value)
	}
}
