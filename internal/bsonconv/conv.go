package bsonconv

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/dop251/goja"
	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/bsonutil"
)

// ErrCircularReference is returned when a JS object or array contains a reference cycle.
var ErrCircularReference = errors.New("circular reference detected in JS value")

// Custom BSON wrapper tags stored inside Goja JS objects so round-trip conversions
// preserve exact BSON types (ObjectId, ISODate, NumberInt, NumberLong, Decimal128, etc.).
const bsonMarkerKey = "__mongo_go_bson__"

const maxSafeJSInt = int64(9007199254740991)

// bsonBox wraps Go scalar values (such as int32 and int64) in a struct so Goja preserves
// their exact Go type instead of coercing them into JS number primitives.
type bsonBox struct {
	val any
}

// RegisterHelpers registers MongoDB Shell BSON helper constructors in the Goja runtime:
// ObjectId, ISODate, NumberInt, NumberLong, NumberDecimal / Decimal128, UUID, BinData, Timestamp,
// plus the EJSON stringify/parse compatibility helpers.
func RegisterHelpers(vm *goja.Runtime) {
	// ObjectId([hex]) supports both ObjectId(...) and new ObjectId(...), with
	// static ObjectId.isValid(val). The static validator follows bson semantics:
	// only 24-character hex strings and ObjectId instances are valid; all other
	// values return false without throwing.
	oidCtor := func(call goja.ConstructorCall) *goja.Object {
		var oid bson.ObjectID
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Arguments[0]) {
			oid = bson.NewObjectID()
		} else {
			hexStr := call.Arguments[0].String()
			var err error
			oid, err = bson.ObjectIDFromHex(hexStr)
			if err != nil {
				panic(vm.NewTypeError("invalid ObjectId hex %q: %v", hexStr, err))
			}
		}
		obj, _ := WrapBSON(vm, oid).(*goja.Object)
		return obj
	}
	oidFn := vm.ToValue(oidCtor).(*goja.Object)
	_ = oidFn.Set("isValid", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return vm.ToValue(false)
		}
		return vm.ToValue(isValidObjectIDValue(vm, call.Arguments[0]))
	})
	_ = vm.Set("ObjectId", oidFn)

	// ISODate([isoString])
	_ = vm.Set("ISODate", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Arguments[0]) {
			return WrapBSON(vm, bson.NewDateTimeFromTime(time.Now().UTC()))
		}
		s := call.Arguments[0].String()
		t, err := bsonutil.ParseISODate(s)
		if err != nil {
			panic(vm.NewTypeError("invalid ISODate %q: %v", s, err))
		}
		return WrapBSON(vm, bson.NewDateTimeFromTime(t))
	})

	// NumberInt(val)
	_ = vm.Set("NumberInt", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			return WrapBSON(vm, int32(0))
		}
		return WrapBSON(vm, int32(call.Arguments[0].ToInteger()))
	})

	// NumberLong(val) / Long(val)
	longFn := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 || goja.IsUndefined(call.Arguments[0]) {
			return WrapBSON(vm, int64(0))
		}
		arg := call.Arguments[0]
		if s, ok := arg.Export().(string); ok {
			n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
			if err != nil {
				panic(vm.NewTypeError("invalid NumberLong %q: %v", s, err))
			}
			return WrapBSON(vm, n)
		}
		return WrapBSON(vm, arg.ToInteger())
	}
	_ = vm.Set("NumberLong", longFn)
	_ = vm.Set("Long", longFn)

	// NumberDecimal(str) / Decimal128(str)
	decFn := func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			d, _ := bson.ParseDecimal128("0")
			return WrapBSON(vm, d)
		}
		d, err := bson.ParseDecimal128(call.Arguments[0].String())
		if err != nil {
			panic(vm.NewTypeError("invalid Decimal128: %v", err))
		}
		return WrapBSON(vm, d)
	}
	_ = vm.Set("NumberDecimal", decFn)
	_ = vm.Set("Decimal128", decFn)

	// UUID(hex-with-dashes)
	_ = vm.Set("UUID", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(vm.NewTypeError("UUID requires a 36-char hex string"))
		}
		clean := strings.ReplaceAll(call.Arguments[0].String(), "-", "")
		data, err := hex.DecodeString(clean)
		if err != nil || len(data) != 16 {
			panic(vm.NewTypeError("invalid UUID %q", call.Arguments[0].String()))
		}
		return WrapBSON(vm, bson.Binary{Subtype: 4, Data: data})
	})

	// BinData(subtype, base64String)
	_ = vm.Set("BinData", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) < 2 {
			panic(vm.NewTypeError("BinData requires (subtype, base64)"))
		}
		subtype := byte(call.Arguments[0].ToInteger())
		data, err := base64.StdEncoding.DecodeString(call.Arguments[1].String())
		if err != nil {
			panic(vm.NewTypeError("invalid base64 in BinData: %v", err))
		}
		return WrapBSON(vm, bson.Binary{Subtype: subtype, Data: data})
	})

	// Timestamp(t, i) or Timestamp({t, i})
	_ = vm.Set("Timestamp", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 1 {
			if obj, ok := call.Arguments[0].(*goja.Object); ok {
				tVal := obj.Get("t")
				iVal := obj.Get("i")
				return WrapBSON(vm, bson.Timestamp{
					T: uint32(tVal.ToInteger()),
					I: uint32(iVal.ToInteger()),
				})
			}
		}
		if len(call.Arguments) >= 2 {
			return WrapBSON(vm, bson.Timestamp{
				T: uint32(call.Arguments[0].ToInteger()),
				I: uint32(call.Arguments[1].ToInteger()),
			})
		}
		return WrapBSON(vm, bson.Timestamp{})
	})

	registerEJSON(vm)
}

