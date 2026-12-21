package engine

import (
	"encoding/hex"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
)

const (
	// DefaultProfileMaxDepth expands up to 2 levels of nesting beneath top-level
	// fields: top-level `a` (depth 0) -> `a.b` (depth 1) -> `a.b.c` (depth 2).
	// Deeper fields such as `a.b.c.d` are not expanded to avoid noisy output.
	DefaultProfileMaxDepth = 2

	// DefaultProfileMaxExampleLen caps formatted example values at 80 runes
	// (with trailing "..." when truncated).
	DefaultProfileMaxExampleLen = 80

	// DefaultProfileMaxFieldsPerDoc bounds field visits per document so a single
	// huge document cannot stall schema profiling.
	DefaultProfileMaxFieldsPerDoc = 500

	// DefaultProfileMaxArrayElements bounds how many elements of a single array
	// are inspected for element type classification and nested object paths.
	DefaultProfileMaxArrayElements = 100

	// DefaultProfileMaxTotalFields bounds the total distinct field paths tracked
	// across the sample to protect against unbounded dynamic keys.
	DefaultProfileMaxTotalFields = 2000

	// DefaultProfileMaxDisplayFields caps the number of fields displayed by DESCRIBE.
	// When a collection has more than 200 distinct fields, only the top 200 (after
	// sorting by presence desc, path asc) are emitted along with "... N more fields".
	DefaultProfileMaxDisplayFields = 200
)

// SchemaProfileOptions bounds traversal depth, cardinality, and example formatting
// to protect against pathologically large or deeply nested documents.
type SchemaProfileOptions struct {
	MaxDepth         int
	MaxFieldsPerDoc  int
	MaxArrayElements int
	MaxTotalFields   int
	MaxExampleLen    int
}

func (o SchemaProfileOptions) withDefaults() SchemaProfileOptions {
	if o.MaxDepth <= 0 {
		o.MaxDepth = DefaultProfileMaxDepth
	}
	if o.MaxFieldsPerDoc <= 0 {
		o.MaxFieldsPerDoc = DefaultProfileMaxFieldsPerDoc
	}
	if o.MaxArrayElements <= 0 {
		o.MaxArrayElements = DefaultProfileMaxArrayElements
	}
	if o.MaxTotalFields <= 0 {
		o.MaxTotalFields = DefaultProfileMaxTotalFields
	}
	if o.MaxExampleLen <= 0 {
		o.MaxExampleLen = DefaultProfileMaxExampleLen
	}
	return o
}

// TypeShare describes one BSON type's share among observations of a field.
type TypeShare struct {
	Type  string
	Count int
	Pct   float64
}

// FieldProfile holds aggregated schema statistics for a single dotted field path.
type FieldProfile struct {
	Path        string
	DocCount    int
	PresencePct float64
	Types       []TypeShare
	Example     string
}

// FormatTypes renders a single type as "String" or multiple types sorted by
// descending share (tie-broken by type name) as "String (80.0%), Null (20.0%)".
func (fp FieldProfile) FormatTypes() string {
	if len(fp.Types) == 0 {
		return ""
	}
	if len(fp.Types) == 1 {
		return fp.Types[0].Type
	}
	parts := make([]string, len(fp.Types))
	for i, ts := range fp.Types {
		parts[i] = fmt.Sprintf("%s (%.1f%%)", ts.Type, ts.Pct)
	}
	return strings.Join(parts, ", ")
}

// SchemaProfile is the full profiling summary for a sampled set of documents.
type SchemaProfile struct {
	SampledDocs int
	Fields      []FieldProfile
}

type fieldAcc struct {
	docCount   int
	typeCounts map[string]int
	typeTotal  int
	example    string
	hasExample bool
	exampleNil bool // true if current example is only null/empty
}

