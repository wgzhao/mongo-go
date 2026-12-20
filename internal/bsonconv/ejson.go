package bsonconv

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// registerEJSON registers the mongosh-compatible EJSON.stringify(value, options)
// and EJSON.parse(text, options) helpers on the Goja runtime.
//
// Supported options:
//   - stringify: {relaxed?: boolean, canonical?: boolean}. Relaxed is the default;
//     canonical:true (or relaxed:false) selects canonical Extended JSON.
//   - parse: {relaxed?: boolean}. Relaxed input (the default) accepts both relaxed
//     and canonical Extended JSON; relaxed:false parses BSON type wrappers in
//     canonical form (plain JSON scalars/numbers remain accepted, while relaxed
//     BSON wrappers such as a string $date are rejected).
func registerEJSON(vm *goja.Runtime) {
	obj := vm.NewObject()
	_ = obj.Set("stringify", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Arguments[0]) {
			panic(vm.NewTypeError("EJSON.stringify: undefined is not a supported EJSON value"))
		}
		relaxed, canonical, explicitRelaxed, explicitCanonical, err := parseEJSONOutputOptions(vm, call)
		if err != nil {
			panic(vm.NewTypeError("EJSON.stringify: %v", err))
		}
		if explicitRelaxed && explicitCanonical && relaxed && canonical {
			panic(vm.NewTypeError("EJSON.stringify: options canonical and relaxed cannot both be true"))
		}
		if explicitCanonical && canonical {
			relaxed = false
		}
		if explicitRelaxed && !relaxed {
			canonical = true
		}

		if err := validateJSForEJSON(call.Arguments[0], make(map[*goja.Object]bool)); err != nil {
			panic(vm.NewTypeError("EJSON.stringify: %v", err))
		}
		raw, err := JSToBSON(vm, call.Arguments[0])
		if err != nil {
			if err == ErrCircularReference {
				panic(vm.NewTypeError("EJSON.stringify: circular reference detected"))
			}
			panic(vm.NewTypeError("EJSON.stringify: %v", err))
		}
		if err := validateEJSONValue(raw); err != nil {
			panic(vm.NewTypeError("EJSON.stringify: %v", err))
		}
		if !canonical {
			// Keep int64 (Long) values as $numberLong even in relaxed mode so
			// EJSON.parse round-trips Long without losing its BSON type. This is
			// valid relaxed Extended JSON and is documented in docs/mongosh-compat.md.
			raw = preserveLongForRelaxed(raw)
		}
		wrapped := bson.D{{Key: "v", Value: raw}}
		encoded, err := bson.MarshalExtJSON(wrapped, canonical, false)
		if err != nil {
			panic(vm.NewTypeError("EJSON.stringify: %v", err))
		}
		var outer struct {
			V json.RawMessage `json:"v"`
		}
		if err := json.Unmarshal(encoded, &outer); err != nil {
			panic(vm.NewTypeError("EJSON.stringify: %v", err))
		}
		return vm.ToValue(string(outer.V))
	})
	_ = obj.Set("parse", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Arguments[0]) || goja.IsNull(call.Arguments[0]) {
			panic(vm.NewTypeError("EJSON.parse: text must be a string"))
		}
		text, ok := call.Arguments[0].Export().(string)
		if !ok {
			panic(vm.NewTypeError("EJSON.parse: text must be a string"))
		}
		canonicalOnly, err := parseEJSONInputOptions(vm, call)
		if err != nil {
			panic(vm.NewTypeError("EJSON.parse: %v", err))
		}
		// Wrapping the input as a single document field lets the driver's
		// Extended JSON decoder handle top-level documents, arrays, and scalar
		// wrappers (such as {"$oid":...}) uniformly while preserving BSON types.
		wrapped := []byte(`{"v":` + text + `}`)
		var doc bson.D
		if err := bson.UnmarshalExtJSON(wrapped, canonicalOnly, &doc); err != nil {
			panic(vm.NewTypeError("EJSON.parse: invalid Extended JSON: %v", err))
		}
		if len(doc) != 1 || doc[0].Key != "v" {
			panic(vm.NewTypeError("EJSON.parse: invalid Extended JSON document"))
		}
		return BSONToJS(vm, doc[0].Value)
	})
	_ = vm.Set("EJSON", obj)
}

func parseEJSONOutputOptions(vm *goja.Runtime, call goja.FunctionCall) (relaxed, canonical, explicitRelaxed, explicitCanonical bool, err error) {
	relaxed = true
	if len(call.Arguments) < 2 || goja.IsUndefined(call.Arguments[1]) || goja.IsNull(call.Arguments[1]) {
		return relaxed, false, false, false, nil
	}
	opts, ok := call.Arguments[1].(*goja.Object)
	if !ok || opts.ClassName() == "Array" {
		return false, false, false, false, fmt.Errorf("options must be an object")
	}
	if v := opts.Get("relaxed"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		b, ok := v.Export().(bool)
		if !ok {
			return false, false, false, false, fmt.Errorf("option relaxed must be a boolean")
		}
		relaxed = b
		explicitRelaxed = true
	}
	if v := opts.Get("canonical"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		b, ok := v.Export().(bool)
		if !ok {
			return false, false, false, false, fmt.Errorf("option canonical must be a boolean")
		}
		canonical = b
		explicitCanonical = true
	}
	return relaxed, canonical, explicitRelaxed, explicitCanonical, nil
}

