package output

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Mode controls how query results are rendered.
type Mode string

const (
	ModePretty    Mode = "pretty"
	ModeRelaxed   Mode = "relaxed"
	ModeCanonical Mode = "canonical"
)

// Formatter formats BSON / Go values in mongosh-style pretty output or Extended JSON.
type Formatter struct {
	Mode  Mode
	Color bool
	Out   io.Writer
}

// New creates a Formatter with the given mode and color setting.
func New(out io.Writer, jsonMode string, color bool) *Formatter {
	mode := ModePretty
	switch jsonMode {
	case "relaxed":
		mode = ModeRelaxed
		color = false
	case "canonical":
		mode = ModeCanonical
		color = false
	}
	return &Formatter{
		Mode:  mode,
		Color: color,
		Out:   out,
	}
}

// Print renders a single value to the configured output writer.
func (f *Formatter) Print(v any) {
	if v == nil {
		fmt.Fprintln(f.Out, f.colorize("null", ansiDim))
		return
	}
	fmt.Fprintln(f.Out, f.Format(v))
}

// Format converts a value into a string according to the active Mode.
func (f *Formatter) Format(v any) string {
	switch f.Mode {
	case ModeRelaxed:
		return formatExtJSON(v, false)
	case ModeCanonical:
		return formatExtJSON(v, true)
	default:
		var buf bytes.Buffer
		f.writePretty(&buf, v, 0)
		return buf.String()
	}
}

var relaxedDateRe = regexp.MustCompile(`("\$date":\s*"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2})(\.\d{1,2})?Z"`)

func normalizeRelaxedExtJSONDates(s string) string {
	return relaxedDateRe.ReplaceAllStringFunc(s, func(match string) string {
		parts := relaxedDateRe.FindStringSubmatch(match)
		if len(parts) < 3 {
			return match
		}
		frac := parts[2]
		switch len(frac) {
		case 0:
			return parts[1] + `.000Z"`
		case 2: // .d
			return parts[1] + frac + `00Z"`
		case 3: // .dd
			return parts[1] + frac + `0Z"`
		default:
			return match
		}
	})
}

func marshalJSONFallback(v any, indentPrefix string) string {
	if jb, err := json.MarshalIndent(v, indentPrefix, "  "); err == nil {
		return string(jb)
	}
	if sb, err := json.Marshal(fmt.Sprintf("%v", v)); err == nil {
		return string(sb)
	}
	return "null"
}

func formatExtJSON(v any, canonical bool) string {
	switch val := v.(type) {
	case []bson.D:
		if len(val) == 0 {
			return "[]"
		}
		var buf bytes.Buffer
		buf.WriteString("[\n")
		for i, doc := range val {
			b, err := bson.MarshalExtJSONIndent(doc, canonical, false, "  ", "  ")
			if err != nil {
				buf.WriteString("  ")
				buf.WriteString(marshalJSONFallback(doc, "  "))
			} else {
				buf.WriteString("  ")
				if !canonical {
					buf.WriteString(normalizeRelaxedExtJSONDates(string(b)))
				} else {
					buf.Write(b)
				}
			}
			if i < len(val)-1 {
				buf.WriteByte(',')
			}
			buf.WriteByte('\n')
		}
		buf.WriteByte(']')
		return buf.String()
	case bson.A:
		return formatExtJSONSlice([]any(val), canonical)
	case []any:
		return formatExtJSONSlice(val, canonical)
	}
	b, err := bson.MarshalExtJSONIndent(v, canonical, false, "", "  ")
	if err == nil {
		if !canonical {
			return normalizeRelaxedExtJSONDates(string(b))
		}
		return string(b)
	}
	return marshalJSONFallback(v, "")
}

// JSONStreamWriter streams BSON documents as a valid Extended JSON array in O(1) memory.
type JSONStreamWriter struct {
	w         io.Writer
	canonical bool
	count     int64
}

// NewJSONStreamWriter creates a streaming Extended JSON array writer.
func NewJSONStreamWriter(w io.Writer, canonical bool) *JSONStreamWriter {
	return &JSONStreamWriter{w: w, canonical: canonical}
}