// ProfileDocuments analyzes sampled BSON documents and returns a deterministic
// SchemaProfile sorted by presence descending, then field path ascending.
func ProfileDocuments(docs []bson.D, opts SchemaProfileOptions) SchemaProfile {
	cfg := opts.withDefaults()
	totalDocs := len(docs)
	if totalDocs == 0 {
		return SchemaProfile{SampledDocs: 0}
	}

	accs := make(map[string]*fieldAcc, 32)

	for _, doc := range docs {
		seenInDoc := make(map[string]struct{}, 16)
		docFieldVisits := 0
		profileDoc(doc, "", 0, cfg, accs, seenInDoc, &docFieldVisits)
	}

	fields := make([]FieldProfile, 0, len(accs))
	for path, acc := range accs {
		shares := make([]TypeShare, 0, len(acc.typeCounts))
		for typ, cnt := range acc.typeCounts {
			pct := 0.0
			if acc.typeTotal > 0 {
				pct = float64(cnt) * 100.0 / float64(acc.typeTotal)
			}
			shares = append(shares, TypeShare{
				Type:  typ,
				Count: cnt,
				Pct:   pct,
			})
		}
		sort.Slice(shares, func(i, j int) bool {
			if shares[i].Count != shares[j].Count {
				return shares[i].Count > shares[j].Count
			}
			return shares[i].Type < shares[j].Type
		})
		fields = append(fields, FieldProfile{
			Path:        path,
			DocCount:    acc.docCount,
			PresencePct: float64(acc.docCount) * 100.0 / float64(totalDocs),
			Types:       shares,
			Example:     acc.example,
		})
	}

	// Deterministic sort: presence descending (by exact DocCount), then field path ascending.
	sort.Slice(fields, func(i, j int) bool {
		if fields[i].DocCount != fields[j].DocCount {
			return fields[i].DocCount > fields[j].DocCount
		}
		return fields[i].Path < fields[j].Path
	})

	return SchemaProfile{
		SampledDocs: totalDocs,
		Fields:      fields,
	}
}

func profileDoc(
	doc bson.D,
	prefix string,
	depth int,
	cfg SchemaProfileOptions,
	accs map[string]*fieldAcc,
	seenInDoc map[string]struct{},
	docFieldVisits *int,
) {
	if depth > cfg.MaxDepth {
		return
	}
	for _, elem := range doc {
		if *docFieldVisits >= cfg.MaxFieldsPerDoc {
			return
		}
		path := elem.Key
		if prefix != "" {
			path = prefix + "." + elem.Key
		}

		acc, exists := accs[path]
		if !exists {
			if len(accs) >= cfg.MaxTotalFields {
				continue
			}
			acc = &fieldAcc{typeCounts: make(map[string]int, 2)}
			accs[path] = acc
		}

		*docFieldVisits++
		if _, seen := seenInDoc[path]; !seen {
			seenInDoc[path] = struct{}{}
			acc.docCount++
		}

		typ := classifyBSONType(elem.Value, cfg.MaxArrayElements)
		acc.typeCounts[typ]++
		acc.typeTotal++

		isWeak := isWeakExample(elem.Value)
		if !acc.hasExample || (acc.exampleNil && !isWeak) {
			acc.example = formatExampleValue(elem.Value, cfg.MaxExampleLen)
			acc.hasExample = true
			acc.exampleNil = isWeak
		}

		if depth < cfg.MaxDepth {
			switch v := elem.Value.(type) {
			case bson.D:
				profileDoc(v, path, depth+1, cfg, accs, seenInDoc, docFieldVisits)
			case bson.M:
				profileDoc(sortedBSONMapToDoc(v), path, depth+1, cfg, accs, seenInDoc, docFieldVisits)
			case map[string]any:
				profileDoc(sortedAnyMapToDoc(v), path, depth+1, cfg, accs, seenInDoc, docFieldVisits)
			case bson.A:
				profileArrayElements([]any(v), path, depth+1, cfg, accs, seenInDoc, docFieldVisits)
			case []any:
				profileArrayElements(v, path, depth+1, cfg, accs, seenInDoc, docFieldVisits)
			}
		}
	}
}

func profileArrayElements(
	arr []any,
	path string,
	depth int,
	cfg SchemaProfileOptions,
	accs map[string]*fieldAcc,
	seenInDoc map[string]struct{},
	docFieldVisits *int,
) {
	if depth > cfg.MaxDepth {
		return
	}
	limit := min(len(arr), cfg.MaxArrayElements)
	for i := 0; i < limit; i++ {
		if *docFieldVisits >= cfg.MaxFieldsPerDoc {
			return
		}
		switch elem := arr[i].(type) {
		case bson.D:
			profileDoc(elem, path, depth, cfg, accs, seenInDoc, docFieldVisits)
		case bson.M:
			profileDoc(sortedBSONMapToDoc(elem), path, depth, cfg, accs, seenInDoc, docFieldVisits)
		case map[string]any:
			profileDoc(sortedAnyMapToDoc(elem), path, depth, cfg, accs, seenInDoc, docFieldVisits)
		case bson.A:
			if depth < cfg.MaxDepth {
				profileArrayElements([]any(elem), path, depth+1, cfg, accs, seenInDoc, docFieldVisits)
			}
		case []any:
			if depth < cfg.MaxDepth {
				profileArrayElements(elem, path, depth+1, cfg, accs, seenInDoc, docFieldVisits)
			}
		}
	}
}

