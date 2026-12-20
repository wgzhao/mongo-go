package bsonconv

import (
	"errors"
	"strings"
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

func TestInt64PrecisionRoundTrip(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	val, err := vm.RunString(`({
		max: NumberLong("9223372036854775807"),
		min: NumberLong("-9223372036854775808")
	})`)
	if err != nil {
		t.Fatalf("RunString failed: %v", err)
	}

	doc, err := JSToDoc(vm, val)
	if err != nil {
		t.Fatalf("JSToDoc failed: %v", err)
	}
	if got, ok := doc[0].Value.(int64); !ok || got != 9223372036854775807 {
		t.Fatalf("write max int64: got %T(%v)", doc[0].Value, doc[0].Value)
	}
	if got, ok := doc[1].Value.(int64); !ok || got != -9223372036854775808 {
		t.Fatalf("write min int64: got %T(%v)", doc[1].Value, doc[1].Value)
	}

	// Simulate reading back from MongoDB via BSONToJS
	_ = vm.Set("doc", BSONToJS(vm, doc))
	res, err := vm.RunString(`doc.max.toString() + "|" + doc.min.toString()`)
	if err != nil {
		t.Fatalf("read toString failed: %v", err)
	}
	want := "9223372036854775807|-9223372036854775808"
	if res.String() != want {
		t.Fatalf("int64 precision lost on read: got %q, want %q", res.String(), want)
	}
}

func TestObjectIdMethodsAndJSONStringify(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	res, err := vm.RunString(`(function() {
		var id = ObjectId("5fdcf5727ad1eb682a2402e2");
		return {
			str: id.toString(),
			cast: String(id),
			hex: id.toHexString(),
			validHex: ObjectId.isValid("5fdcf5727ad1eb682a2402e2"),
			validObj: ObjectId.isValid(id),
			invalid: ObjectId.isValid("not-an-oid"),
			json: JSON.stringify({ id: id })
		};
	})()`)
	if err != nil {
		t.Fatalf("RunString failed: %v", err)
	}
	obj := res.ToObject(vm)
	wantHex := "5fdcf5727ad1eb682a2402e2"
	if got := obj.Get("str").String(); got != wantHex {
		t.Fatalf("toString(): got %q, want %q", got, wantHex)
	}
	if got := obj.Get("cast").String(); got != wantHex {
		t.Fatalf("String(id): got %q, want %q", got, wantHex)
	}
	if got := obj.Get("hex").String(); got != wantHex {
		t.Fatalf("toHexString(): got %q, want %q", got, wantHex)
	}
	if !obj.Get("validHex").ToBoolean() || !obj.Get("validObj").ToBoolean() || obj.Get("invalid").ToBoolean() {
		t.Fatalf("ObjectId.isValid returned unexpected results")
	}
	wantJSON := `{"id":"5fdcf5727ad1eb682a2402e2"}`
	if got := obj.Get("json").String(); got != wantJSON {
		t.Fatalf("JSON.stringify leaked internals: got %q, want %q", got, wantJSON)
	}
}

func TestBSONToJSRegexSafety(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	// Normal regex with slash should construct a valid JS RegExp.
	val := BSONToJS(vm, bson.Regex{Pattern: "^foo/bar$", Options: "i"})
	_ = vm.Set("re", val)
	matched, err := vm.RunString(`re instanceof RegExp && re.test("FOO/BAR")`)
	if err != nil {
		t.Fatalf("RunString failed: %v", err)
	}
	if !matched.ToBoolean() {
		t.Fatalf("expected RegExp to match FOO/BAR")
	}

	// Malicious regex patterns/options must never execute JavaScript.
	payloads := []bson.Regex{
		{Pattern: `foo\/; (globalThis.pwned = true);//`, Options: "i"},
		{Pattern: "foo\n; globalThis.pwned = true; //", Options: ""},
		{Pattern: "foo", Options: "i; globalThis.pwned = true"},
		{Pattern: `\/; globalThis.pwned = 1; \/`, Options: "g"},
	}
	for _, p := range payloads {
		_ = BSONToJS(vm, p)
		pwned := vm.Get("pwned")
		if pwned != nil && !goja.IsUndefined(pwned) {
			t.Fatalf("JS code injection executed for regex %+v: pwned=%v", p, pwned)
		}
	}
}

func TestJSToBSONCycleDetection(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	// 1. Self-referencing object returns ErrCircularReference.
	vObj, err := vm.RunString(`(function(){ var a = { x: 1 }; a.self = a; return a; })()`)
	if err != nil {
		t.Fatalf("RunString self-ref object: %v", err)
	}
	if _, err := JSToBSON(vm, vObj); !errors.Is(err, ErrCircularReference) {
		t.Fatalf("expected ErrCircularReference for self-ref object, got %v", err)
	}
	if _, err := JSToDoc(vm, vObj); !errors.Is(err, ErrCircularReference) {
		t.Fatalf("expected ErrCircularReference from JSToDoc, got %v", err)
	}

	// 2. Self-referencing array returns ErrCircularReference.
	vArr, err := vm.RunString(`(function(){ var a = [1]; a.push(a); return a; })()`)
	if err != nil {
		t.Fatalf("RunString self-ref array: %v", err)
	}
	if _, err := JSToBSON(vm, vArr); !errors.Is(err, ErrCircularReference) {
		t.Fatalf("expected ErrCircularReference for self-ref array, got %v", err)
	}

	// 3. Mutual cycle returns ErrCircularReference.
	vMut, err := vm.RunString(`(function(){ var a = {}; var b = { a: a }; a.b = b; return a; })()`)
	if err != nil {
		t.Fatalf("RunString mutual cycle: %v", err)
	}
	if _, err := JSToBSON(vm, vMut); !errors.Is(err, ErrCircularReference) {
		t.Fatalf("expected ErrCircularReference for mutual cycle, got %v", err)
	}

	// 4. Shared non-circular DAG reference MUST succeed.
	vDAG, err := vm.RunString(`(function(){ var s = { k: 42 }; return { left: s, right: s, list: [s, s] }; })()`)
	if err != nil {
		t.Fatalf("RunString DAG: %v", err)
	}
	doc, err := JSToDoc(vm, vDAG)
	if err != nil {
		t.Fatalf("expected DAG to convert cleanly, got %v", err)
	}
	if len(doc) != 3 {
		t.Fatalf("expected 3 fields in DAG doc, got %d", len(doc))
	}

	// 5. ObjectId.isValid on circular object returns false without panicking.
	vValid, err := vm.RunString(`(function(){ var a = {}; a.self = a; return ObjectId.isValid(a); })()`)
	if err != nil {
		t.Fatalf("RunString ObjectId.isValid(circular): %v", err)
	}
	if vValid.ToBoolean() {
		t.Fatal("expected ObjectId.isValid(circular) == false")
	}
}

func TestJSToBSONRejectsFunctionValues(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	cases := []struct {
		name string
		expr string
	}{
		{"root_function", `(function() {})`},
		{"root_arrow", `() => 1`},
		{"object_field", `({ _id: function() {} })`},
		{"nested_field", `({ filter: { _id: () => 1 } })`},
		{"array_element", `[1, function() {}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			val, err := vm.RunString(tc.expr)
			if err != nil {
				t.Fatalf("RunString(%q): %v", tc.expr, err)
			}
			if _, err := JSToBSON(vm, val); err == nil || !strings.Contains(err.Error(), "function") {
				t.Fatalf("JSToBSON(%q) error = %v, want explicit function error", tc.expr, err)
			}
			if tc.name == "object_field" {
				doc, err := JSToDoc(vm, val)
				if err == nil || doc != nil || !strings.Contains(err.Error(), "function") {
					t.Fatalf("JSToDoc(%q) = (%v, %v), want function error without silent empty filter", tc.expr, doc, err)
				}
			}
		})
	}
}