func parseEJSONInputOptions(vm *goja.Runtime, call goja.FunctionCall) (canonicalOnly bool, err error) {
	if len(call.Arguments) < 2 || goja.IsUndefined(call.Arguments[1]) || goja.IsNull(call.Arguments[1]) {
		return false, nil
	}
	opts, ok := call.Arguments[1].(*goja.Object)
	if !ok || opts.ClassName() == "Array" {
		return false, fmt.Errorf("options must be an object")
	}
	relaxed := true
	explicitRelaxed := false
	canonical := false
	explicitCanonical := false
	if v := opts.Get("relaxed"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		b, ok := v.Export().(bool)
		if !ok {
			return false, fmt.Errorf("option relaxed must be a boolean")
		}
		relaxed = b
		explicitRelaxed = true
	}
	if v := opts.Get("canonical"); v != nil && !goja.IsUndefined(v) && !goja.IsNull(v) {
		b, ok := v.Export().(bool)
		if !ok {
			return false, fmt.Errorf("option canonical must be a boolean")
		}
		canonical = b
		explicitCanonical = true
	}
	if explicitRelaxed && explicitCanonical && relaxed && canonical {
		return false, fmt.Errorf("options canonical and relaxed cannot both be true")
	}
	if explicitCanonical && canonical {
		return true, nil
	}
	if explicitRelaxed && !relaxed {
		return true, nil
	}
	return false, nil
}

func validateEJSONValue(v any) error {
	switch val := v.(type) {
	case nil, bool, string, int, int32, int64, float64,
		bson.ObjectID, bson.DateTime, bson.Decimal128, bson.Binary, bson.Timestamp,
		bson.Regex, bson.Null, bson.Undefined, bson.MinKey, bson.MaxKey,
		bson.JavaScript, bson.Symbol, bson.DBPointer, bson.CodeWithScope:
		return nil
	case bson.D:
		for _, e := range val {
			if err := validateEJSONValue(e.Value); err != nil {
				return fmt.Errorf("field %q: %w", e.Key, err)
			}
		}
		return nil
	case bson.A:
		for i, item := range val {
			if err := validateEJSONValue(item); err != nil {
				return fmt.Errorf("index %d: %w", i, err)
			}
		}
		return nil
	case bson.M:
		for k, item := range val {
			if err := validateEJSONValue(item); err != nil {
				return fmt.Errorf("field %q: %w", k, err)
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported type %T", val)
	}
}

func validateJSForEJSON(v goja.Value, visiting map[*goja.Object]bool) error {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil
	}
	if obj, ok := v.(*goja.Object); ok {
		if marker := obj.Get(bsonMarkerKey); marker != nil && !goja.IsUndefined(marker) {
			return nil
		}
		className := obj.ClassName()
		switch className {
		case "Function":
			return fmt.Errorf("unsupported type function")
		case "Date", "RegExp":
			return nil
		case "Array":
			if visiting[obj] {
				return fmt.Errorf("circular reference detected")
			}
			visiting[obj] = true
			defer delete(visiting, obj)
			length := int(obj.Get("length").ToInteger())
			for i := 0; i < length; i++ {
				if err := validateJSForEJSON(obj.Get(strconv.Itoa(i)), visiting); err != nil {
					return fmt.Errorf("index %d: %w", i, err)
				}
			}
			return nil
		default:
			if visiting[obj] {
				return fmt.Errorf("circular reference detected")
			}
			visiting[obj] = true
			defer delete(visiting, obj)
			for _, k := range obj.Keys() {
				if err := validateJSForEJSON(obj.Get(k), visiting); err != nil {
					return fmt.Errorf("field %q: %w", k, err)
				}
			}
			return nil
		}
	}
	if _, ok := v.(*goja.Symbol); ok {
		return fmt.Errorf("unsupported type symbol")
	}
	exported := v.Export()
	if exported == nil {
		return nil
	}
	rv := reflect.ValueOf(exported)
	switch rv.Kind() {
	case reflect.Bool, reflect.String,
		reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return nil
	case reflect.Func:
		return fmt.Errorf("unsupported type function")
	default:
		return fmt.Errorf("unsupported type %s", rv.Type())
	}
}

// preserveLongForRelaxed rewrites int64 values as {"$numberLong":"..."} BSON
// documents so relaxed serialization preserves the Long BSON type on round-trip.
func preserveLongForRelaxed(v any) any {
	switch val := v.(type) {
	case int64:
		return bson.D{{Key: "$numberLong", Value: strconv.FormatInt(val, 10)}}
	case bson.D:
		out := make(bson.D, len(val))
		for i, e := range val {
			out[i] = bson.E{Key: e.Key, Value: preserveLongForRelaxed(e.Value)}
		}
		return out
	case bson.A:
		out := make(bson.A, len(val))
		for i, item := range val {
			out[i] = preserveLongForRelaxed(item)
		}
		return out
	case bson.M:
		out := make(bson.M, len(val))
		for k, item := range val {
			out[k] = preserveLongForRelaxed(item)
		}
		return out
	default:
		return v
	}
}
