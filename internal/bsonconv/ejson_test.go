package bsonconv

import (
	"strings"
	"testing"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func TestObjectIdIsValidMatrixAndConstructors(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	val, err := vm.RunString(`(function() {
		var good1 = "507f1f77bcf86cd799439011";
		var good2 = "507F1F77BCF86CD799439011";
		var bad23 = good1.slice(0, 23);
		var bad25 = good1 + "0";
		var badHex = "507f1f77bcf86cd79943901z";
		var throwing = { get __mongo_go_bson__() { throw new Error("boom"); } };
		var oid = ObjectId(good1);
		var oidNew = new ObjectId(good2);
		return {
			valid: [
				ObjectId.isValid(good1),
				ObjectId.isValid(good2),
				ObjectId.isValid(oid),
				ObjectId.isValid(oidNew)
			],
			invalid: [
				ObjectId.isValid(bad23),
				ObjectId.isValid(bad25),
				ObjectId.isValid(badHex),
				ObjectId.isValid(null),
				ObjectId.isValid(undefined),
				ObjectId.isValid(),
				ObjectId.isValid(123),
				ObjectId.isValid({}),
				ObjectId.isValid([]),
				ObjectId.isValid(true),
				ObjectId.isValid(throwing)
			],
			ctor: oid.toString() + "|" + oidNew.toString() + "|" + new ObjectId().toString().length
		};
	})()`)
	if err != nil {
		t.Fatalf("RunString failed: %v", err)
	}
	obj := val.ToObject(vm)
	valid := obj.Get("valid").Export().([]any)
	for i, item := range valid {
		if item != true {
			t.Fatalf("valid[%d] = %#v, want true", i, item)
		}
	}
	invalid := obj.Get("invalid").Export().([]any)
	for i, item := range invalid {
		if item != false {
			t.Fatalf("invalid[%d] = %#v, want false", i, item)
		}
	}
	if got := obj.Get("ctor").String(); got != "507f1f77bcf86cd799439011|507f1f77bcf86cd799439011|24" {
		t.Fatalf("constructor result = %q", got)
	}
}

func TestEJSONStringifyParseRoundTripAndOptions(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	val, err := vm.RunString(`(function() {
		var doc = {
			_id: ObjectId("507f1f77bcf86cd799439011"),
			at: ISODate("2024-01-02T03:04:05.678Z"),
			amount: Decimal128("19.99"),
			big: NumberLong("9007199254740993"),
			n: NumberInt(7),
			ratio: 1.5,
			pattern: /^foo/i,
			ts: Timestamp(1, 2),
			bin: BinData(0, "AQID")
		};
		var relaxed = EJSON.stringify(doc);
		var canonical = EJSON.stringify(doc, { canonical: true });
		var parsed = EJSON.parse(relaxed);
		return {
			relaxed: relaxed,
			canonical: canonical,
			canonical2: EJSON.stringify(doc, { relaxed: false }),
			parsed: parsed._id.toString() + "|" + parsed.big.toString() + "|" + parsed.amount.toString() + "|" + parsed.at.toISOString() + "|" + parsed.n.toString() + "|" + parsed.pattern.test("FOO") + "|" + parsed.ts.t + ":" + parsed.ts.i + "|" + parsed.bin.toString(),
			canonicalParsed: EJSON.parse(canonical, { relaxed: false }).big.toString(),
			topScalar: EJSON.stringify(EJSON.parse('{"$oid":"507f1f77bcf86cd799439011"}')),
			longRoot: EJSON.stringify(NumberLong("123")) + "|" + EJSON.parse(EJSON.stringify(NumberLong("123"))).toString(),
			plainObject: EJSON.stringify({ a: 1, b: "x" }),
			parsedPlain: EJSON.parse('{"a":1,"b":"x"}').a + EJSON.parse('{"a":1,"b":"x"}').b
		};
	})()`)
	if err != nil {
		t.Fatalf("RunString failed: %v", err)
	}
	obj := val.ToObject(vm)
	relaxed := obj.Get("relaxed").String()
	for _, want := range []string{
		`"_id":{"$oid":"507f1f77bcf86cd799439011"}`,
		`"at":{"$date":"2024-01-02T03:04:05.678Z"}`,
		`"amount":{"$numberDecimal":"19.99"}`,
		`"big":{"$numberLong":"9007199254740993"}`,
		`"n":7`,
		`"ratio":1.5`,
		`"pattern":{"$regularExpression":{"pattern":"^foo","options":"i"}}`,
		`"ts":{"$timestamp":{"t":1,"i":2}}`,
		`"bin":{"$binary":{"base64":"AQID","subType":"00"}}`,
	} {
		if !strings.Contains(relaxed, want) {
			t.Fatalf("relaxed EJSON missing %s:\n%s", want, relaxed)
		}
	}
	canonical := obj.Get("canonical").String()
	for _, want := range []string{
		`"_id":{"$oid":"507f1f77bcf86cd799439011"}`,
		`"at":{"$date":{"$numberLong":"1704164645678"}}`,
		`"big":{"$numberLong":"9007199254740993"}`,
		`"n":{"$numberInt":"7"}`,
		`"ratio":{"$numberDouble":"1.5"}`,
	} {
		if !strings.Contains(canonical, want) {
			t.Fatalf("canonical EJSON missing %s:\n%s", want, canonical)
		}
	}
	if got := obj.Get("canonical2").String(); got != canonical {
		t.Fatalf("canonical vs relaxed:false differ:\n%s\n---\n%s", got, canonical)
	}
	wantParsed := "507f1f77bcf86cd799439011|9007199254740993|19.99|2024-01-02T03:04:05.678Z|7|true|1:2|AQID"
	if got := obj.Get("parsed").String(); got != wantParsed {
		t.Fatalf("round-trip parsed = %q, want %q", got, wantParsed)
	}
	if got := obj.Get("canonicalParsed").String(); got != "9007199254740993" {
		t.Fatalf("canonical round-trip Long = %q", got)
	}
	if got := obj.Get("topScalar").String(); got != `{"$oid":"507f1f77bcf86cd799439011"}` {
		t.Fatalf("top-level ObjectId round-trip = %q", got)
	}
	if got := obj.Get("longRoot").String(); got != `{"$numberLong":"123"}|123` {
		t.Fatalf("top-level Long round-trip = %q", got)
	}
	if got := obj.Get("plainObject").String(); got != `{"a":1,"b":"x"}` {
		t.Fatalf("plain object stringify = %q", got)
	}
	if got := obj.Get("parsedPlain").String(); got != "1x" {
		t.Fatalf("plain parse = %q", got)
	}
}

func TestEJSONLargeJSIntegerBecomesLong(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	val, err := vm.RunString(`(function() {
		var v = 2147483648;
		var relaxed = EJSON.stringify({ v: v });
		var parsed = EJSON.parse(relaxed);
		return {
			relaxed: relaxed,
			canonical: EJSON.stringify({ v: v }, { canonical: true }),
			type: typeof parsed.v,
			str: parsed.v.toString(),
			num: parsed.v.toNumber()
		};
	})()`)
	if err != nil {
		t.Fatalf("RunString failed: %v", err)
	}
	obj := val.ToObject(vm)
	if got := obj.Get("relaxed").String(); got != `{"v":{"$numberLong":"2147483648"}}` {
		t.Fatalf("relaxed large JS integer = %q", got)
	}
	if got := obj.Get("canonical").String(); got != `{"v":{"$numberLong":"2147483648"}}` {
		t.Fatalf("canonical large JS integer = %q", got)
	}
	if got := obj.Get("type").String(); got != "object" {
		t.Fatalf("parsed large integer type = %q, want object (Long wrapper)", got)
	}
	if got := obj.Get("str").String(); got != "2147483648" {
		t.Fatalf("parsed long toString = %q", got)
	}
	if got := obj.Get("num").ToFloat(); got != 2147483648 {
		t.Fatalf("parsed long toNumber = %v", got)
	}
}

func TestEJSONParseOptionsAndQueryUsableTypes(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	// Default parse accepts both relaxed and canonical forms.
	if _, err := vm.RunString(`EJSON.parse('{"at":{"$date":"2024-01-02T03:04:05.678Z"}}')`); err != nil {
		t.Fatalf("default relaxed parse failed: %v", err)
	}
	if _, err := vm.RunString(`EJSON.parse('{"at":{"$date":{"$numberLong":"1704164645678"}}}')`); err != nil {
		t.Fatalf("default canonical parse failed: %v", err)
	}
	// explicit relaxed:true also accepts both relaxed and canonical input.
	if _, err := vm.RunString(`EJSON.parse('{"at":{"$date":{"$numberLong":"1704164645678"}}}', {relaxed:true})`); err != nil {
		t.Fatalf("relaxed:true canonical parse failed: %v", err)
	}
	// relaxed:false and canonical:true both reject relaxed BSON wrappers.
	for _, opts := range []string{`{relaxed:false}`, `{canonical:true}`} {
		if _, err := vm.RunString(`EJSON.parse('{"at":{"$date":"2024-01-02T03:04:05.678Z"}}', ` + opts + `)`); err == nil {
			t.Fatalf("expected relaxed date to be rejected with %s", opts)
		} else if !strings.Contains(err.Error(), "EJSON.parse") {
			t.Fatalf("unexpected %s error: %v", opts, err)
		}
	}
	// Canonical mode still accepts plain JSON scalars/numbers and documents;
	// only relaxed BSON wrappers are rejected.
	plain, err := vm.RunString(`EJSON.parse('{"a":1,"b":"x","ok":true}', {relaxed:false})`)
	if err != nil {
		t.Fatalf("canonical parse of plain JSON object failed: %v", err)
	}
	_ = vm.Set("plainCanonical", plain)
	outPlain, err := vm.RunString(`plainCanonical.a + plainCanonical.b + plainCanonical.ok`)
	if err != nil || outPlain.String() != "1xtrue" {
		t.Fatalf("plain canonical parse result = %v (err %v)", outPlain, err)
	}
	scalar, err := vm.RunString(`EJSON.parse('42', {relaxed:false})`)
	if err != nil || scalar.ToInteger() != 42 {
		t.Fatalf("canonical parse of plain scalar = %v (err %v)", scalar, err)
	}
	for _, opts := range []string{`{relaxed:false}`, `{canonical:true}`} {
		val, err := vm.RunString(`EJSON.parse('{"at":{"$date":{"$numberLong":"1704164645678"}}}', ` + opts + `)`)
		if err != nil {
			t.Fatalf("canonical parse with %s failed: %v", opts, err)
		}
		_ = vm.Set("canonicalDoc", val)
		out, err := vm.RunString(`canonicalDoc.at.toISOString()`)
		if err != nil || out.String() != "2024-01-02T03:04:05.678Z" {
			t.Fatalf("canonical date parsed with %s as %v (err %v)", opts, out, err)
		}
	}

	// Parsed EJSON must convert back to exact BSON types for use as query conditions.
	parsed, err := vm.RunString(`EJSON.parse('{"_id":{"$oid":"507f1f77bcf86cd799439011"},"at":{"$date":"2024-01-02T03:04:05.678Z"},"amount":{"$numberDecimal":"19.99"},"big":{"$numberLong":"9007199254740993"},"nested":{"x":{"$oid":"507f1f77bcf86cd799439012"}}}')`)
	if err != nil {
		t.Fatalf("parse query doc failed: %v", err)
	}
	doc, err := JSToDoc(vm, parsed)
	if err != nil {
		t.Fatalf("JSToDoc parsed failed: %v", err)
	}
	fields := map[string]any{}
	for _, e := range doc {
		fields[e.Key] = e.Value
	}
	if _, ok := fields["_id"].(bson.ObjectID); !ok {
		t.Fatalf("_id type = %T, want bson.ObjectID", fields["_id"])
	}
	if _, ok := fields["at"].(bson.DateTime); !ok {
		t.Fatalf("at type = %T, want bson.DateTime", fields["at"])
	}
	if _, ok := fields["amount"].(bson.Decimal128); !ok {
		t.Fatalf("amount type = %T, want bson.Decimal128", fields["amount"])
	}
	if v, ok := fields["big"].(int64); !ok || v != 9007199254740993 {
		t.Fatalf("big = %T(%v), want int64", fields["big"], fields["big"])
	}
	nested, ok := fields["nested"].(bson.D)
	if !ok || len(nested) != 1 {
		t.Fatalf("nested = %#v, want bson.D", fields["nested"])
	}
	if _, ok := nested[0].Value.(bson.ObjectID); !ok {
		t.Fatalf("nested.x type = %T, want bson.ObjectID", nested[0].Value)
	}
}

func TestEJSONUnsupportedTypesAndInvalidArguments(t *testing.T) {
	vm := goja.New()
	RegisterHelpers(vm)

	cases := []struct {
		name string
		expr string
		want string
	}{
		{"function_property", `EJSON.stringify({ f: function(){} })`, "unsupported type function"},
		{"function_root", `EJSON.stringify(function(){})`, "unsupported type function"},
		{"symbol_root", `EJSON.stringify(Symbol("x"))`, "unsupported type symbol"},
		{"symbol_property", `EJSON.stringify({ s: Symbol("x") })`, "unsupported type symbol"},
		{"bigint_root", `EJSON.stringify(1n)`, "unsupported type"},
		{"undefined_root", `EJSON.stringify(undefined)`, "not a supported EJSON value"},
		{"missing_arg", `EJSON.stringify()`, "not a supported EJSON value"},
		{"circular", `(function(){ var a = {}; a.self = a; return EJSON.stringify(a); })()`, "circular reference"},
		{"option_conflict", `EJSON.stringify({}, { relaxed: true, canonical: true })`, "cannot both be true"},
		{"option_type", `EJSON.stringify({}, { relaxed: "yes" })`, "option relaxed must be a boolean"},
		{"options_not_object", `EJSON.stringify({}, 1)`, "options must be an object"},
		{"invalid_json", `EJSON.parse("not json")`, "invalid Extended JSON"},
		{"non_string", `EJSON.parse(123)`, "text must be a string"},
		{"parse_option_type", `EJSON.parse("{}", { relaxed: 1 })`, "option relaxed must be a boolean"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := vm.RunString(tc.expr)
			if err == nil {
				t.Fatalf("Eval(%q) expected error", tc.expr)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Eval(%q) error = %q, want substring %q", tc.expr, err, tc.want)
			}
		})
	}
}
