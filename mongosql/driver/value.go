package driver

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// bsonToDriverValue converts a BSON/Go field value into a database/sql/driver.Value.
//
// Allowed driver.Value types are: int64, float64, bool, []byte, string, time.Time, nil.
func bsonToDriverValue(v any) (driver.Value, error) {
	if v == nil {
		return nil, nil
	}
	switch x := v.(type) {
	case bson.Null, bson.Undefined:
		return nil, nil
	case string:
		return x, nil
	case bool:
		return x, nil
	case int64:
		return x, nil
	case int:
		return int64(x), nil
	case int8:
		return int64(x), nil
	case int16:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case uint:
		if uint64(x) <= math.MaxInt64 {
			return int64(x), nil
		}
		return strconv.FormatUint(uint64(x), 10), nil
	case uint8:
		return int64(x), nil
	case uint16:
		return int64(x), nil
	case uint32:
		return int64(x), nil
	case uint64:
		if x <= math.MaxInt64 {
			return int64(x), nil
		}
		return strconv.FormatUint(x, 10), nil
	case float64:
		return x, nil
	case float32:
		return float64(x), nil
	case time.Time:
		return x.UTC(), nil
	case bson.DateTime:
		return x.Time().UTC(), nil
	case bson.ObjectID:
		return x.Hex(), nil
	case bson.Decimal128:
		return x.String(), nil
	case bson.Binary:
		cp := make([]byte, len(x.Data))
		copy(cp, x.Data)
		return cp, nil
	case []byte:
		cp := make([]byte, len(x))
		copy(cp, x)
		return cp, nil
	case bson.Regex:
		return fmt.Sprintf("/%s/%s", x.Pattern, x.Options), nil
	case bson.Timestamp:
		return fmt.Sprintf("Timestamp(%d, %d)", x.T, x.I), nil
	case bson.D:
		return marshalExtJSONDoc(x)
	case bson.M:
		return marshalExtJSONDoc(x)
	case bson.A:
		return marshalExtJSONArray(x)
	case []any:
		return marshalExtJSONArray(bson.A(x))
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprintf("%v", x), nil
		}
		return string(b), nil
	}
}

func marshalExtJSONDoc(doc any) (string, error) {
	b, err := bson.MarshalExtJSON(doc, false, false)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func marshalExtJSONArray(arr bson.A) (string, error) {
	// Wrap in a single-field document so bson.MarshalExtJSON handles nested
	// BSON types (ObjectID, DateTime, Decimal128, etc.) consistently.
	b, err := bson.MarshalExtJSON(bson.D{{Key: "v", Value: arr}}, false, false)
	if err != nil {
		return "", err
	}
	s := string(b)
	const prefix = `{"v":`
	if strings.HasPrefix(s, prefix) && strings.HasSuffix(s, "}") {
		return s[len(prefix) : len(s)-1], nil
	}
	return s, nil
}

// lookupDocValue retrieves a top-level or dotted field path from a bson.D.
// Exact top-level key matches take precedence over dotted path traversal.
func lookupDocValue(doc bson.D, col string) (any, bool) {
	for _, elem := range doc {
		if elem.Key == col {
			return elem.Value, true
		}
	}
	if !strings.Contains(col, ".") {
		return nil, false
	}
	parts := strings.Split(col, ".")
	var cur any = doc
	for _, part := range parts {
		switch node := cur.(type) {
		case bson.D:
			found := false
			for _, elem := range node {
				if elem.Key == part {
					cur = elem.Value
					found = true
					break
				}
			}
			if !found {
				return nil, false
			}
		case bson.M:
			val, ok := node[part]
			if !ok {
				return nil, false
			}
			cur = val
		default:
			return nil, false
		}
	}
	return cur, true
}