func classifyBSONType(v any, maxArrayElems int) string {
	switch val := v.(type) {
	case bson.A:
		return classifyArrayType([]any(val), maxArrayElems)
	case []any:
		return classifyArrayType(val, maxArrayElems)
	default:
		return classifyScalarOrDocType(v)
	}
}

func classifyArrayType(arr []any, maxArrayElems int) string {
	if len(arr) == 0 {
		return "Array (empty)"
	}
	limit := min(len(arr), maxArrayElems)
	var first string
	for i := 0; i < limit; i++ {
		t := classifyArrayElemType(arr[i])
		if i == 0 {
			first = t
		} else if t != first {
			return "Array<Mixed>"
		}
	}
	return "Array<" + first + ">"
}

func classifyArrayElemType(v any) string {
	switch v.(type) {
	case bson.A, []any:
		return "Array"
	default:
		return classifyScalarOrDocType(v)
	}
}

func classifyScalarOrDocType(v any) string {
	switch v.(type) {
	case nil, bson.Null:
		return "Null"
	case bson.Undefined:
		return "Undefined"
	case bool:
		return "Boolean"
	case string:
		return "String"
	case int, int32:
		return "Int"
	case int64:
		return "Long"
	case float32, float64:
		return "Double"
	case bson.Decimal128:
		return "Decimal128"
	case bson.ObjectID:
		return "ObjectId"
	case bson.DateTime, time.Time:
		return "Date"
	case bson.Binary:
		return "Binary"
	case bson.Timestamp:
		return "Timestamp"
	case bson.Regex:
		return "Regex"
	case bson.D, bson.M, map[string]any:
		return "Object"
	case bson.MinKey:
		return "MinKey"
	case bson.MaxKey:
		return "MaxKey"
	case bson.JavaScript:
		return "JavaScript"
	case bson.CodeWithScope:
		return "CodeWithScope"
	case bson.Symbol:
		return "Symbol"
	case bson.DBPointer:
		return "DBPointer"
	default:
		return fmt.Sprintf("%T", v)
	}
}

func isWeakExample(v any) bool {
	switch val := v.(type) {
	case nil, bson.Null, bson.Undefined:
		return true
	case bson.A:
		return len(val) == 0
	case []any:
		return len(val) == 0
	case bson.D:
		return len(val) == 0
	case bson.M:
		return len(val) == 0
	case map[string]any:
		return len(val) == 0
	}
	return false
}