// isValidObjectIDValue implements ObjectId.isValid(value) without panicking on
// arbitrary JS values (including getters or circular objects). Runtime.Try is
// used so a throwing getter in a plain object simply yields false without
// disturbing the VM stack.
func isValidObjectIDValue(vm *goja.Runtime, v goja.Value) bool {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return false
	}
	if obj, ok := v.(*goja.Object); ok {
		var marker goja.Value
		if ex := vm.Try(func() { marker = obj.Get(bsonMarkerKey) }); ex != nil {
			return false
		}
		if marker == nil || goja.IsUndefined(marker) {
			return false
		}
		box, ok := marker.Export().(bsonBox)
		if !ok {
			return false
		}
		_, ok = box.val.(bson.ObjectID)
		return ok
	}
	s, ok := v.Export().(string)
	if !ok {
		return false
	}
	if len(s) != 24 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	_, err := bson.ObjectIDFromHex(s)
	return err == nil
}

// WrapBSON wraps a native BSON scalar type into a Goja JS object with toString/valueOf/toJSON helpers.
func WrapBSON(vm *goja.Runtime, val any) goja.Value {
	obj := vm.NewObject()
	// Store marker as a non-enumerable property so JSON.stringify / Object.keys never leak it.
	_ = obj.DefineDataProperty(bsonMarkerKey, vm.ToValue(bsonBox{val: val}), goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_FALSE)

	switch v := val.(type) {
	case bson.ObjectID:
		hexStr := v.Hex()
		_ = obj.Set("str", hexStr)
		_ = obj.Set("toString", func() string { return hexStr })
		_ = obj.Set("toHexString", func() string { return hexStr })
		_ = obj.Set("valueOf", func() string { return hexStr })
		_ = obj.Set("toJSON", func() string { return hexStr })
		_ = obj.Set("getTimestamp", func() goja.Value { return WrapBSON(vm, bson.NewDateTimeFromTime(v.Timestamp())) })
	case bson.DateTime:
		iso := v.Time().UTC().Format(time.RFC3339Nano)
		_ = obj.Set("toString", func() string { return fmt.Sprintf("ISODate('%s')", iso) })
		_ = obj.Set("toISOString", func() string { return iso })
		_ = obj.Set("toJSON", func() string { return iso })
		_ = obj.Set("getTime", func() int64 { return int64(v) })
	case int32:
		_ = obj.Set("valueOf", func() int32 { return v })
		_ = obj.Set("toString", func() string { return strconv.FormatInt(int64(v), 10) })
		_ = obj.Set("toJSON", func() int32 { return v })
	case int64:
		s := strconv.FormatInt(v, 10)
		_ = obj.Set("valueOf", func() int64 { return v })
		_ = obj.Set("toNumber", func() float64 { return float64(v) })
		_ = obj.Set("toString", func() string { return s })
		_ = obj.Set("toJSON", func() any {
			if v > maxSafeJSInt || v < -maxSafeJSInt {
				return s
			}
			return v
		})
	case bson.Decimal128:
		s := v.String()
		_ = obj.Set("toString", func() string { return s })
		_ = obj.Set("toJSON", func() string { return s })
	case bson.Binary:
		b64 := base64.StdEncoding.EncodeToString(v.Data)
		_ = obj.Set("toString", func() string { return b64 })
		_ = obj.Set("toJSON", func() string { return b64 })
	case bson.Timestamp:
		_ = obj.Set("t", v.T)
		_ = obj.Set("i", v.I)
		_ = obj.Set("toString", func() string { return fmt.Sprintf("Timestamp({ t: %d, i: %d })", v.T, v.I) })
		_ = obj.Set("toJSON", func() map[string]uint32 { return map[string]uint32{"t": v.T, "i": v.I} })
	}
	return obj
}