// Write emits a single BSON document into the JSON array.
func (jw *JSONStreamWriter) Write(doc bson.D) error {
	b, err := bson.MarshalExtJSONIndent(doc, jw.canonical, false, "  ", "  ")
	if err != nil {
		return fmt.Errorf("marshal extended JSON: %w", err)
	}
	if jw.count == 0 {
		if _, err := io.WriteString(jw.w, "[\n"); err != nil {
			return err
		}
	} else {
		if _, err := io.WriteString(jw.w, ",\n"); err != nil {
			return err
		}
	}
	if _, werr := io.WriteString(jw.w, "  "); werr != nil {
		return werr
	}
	if !jw.canonical {
		if _, werr := io.WriteString(jw.w, normalizeRelaxedExtJSONDates(string(b))); werr != nil {
			return werr
		}
	} else {
		if _, werr := jw.w.Write(b); werr != nil {
			return werr
		}
	}
	jw.count++
	return nil
}

// Close finishes the JSON array with a trailing newline.
func (jw *JSONStreamWriter) Close() error {
	if jw.count == 0 {
		_, err := io.WriteString(jw.w, "[]\n")
		return err
	}
	_, err := io.WriteString(jw.w, "\n]\n")
	return err
}

func formatExtJSONSlice(items []any, canonical bool) string {
	if len(items) == 0 {
		return "[]"
	}
	var buf bytes.Buffer
	buf.WriteString("[\n")
	for i, item := range items {
		elem := formatExtJSON(item, canonical)
		lines := strings.Split(elem, "\n")
		for j, line := range lines {
			buf.WriteString("  ")
			buf.WriteString(line)
			if j < len(lines)-1 {
				buf.WriteByte('\n')
			}
		}
		if i < len(items)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteByte(']')
	return buf.String()
}

const (
	ansiReset   = "\033[0m"
	ansiDim     = "\033[2m"
	ansiGreen   = "\033[32m"
	ansiYellow  = "\033[33m"
	ansiCyan    = "\033[36m"
	ansiMagenta = "\033[35m"
	ansiBlue    = "\033[34m"
)

func (f *Formatter) colorize(s, code string) string {
	if !f.Color {
		return s
	}
	return code + s + ansiReset
}

func (f *Formatter) writePretty(buf *bytes.Buffer, v any, indent int) {
	switch val := v.(type) {
	case nil:
		buf.WriteString(f.colorize("null", ansiDim))
	case bson.Undefined:
		buf.WriteString(f.colorize("undefined", ansiDim))
	case bool:
		buf.WriteString(f.colorize(strconv.FormatBool(val), ansiYellow))
	case int:
		buf.WriteString(f.colorize(strconv.Itoa(val), ansiYellow))
	case int32:
		buf.WriteString(f.colorize(strconv.FormatInt(int64(val), 10), ansiYellow))
	case int64:
		buf.WriteString(f.colorize(fmt.Sprintf("Long('%d')", val), ansiYellow))
	case float64:
		if math.IsNaN(val) {
			buf.WriteString(f.colorize("NaN", ansiYellow))
		} else if math.IsInf(val, 1) {
			buf.WriteString(f.colorize("Infinity", ansiYellow))
		} else if math.IsInf(val, -1) {
			buf.WriteString(f.colorize("-Infinity", ansiYellow))
		} else {
			buf.WriteString(f.colorize(strconv.FormatFloat(val, 'f', -1, 64), ansiYellow))
		}
	case string:
		buf.WriteString(f.colorize(quoteSingle(val), ansiGreen))
	case bson.ObjectID:
		buf.WriteString(f.colorize(fmt.Sprintf("ObjectId('%s')", val.Hex()), ansiMagenta))
	case bson.DateTime:
		t := val.Time().UTC().Format(time.RFC3339Nano)
		buf.WriteString(f.colorize(fmt.Sprintf("ISODate('%s')", t), ansiCyan))
	case time.Time:
		t := val.UTC().Format(time.RFC3339Nano)
		buf.WriteString(f.colorize(fmt.Sprintf("ISODate('%s')", t), ansiCyan))
	case bson.Regex:
		buf.WriteString(f.colorize(fmt.Sprintf("/%s/%s", val.Pattern, val.Options), ansiCyan))
	case bson.Decimal128:
		buf.WriteString(f.colorize(fmt.Sprintf("Decimal128('%s')", val.String()), ansiYellow))
	case bson.Binary:
		if val.Subtype == 4 && len(val.Data) == 16 {
			h := hex.EncodeToString(val.Data)
			uuidStr := fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
			buf.WriteString(f.colorize(fmt.Sprintf("UUID('%s')", uuidStr), ansiMagenta))
		} else {
			buf.WriteString(f.colorize(fmt.Sprintf("Binary.createFromHexString('%s', %d)", hex.EncodeToString(val.Data), val.Subtype), ansiBlue))
		}
	case bson.Timestamp:
		buf.WriteString(f.colorize(fmt.Sprintf("Timestamp({ t: %d, i: %d })", val.T, val.I), ansiCyan))
	case bson.D:
		f.writeDoc(buf, val, indent)
	case bson.M:
		f.writeDoc(buf, sortedMapToDoc(val), indent)
	case map[string]any:
		f.writeDoc(buf, sortedMapToDoc(val), indent)
	case bson.A:
		f.writeArray(buf, []any(val), indent)
	case []any:
		f.writeArray(buf, val, indent)
	case []bson.D:
		items := make([]any, len(val))
		for i, d := range val {
			items[i] = d
		}
		f.writeArray(buf, items, indent)
	case []string:
		items := make([]any, len(val))
		for i, s := range val {
			items[i] = s
		}
		f.writeArray(buf, items, indent)
	default:
		buf.WriteString(fmt.Sprintf("%v", val))
	}
}

func (f *Formatter) writeDoc(buf *bytes.Buffer, doc bson.D, indent int) {
	if len(doc) == 0 {
		buf.WriteString("{}")
		return
	}
	pad := strings.Repeat("  ", indent)
	innerPad := strings.Repeat("  ", indent+1)
	buf.WriteString("{\n")
	for i, elem := range doc {
		buf.WriteString(innerPad)
		if isSimpleIdent(elem.Key) {
			buf.WriteString(elem.Key)
		} else {
			buf.WriteString(quoteSingle(elem.Key))
		}
		buf.WriteString(": ")
		f.writePretty(buf, elem.Value, indent+1)
		if i < len(doc)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString(pad)
	buf.WriteByte('}')
}

func (f *Formatter) writeArray(buf *bytes.Buffer, arr []any, indent int) {
	if len(arr) == 0 {
		buf.WriteString("[]")
		return
	}
	// Render compact single-line array if all elements are primitives and short.
	if len(arr) <= 6 && allPrimitives(arr) {
		var tmp bytes.Buffer
		tmp.WriteString("[ ")
		for i, item := range arr {
			f.writePretty(&tmp, item, indent)
			if i < len(arr)-1 {
				tmp.WriteString(", ")
			}
		}
		tmp.WriteString(" ]")
		if visibleWidth(tmp.String()) <= 80 {
			buf.Write(tmp.Bytes())
			return
		}
	}

	pad := strings.Repeat("  ", indent)
	innerPad := strings.Repeat("  ", indent+1)
	buf.WriteString("[\n")
	for i, item := range arr {
		buf.WriteString(innerPad)
		f.writePretty(buf, item, indent+1)
		if i < len(arr)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString(pad)
	buf.WriteByte(']')
}

func sortedMapToDoc(m map[string]any) bson.D {
	doc := make(bson.D, 0, len(m))
	for k, mv := range m {
		doc = append(doc, bson.E{Key: k, Value: mv})
	}
	sort.Slice(doc, func(i, j int) bool { return doc[i].Key < doc[j].Key })
	return doc
}

// visibleWidth computes terminal display width while ignoring ANSI CSI escape sequences.
func visibleWidth(s string) int {
	w := 0
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && !(s[i] >= 0x40 && s[i] <= 0x7E) {
				i++
			}
			if i < len(s) {
				i++
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if isWideRune(r) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

func allPrimitives(arr []any) bool {
	for _, v := range arr {
		switch v.(type) {
		case bson.D, bson.M, bson.A, []any, map[string]any, []bson.D:
			return false
		}
	}
	return true
}

func isSimpleIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 {
			if !(r == '_' || r == '$' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
				return false
			}
		} else {
			if !(r == '_' || r == '$' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')) {
				return false
			}
		}
	}
	return true
}

func quoteSingle(s string) string {
	escaped := strings.ReplaceAll(s, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `'`, `\'`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	escaped = strings.ReplaceAll(escaped, "\r", `\r`)
	escaped = strings.ReplaceAll(escaped, "\t", `\t`)
	return "'" + escaped + "'"
}
