package engine

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

var showIndexesColumns = []string{
	"name",
	"key",
	"unique",
	"sparse",
	"expireAfterSeconds",
	"partialFilterExpression",
	"v",
	"hidden",
}

// FormatIndexKey renders a MongoDB index key specification document into a
// compact, readable string strictly preserving exact bson.D key declaration order.
func FormatIndexKey(keyVal any) string {
	var doc bson.D
	switch v := keyVal.(type) {
	case bson.D:
		doc = v
	case bson.M:
		doc = sortedBSONMapToDoc(v)
	case map[string]any:
		doc = sortedAnyMapToDoc(v)
	default:
		if keyVal == nil {
			return "{}"
		}
		return fmt.Sprintf("%v", keyVal)
	}
	if len(doc) == 0 {
		return "{}"
	}

	parts := make([]string, 0, len(doc))
	for _, elem := range doc {
		k := elem.Key
		if strings.ContainsAny(k, " \t,:{}[]\"'") {
			k = strconv.Quote(k)
		}
		parts = append(parts, k+": "+formatIndexKeyDir(elem.Value))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

func formatIndexKeyDir(v any) string {
	switch val := v.(type) {
	case int:
		return strconv.Itoa(val)
	case int32:
		return strconv.FormatInt(int64(val), 10)
	case int64:
		return strconv.FormatInt(val, 10)
	case float32:
		return formatIndexFloat(float64(val))
	case float64:
		return formatIndexFloat(val)
	case string:
		return strconv.Quote(val)
	default:
		return fmt.Sprintf("%v", val)
	}
}

func formatIndexFloat(f float64) string {
	if !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func formatPartialFilterExpr(v any) string {
	if v == nil {
		return ""
	}
	switch doc := v.(type) {
	case bson.D:
		if len(doc) == 0 {
			return ""
		}
		if b, err := bson.MarshalExtJSON(doc, false, false); err == nil {
			return string(b)
		}
		return fmt.Sprintf("%v", doc)
	case bson.M:
		if len(doc) == 0 {
			return ""
		}
		ordered := sortedBSONMapToDoc(doc)
		if b, err := bson.MarshalExtJSON(ordered, false, false); err == nil {
			return string(b)
		}
		return fmt.Sprintf("%v", ordered)
	case map[string]any:
		if len(doc) == 0 {
			return ""
		}
		ordered := sortedAnyMapToDoc(doc)
		if b, err := bson.MarshalExtJSON(ordered, false, false); err == nil {
			return string(b)
		}
		return fmt.Sprintf("%v", ordered)
	default:
		return fmt.Sprintf("%v", v)
	}
}

// FormatIndexRows converts raw listIndexes BSON documents into structured table rows.
func FormatIndexRows(idxs []bson.D) []bson.D {
	rows := make([]bson.D, 0, len(idxs))
	for _, idx := range idxs {
		var (
			name       string
			keyVal     any
			unique     any = ""
			sparse     any = ""
			ttlVal     any = ""
			partialStr string
			versionVal any = ""
			hidden     any = ""
		)
		for _, elem := range idx {
			switch elem.Key {
			case "name":
				if s, ok := elem.Value.(string); ok {
					name = s
				} else if elem.Value != nil {
					name = fmt.Sprintf("%v", elem.Value)
				}
			case "key":
				keyVal = elem.Value
			case "unique":
				if b, ok := elem.Value.(bool); ok {
					unique = b
				}
			case "sparse":
				if b, ok := elem.Value.(bool); ok {
					sparse = b
				}
			case "expireAfterSeconds":
				if sec, ok := toInt64Value(elem.Value); ok {
					ttlVal = sec
				}
			case "partialFilterExpression":
				partialStr = formatPartialFilterExpr(elem.Value)
			case "v":
				if v, ok := toInt64Value(elem.Value); ok {
					versionVal = v
				} else if elem.Value != nil {
					versionVal = fmt.Sprintf("%v", elem.Value)
				}
			case "hidden":
				if b, ok := elem.Value.(bool); ok {
					hidden = b
				}
			}
		}
		rows = append(rows, bson.D{
			{Key: "name", Value: name},
			{Key: "key", Value: FormatIndexKey(keyVal)},
			{Key: "unique", Value: unique},
			{Key: "sparse", Value: sparse},
			{Key: "expireAfterSeconds", Value: ttlVal},
			{Key: "partialFilterExpression", Value: partialStr},
			{Key: "v", Value: versionVal},
			{Key: "hidden", Value: hidden},
		})
	}
	return rows
}

func toInt64Value(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case uint32:
		return int64(n), true
	case float32:
		f := float64(n)
		if !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int64(f), true
		}
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			return int64(n), true
		}
	}
	return 0, false
}

func (e *Engine) handleShowIndexes(collName string) error {
	backend, err := e.getInspectBackend()
	if err != nil {
		return err
	}

	ctx, cancel := e.session.OpContext()
	defer cancel()

	dbName := e.session.CurrentDB()
	if dbName == "" {
		dbName = "test"
	}
	ns := dbName + "." + collName

	exists, checked, err := backend.CollectionExists(ctx, dbName, collName)
	if err != nil {
		return fmt.Errorf("show indexes on %q failed: %s", collName, sanitizeInspectError(err))
	}
	if checked && !exists {
		return e.renderEmptyInspectMessage(fmt.Sprintf("No indexes found on collection %q (collection not found).", ns))
	}

	idxs, err := backend.ListIndexes(ctx, dbName, collName)
	if err != nil {
		if isNamespaceNotFound(err) {
			return e.renderEmptyInspectMessage(fmt.Sprintf("No indexes found on collection %q (collection not found).", ns))
		}
		return fmt.Errorf("show indexes on %q failed: %s", collName, sanitizeInspectError(err))
	}

	if len(idxs) == 0 {
		return e.renderEmptyInspectMessage(fmt.Sprintf("No indexes found on collection %q.", ns))
	}

	rows := FormatIndexRows(idxs)
	noun := "indexes"
	if len(rows) == 1 {
		noun = "index"
	}
	footer := fmt.Sprintf("(%d %s)", len(rows), noun)
	return e.renderStaticTable(rows, showIndexesColumns, footer, nil)
}