// JSToBSON converts a Goja JS value into an ordered BSON-compatible Go value (bson.D, bson.A, etc.).
// It returns ErrCircularReference if an object or array contains a reference cycle.
func JSToBSON(vm *goja.Runtime, v goja.Value) (any, error) {
	return jsToBSON(vm, v, make(map[*goja.Object]bool))
}

func jsToBSON(vm *goja.Runtime, v goja.Value, visiting map[*goja.Object]bool) (any, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, nil
	}
	if _, ok := goja.AssertFunction(v); ok {
		return nil, fmt.Errorf("unsupported type function: cannot convert function value to BSON")
	}

	if obj, ok := v.(*goja.Object); ok {
		// Check wrapped BSON marker first.
		if marker := obj.Get(bsonMarkerKey); marker != nil && !goja.IsUndefined(marker) {
			exported := marker.Export()
			if box, ok := exported.(bsonBox); ok {
				return box.val, nil
			}
			return exported, nil
		}

		className := obj.ClassName()
		switch className {
		case "Date":
			if t, ok := obj.Export().(time.Time); ok {
				return bson.NewDateTimeFromTime(t), nil
			}
		case "RegExp":
			pattern := ""
			flags := ""
			if p := obj.Get("source"); p != nil && !goja.IsUndefined(p) {
				pattern = p.String()
			}
			if fl := obj.Get("flags"); fl != nil && !goja.IsUndefined(fl) {
				flags = fl.String()
			}
			return bson.Regex{Pattern: pattern, Options: flags}, nil
		}

		if visiting[obj] {
			return nil, ErrCircularReference
		}
		visiting[obj] = true
		defer delete(visiting, obj)

		if className == "Array" {
			length := int(obj.Get("length").ToInteger())
			arr := make(bson.A, 0, length)
			for i := 0; i < length; i++ {
				elem, err := jsToBSON(vm, obj.Get(strconv.Itoa(i)), visiting)
				if err != nil {
					return nil, err
				}
				arr = append(arr, elem)
			}
			return arr, nil
		}

		// Preserve key insertion order as bson.D (critical for MongoDB commands & sort specs).
		keys := obj.Keys()
		doc := make(bson.D, 0, len(keys))
		for _, k := range keys {
			val := obj.Get(k)
			if goja.IsUndefined(val) {
				continue
			}
			converted, err := jsToBSON(vm, val, visiting)
			if err != nil {
				return nil, err
			}
			doc = append(doc, bson.E{Key: k, Value: converted})
		}
		return doc, nil
	}

	exported := v.Export()
	switch n := exported.(type) {
	case int64:
		if n >= math.MinInt32 && n <= math.MaxInt32 {
			return int32(n), nil
		}
		return n, nil
	default:
		return exported, nil
	}
}

// JSToDoc converts a Goja JS value into a bson.D document, defaulting to empty bson.D{} if nil/undefined.
func JSToDoc(vm *goja.Runtime, v goja.Value) (bson.D, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return bson.D{}, nil
	}
	res, err := JSToBSON(vm, v)
	if err != nil {
		return nil, err
	}
	doc, ok := res.(bson.D)
	if !ok {
		return nil, fmt.Errorf("expected document object, got %T", res)
	}
	return doc, nil
}

// BSONToJS converts a BSON/Go value into a Goja JS value so scripts can inspect and manipulate results.
func BSONToJS(vm *goja.Runtime, v any) goja.Value {
	if v == nil {
		return goja.Null()
	}
	switch val := v.(type) {
	case bson.ObjectID, bson.DateTime, bson.Decimal128, bson.Binary, bson.Timestamp, int64:
		return WrapBSON(vm, val)
	case bson.Regex:
		if ctor := vm.Get("RegExp"); ctor != nil && !goja.IsUndefined(ctor) {
			if re, err := vm.New(ctor, vm.ToValue(val.Pattern), vm.ToValue(val.Options)); err == nil {
				return re
			}
		}
		return vm.ToValue(val.Pattern)
	case bson.D:
		obj := vm.NewObject()
		for _, e := range val {
			_ = obj.Set(e.Key, BSONToJS(vm, e.Value))
		}
		return obj
	case bson.M:
		obj := vm.NewObject()
		for k, mv := range val {
			_ = obj.Set(k, BSONToJS(vm, mv))
		}
		return obj
	case bson.A:
		arr := make([]any, len(val))
		for i, item := range val {
			arr[i] = BSONToJS(vm, item)
		}
		return vm.ToValue(arr)
	case []bson.D:
		arr := make([]any, len(val))
		for i, item := range val {
			arr[i] = BSONToJS(vm, item)
		}
		return vm.ToValue(arr)
	case []any:
		arr := make([]any, len(val))
		for i, item := range val {
			arr[i] = BSONToJS(vm, item)
		}
		return vm.ToValue(arr)
	default:
		return vm.ToValue(val)
	}
}