func formatExampleValue(v any, maxLen int) string {
	if maxLen <= 3 {
		maxLen = DefaultProfileMaxExampleLen
	}
	switch val := v.(type) {
	case nil, bson.Null:
		return "null"
	case bson.Undefined:
		return "undefined"
	case bool:
		return strconv.FormatBool(val)
	case int:
		return strconv.Itoa(val)
	case int32:
		return strconv.FormatInt(int64(val), 10)
	case int64:
		return strconv.FormatInt(val, 10)
	case float32:
		return truncateRunes(formatExampleFloat(float64(val)), maxLen)
	case float64:
		return truncateRunes(formatExampleFloat(val), maxLen)
	case bson.Decimal128:
		return truncateRunes(val.String(), maxLen)
	case bson.ObjectID:
		return val.Hex()
	case bson.DateTime:
		return val.Time().UTC().Format("2006-01-02T15:04:05.000Z")
	case time.Time:
		return val.UTC().Format("2006-01-02T15:04:05.000Z")
	case bson.Regex:
		return truncateRunes(fmt.Sprintf("/%s/%s", escapeSingleLine(val.Pattern), val.Options), maxLen)
	case bson.Timestamp:
		return fmt.Sprintf("Timestamp(%d,%d)", val.T, val.I)
	case bson.Binary:
		if val.Subtype == 4 && len(val.Data) == 16 {
			h := hex.EncodeToString(val.Data)
			return fmt.Sprintf("UUID(%s-%s-%s-%s-%s)", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
		}
		if len(val.Data) <= 12 {
			return truncateRunes(fmt.Sprintf("Binary(0x%s, subtype %d)", hex.EncodeToString(val.Data), val.Subtype), maxLen)
		}
		return truncateRunes(fmt.Sprintf("Binary(%d bytes, subtype %d)", len(val.Data), val.Subtype), maxLen)
	case string:
		return truncateSingleLineString(val, maxLen)
	case bson.D:
		return formatBoundedDocSummary(val, maxLen)
	case bson.M:
		return formatBoundedDocSummary(sortedBSONMapToDoc(val), maxLen)
	case map[string]any:
		return formatBoundedDocSummary(sortedAnyMapToDoc(val), maxLen)
	case bson.A:
		return formatBoundedArraySummary([]any(val), maxLen)
	case []any:
		return formatBoundedArraySummary(val, maxLen)
	case bson.Symbol:
		return truncateSingleLineString(string(val), maxLen)
	case bson.JavaScript:
		return truncateSingleLineString(string(val), maxLen)
	default:
		return truncateSingleLineString(fmt.Sprintf("%v", val), maxLen)
	}
}

func formatExampleFloat(f float64) string {
	if math.IsNaN(f) {
		return "NaN"
	}
	if math.IsInf(f, 1) {
		return "Infinity"
	}
	if math.IsInf(f, -1) {
		return "-Infinity"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func formatBoundedDocSummary(doc bson.D, maxLen int) string {
	if len(doc) == 0 {
		return "{}"
	}
	var sb strings.Builder
	sb.WriteByte('{')
	runes := 1
	for i, elem := range doc {
		if i > 0 {
			sb.WriteString(", ")
			runes += 2
		}
		if runes >= maxLen-4 {
			sb.WriteString("...")
			break
		}
		keyStr := truncateSingleLineString(elem.Key, maxLen/2)
		var valStr string
		switch elem.Value.(type) {
		case bson.D, bson.M, map[string]any:
			valStr = "{...}"
		case bson.A, []any:
			valStr = "[...]"
		case string:
			valStr = strconv.Quote(truncateSingleLineString(elem.Value.(string), max(8, maxLen/3)))
		default:
			valStr = formatExampleValue(elem.Value, max(8, maxLen/3))
		}
		entry := keyStr + ": " + valStr
		entryRunes := utf8.RuneCountInString(entry)
		if runes+entryRunes+1 > maxLen {
			if i == 0 {
				sb.WriteString(truncateRunes(entry, maxLen-2))
			} else {
				sb.WriteString("...")
			}
			break
		}
		sb.WriteString(entry)
		runes += entryRunes
	}
	sb.WriteByte('}')
	return truncateRunes(sb.String(), maxLen)
}

func formatBoundedArraySummary(arr []any, maxLen int) string {
	if len(arr) == 0 {
		return "[]"
	}
	var sb strings.Builder
	sb.WriteByte('[')
	runes := 1
	for i, elem := range arr {
		if i > 0 {
			sb.WriteString(", ")
			runes += 2
		}
		if runes >= maxLen-4 {
			sb.WriteString("...")
			break
		}
		var itemStr string
		switch v := elem.(type) {
		case bson.D:
			itemStr = formatBoundedDocSummary(v, max(12, maxLen/2))
		case bson.M:
			itemStr = formatBoundedDocSummary(sortedBSONMapToDoc(v), max(12, maxLen/2))
		case map[string]any:
			itemStr = formatBoundedDocSummary(sortedAnyMapToDoc(v), max(12, maxLen/2))
		case bson.A, []any:
			itemStr = "[...]"
		case string:
			itemStr = strconv.Quote(truncateSingleLineString(v, max(8, maxLen/3)))
		default:
			itemStr = formatExampleValue(v, max(8, maxLen/3))
		}
		itemRunes := utf8.RuneCountInString(itemStr)
		if runes+itemRunes+1 > maxLen {
			if i == 0 {
				sb.WriteString(truncateRunes(itemStr, maxLen-2))
			} else {
				sb.WriteString("...")
			}
			break
		}
		sb.WriteString(itemStr)
		runes += itemRunes
	}
	sb.WriteByte(']')
	return truncateRunes(sb.String(), maxLen)
}

func escapeSingleLine(s string) string {
	return strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s)
}

// truncateSingleLineString escapes control newlines/tabs and truncates to maxLen
// runes without scanning gigabytes of a pathological string.
func truncateSingleLineString(s string, maxLen int) string {
	if maxLen <= 3 {
		maxLen = DefaultProfileMaxExampleLen
	}
	var sb strings.Builder
	sb.Grow(min(len(s), maxLen*2))
	count := 0
	truncated := false
	for _, r := range s {
		var rep string
		switch r {
		case '\n':
			rep = `\n`
		case '\r':
			rep = `\r`
		case '\t':
			rep = `\t`
		default:
			if count >= maxLen {
				truncated = true
				break
			}
			sb.WriteRune(r)
			count++
			continue
		}
		if truncated {
			break
		}
		if count+len(rep) > maxLen {
			truncated = true
			break
		}
		sb.WriteString(rep)
		count += len(rep)
	}
	if !truncated {
		return sb.String()
	}
	return truncateRunes(sb.String(), maxLen-3) + "..."
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		runes := []rune(s)
		return string(runes[:maxLen])
	}
	runes := []rune(s)
	return string(runes[:maxLen-3]) + "..."
}

func sortedBSONMapToDoc(m bson.M) bson.D {
	doc := make(bson.D, 0, len(m))
	for k, v := range m {
		doc = append(doc, bson.E{Key: k, Value: v})
	}
	sort.Slice(doc, func(i, j int) bool { return doc[i].Key < doc[j].Key })
	return doc
}

func sortedAnyMapToDoc(m map[string]any) bson.D {
	doc := make(bson.D, 0, len(m))
	for k, v := range m {
		doc = append(doc, bson.E{Key: k, Value: v})
	}
	sort.Slice(doc, func(i, j int) bool { return doc[i].Key < doc[j].Key })
	return doc
}

var describeColumns = []string{"field", "types", "presence", "example"}

func (e *Engine) handleDescribe(cmd describeCommand) error {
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
	ns := dbName + "." + cmd.collection

	exists, checked, err := backend.CollectionExists(ctx, dbName, cmd.collection)
	if err != nil {
		return fmt.Errorf("describe %q failed: %s", cmd.collection, sanitizeInspectError(err))
	}
	if checked && !exists {
		return fmt.Errorf("Collection %q not found.", ns)
	}

	sampleRes, err := backend.SampleDocuments(ctx, dbName, cmd.collection, cmd.sampleSize, cmd.random)
	if err != nil {
		if isNamespaceNotFound(err) {
			return fmt.Errorf("Collection %q not found.", ns)
		}
		return fmt.Errorf("describe %q failed: %s", cmd.collection, sanitizeInspectError(err))
	}

	if len(sampleRes.Docs) == 0 {
		return e.renderEmptyInspectMessage(fmt.Sprintf("Collection %q is empty (0 documents).", ns))
	}

	profile := ProfileDocuments(sampleRes.Docs, SchemaProfileOptions{})
	if len(profile.Fields) == 0 {
		return e.renderEmptyInspectMessage(fmt.Sprintf("Collection %q has no fields (%d documents sampled).", ns, profile.SampledDocs))
	}

	displayFields := profile.Fields
	omittedFields := 0
	if len(displayFields) > DefaultProfileMaxDisplayFields {
		omittedFields = len(displayFields) - DefaultProfileMaxDisplayFields
		displayFields = displayFields[:DefaultProfileMaxDisplayFields]
	}

	rows := make([]bson.D, 0, len(displayFields))
	for _, f := range displayFields {
		rows = append(rows, bson.D{
			{Key: "field", Value: f.Path},
			{Key: "types", Value: f.FormatTypes()},
			{Key: "presence", Value: fmt.Sprintf("%.1f%%", f.PresencePct)},
			{Key: "example", Value: f.Example},
		})
	}

	totalDocs := sampleRes.TotalDocs
	if totalDocs < int64(profile.SampledDocs) {
		totalDocs = int64(profile.SampledDocs)
	}
	totalLabel := strconv.FormatInt(totalDocs, 10)
	if sampleRes.TotalEstimated {
		totalLabel = "~" + totalLabel
	}
	scanKind := "full scan"
	switch {
	case sampleRes.RandomSample:
		scanKind = "random sample"
	case sampleRes.LatestSample:
		scanKind = "latest sample"
	case sampleRes.PartialScan:
		scanKind = "partial scan"
	}
	sampleNote := fmt.Sprintf("Sampled %d of %s documents (%s)", profile.SampledDocs, totalLabel, scanKind)

	fieldWord := "fields"
	if len(rows) == 1 {
		fieldWord = "field"
	}

	var footer string
	var metaNotes []string
	if omittedFields > 0 {
		moreNote := fmt.Sprintf("... %d more fields", omittedFields)
		footer = fmt.Sprintf("%s\n(%d %s shown; %s)", moreNote, len(rows), fieldWord, sampleNote)
		metaNotes = []string{moreNote, sampleNote}
	} else {
		footer = fmt.Sprintf("(%d %s; %s)", len(rows), fieldWord, sampleNote)
		metaNotes = []string{sampleNote}
	}
	return e.renderStaticTable(rows, describeColumns, footer, metaNotes)
}
