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

type indexDocFields struct {
	name         string
	keyVal       any
	uniqueSet    bool
	unique       bool
	sparseSet    bool
	sparse       bool
	ttlSet       bool
	ttlVal       int64
	partialVal   any
	partialStr   string
	versionVal   any
	versionIsNum bool
	versionNum   int64
	hiddenSet    bool
	hidden       bool
}

func parseIndexDoc(idx bson.D) indexDocFields {
	var f indexDocFields
	for _, elem := range idx {
		switch elem.Key {
		case "name":
			if s, ok := elem.Value.(string); ok {
				f.name = s
			} else if elem.Value != nil {
				f.name = fmt.Sprintf("%v", elem.Value)
			}
		case "key":
			f.keyVal = elem.Value
		case "unique":
			if b, ok := elem.Value.(bool); ok {
				f.uniqueSet = true
				f.unique = b
			}
		case "sparse":
			if b, ok := elem.Value.(bool); ok {
				f.sparseSet = true
				f.sparse = b
			}
		case "expireAfterSeconds":
			if sec, ok := toInt64Value(elem.Value); ok {
				f.ttlSet = true
				f.ttlVal = sec
			}
		case "partialFilterExpression":
			if elem.Value != nil {
				f.partialVal = normalizePartialFilterValue(elem.Value)
				f.partialStr = formatPartialFilterExpr(elem.Value)
			}
		case "v":
			if v, ok := toInt64Value(elem.Value); ok {
				f.versionIsNum = true
				f.versionNum = v
				f.versionVal = v
			} else if elem.Value != nil {
				f.versionVal = fmt.Sprintf("%v", elem.Value)
			}
		case "hidden":
			if b, ok := elem.Value.(bool); ok {
				f.hiddenSet = true
				f.hidden = b
			}
		}
	}
	return f
}

func normalizePartialFilterValue(v any) any {
	switch doc := v.(type) {
	case bson.D:
		return doc
	case bson.M:
		return sortedBSONMapToDoc(doc)
	case map[string]any:
		return sortedAnyMapToDoc(doc)
	default:
		return v
	}
}

// FormatIndexRows converts raw listIndexes BSON documents into human-readable
// table rows (missing optional fields are left blank).
func FormatIndexRows(idxs []bson.D) []bson.D {
	rows := make([]bson.D, 0, len(idxs))
	for _, idx := range idxs {
		f := parseIndexDoc(idx)
		var uniqueVal any = ""
		if f.uniqueSet {
			uniqueVal = f.unique
		}
		var sparseVal any = ""
		if f.sparseSet {
			sparseVal = f.sparse
		}
		var ttlVal any = ""
		if f.ttlSet {
			ttlVal = f.ttlVal
		}
		var versionVal any = ""
		if f.versionVal != nil {
			versionVal = f.versionVal
		}
		var hiddenVal any = ""
		if f.hiddenSet {
			hiddenVal = f.hidden
		}
		rows = append(rows, bson.D{
			{Key: "name", Value: f.name},
			{Key: "key", Value: FormatIndexKey(f.keyVal)},
			{Key: "unique", Value: uniqueVal},
			{Key: "sparse", Value: sparseVal},
			{Key: "expireAfterSeconds", Value: ttlVal},
			{Key: "partialFilterExpression", Value: f.partialStr},
			{Key: "v", Value: versionVal},
			{Key: "hidden", Value: hiddenVal},
		})
	}
	return rows
}

// FormatIndexRowsJSON converts raw listIndexes BSON documents into JSON-friendly
// rows with consistent column types:
//   - unique / sparse / hidden: JSON boolean (false when unset)
//   - v / expireAfterSeconds: JSON number when present, null when missing
//   - partialFilterExpression: JSON object when present, null when missing
func FormatIndexRowsJSON(idxs []bson.D) []bson.D {
	rows := make([]bson.D, 0, len(idxs))
	for _, idx := range idxs {
		f := parseIndexDoc(idx)
		var ttlVal any
		if f.ttlSet {
			ttlVal = f.ttlVal
		}
		var partialVal any
		if f.partialVal != nil {
			partialVal = f.partialVal
		}
		var versionVal any
		if f.versionIsNum {
			versionVal = f.versionNum
		} else if f.versionVal != nil {
			versionVal = f.versionVal
		}
		rows = append(rows, bson.D{
			{Key: "name", Value: f.name},
			{Key: "key", Value: FormatIndexKey(f.keyVal)},
			{Key: "unique", Value: f.uniqueSet && f.unique},
			{Key: "sparse", Value: f.sparseSet && f.sparse},
			{Key: "expireAfterSeconds", Value: ttlVal},
			{Key: "partialFilterExpression", Value: partialVal},
			{Key: "v", Value: versionVal},
			{Key: "hidden", Value: f.hiddenSet && f.hidden},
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
		return fmt.Errorf("Collection %q not found.", ns)
	}

	idxs, err := backend.ListIndexes(ctx, dbName, collName)
	if err != nil {
		if isNamespaceNotFound(err) {
			return fmt.Errorf("Collection %q not found.", ns)
		}
		return fmt.Errorf("show indexes on %q failed: %s", collName, sanitizeInspectError(err))
	}

	if len(idxs) == 0 {
		return e.renderEmptyInspectMessage(fmt.Sprintf("No indexes found on collection %q.", ns))
	}

	var rows []bson.D
	if e.isSQLJSONMode() {
		rows = FormatIndexRowsJSON(idxs)
	} else {
		rows = FormatIndexRows(idxs)
	}
	noun := "indexes"
	if len(rows) == 1 {
		noun = "index"
	}
	footer := fmt.Sprintf("(%d %s)", len(rows), noun)
	return e.renderStaticTable(rows, showIndexesColumns, footer, nil)
}
