package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

const (
	// DefaultDescribeSampleSize is the default document sample limit for DESCRIBE / DESC / \d.
	DefaultDescribeSampleSize = 100
	// MaxDescribeSampleSize is the maximum allowed explicit sample size (LIMIT n).
	MaxDescribeSampleSize = 10000

	mongoErrCodeUnauthorized = 13
)

// InspectSampleResult holds documents sampled for DESCRIBE together with the
// collection total and whether MongoDB $sample random sampling was used.
type InspectSampleResult struct {
	Docs         []bson.D
	TotalDocs    int64
	RandomSample bool
}

// InspectBackend abstracts MongoDB metadata & sampling queries so DESCRIBE and
// SHOW INDEXES can be deterministically tested via dependency injection.
type InspectBackend interface {
	CollectionExists(ctx context.Context, dbName, collName string) (exists bool, checked bool, err error)
	SampleDocuments(ctx context.Context, dbName, collName string, limit int) (InspectSampleResult, error)
	ListIndexes(ctx context.Context, dbName, collName string) ([]bson.D, error)
}

// SetInspectBackend injects a custom backend for DESCRIBE and SHOW INDEXES
// (passing nil restores the default MongoDB session backend).
func (e *Engine) SetInspectBackend(b InspectBackend) {
	e.inspect = b
}

type mongoInspectBackend struct {
	eng *Engine
}

func (b *mongoInspectBackend) CollectionExists(ctx context.Context, dbName, collName string) (bool, bool, error) {
	names, err := b.eng.session.SiblingDB(dbName).ListCollectionNames(ctx, bson.D{{Key: "name", Value: collName}})
	if err != nil {
		if isMongoErrorCode(err, mongoErrCodeUnauthorized) {
			return false, false, nil
		}
		return false, false, err
	}
	return len(names) > 0, true, nil
}

func (b *mongoInspectBackend) SampleDocuments(ctx context.Context, dbName, collName string, limit int) (InspectSampleResult, error) {
	coll := b.eng.session.SiblingDB(dbName).Collection(collName)

	// Check document count first: full scan when M <= N, $sample when M > N.
	total, countErr := coll.EstimatedDocumentCount(ctx)
	if countErr == nil {
		if total <= int64(limit) {
			cur, err := coll.Find(ctx, bson.D{}, options.Find().SetLimit(int64(limit)))
			if err != nil {
				return InspectSampleResult{}, err
			}
			defer cur.Close(ctx)

			docs, err := readCursorDocs(ctx, cur, limit)
			if err != nil {
				return InspectSampleResult{}, err
			}
			actualTotal := total
			if len(docs) < limit {
				actualTotal = int64(len(docs))
			} else if int64(len(docs)) > actualTotal {
				actualTotal = int64(len(docs))
			}
			return InspectSampleResult{
				Docs:         docs,
				TotalDocs:    actualTotal,
				RandomSample: false,
			}, nil
		}

		docs, err := runSampleAggregate(ctx, coll, limit)
		if err != nil {
			return InspectSampleResult{}, err
		}
		if int64(len(docs)) > total {
			total = int64(len(docs))
		}
		return InspectSampleResult{
			Docs:         docs,
			TotalDocs:    total,
			RandomSample: true,
		}, nil
	}

	// Propagate context cancellation/timeout or authorization failures immediately.
	if ctx.Err() != nil || isMongoErrorCode(countErr, mongoErrCodeUnauthorized) {
		return InspectSampleResult{}, countErr
	}

	// Fallback (e.g. MongoDB views that do not support estimatedDocumentCount):
	// run $sample directly so views still return an accurate sample or server error.
	docs, err := runSampleAggregate(ctx, coll, limit)
	if err != nil {
		return InspectSampleResult{}, err
	}
	return InspectSampleResult{
		Docs:         docs,
		TotalDocs:    int64(len(docs)),
		RandomSample: len(docs) >= limit,
	}, nil
}

// buildSamplePipeline returns the MongoDB aggregation pipeline used when the
// collection total M exceeds the requested sample limit N:
// [{ $sample: { size: N } }].
func buildSamplePipeline(limit int) bson.A {
	return bson.A{
		bson.D{{Key: "$sample", Value: bson.D{{Key: "size", Value: limit}}}},
	}
}

func runSampleAggregate(ctx context.Context, coll *mongo.Collection, limit int) ([]bson.D, error) {
	pipeline := buildSamplePipeline(limit)
	cur, err := coll.Aggregate(ctx, pipeline)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	return readCursorDocs(ctx, cur, limit)
}

func readCursorDocs(ctx context.Context, cur *mongo.Cursor, limit int) ([]bson.D, error) {
	docs := make([]bson.D, 0, min(limit, 128))
	for len(docs) < limit && cur.Next(ctx) {
		var doc bson.D
		if err := cur.Decode(&doc); err != nil {
			return nil, err
		}
		docs = append(docs, doc)
	}
	if err := cur.Err(); err != nil {
		return nil, err
	}
	return docs, nil
}

func (b *mongoInspectBackend) ListIndexes(ctx context.Context, dbName, collName string) ([]bson.D, error) {
	coll := b.eng.session.SiblingDB(dbName).Collection(collName)
	cur, err := coll.Indexes().List(ctx)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)

	var idxs []bson.D
	if err := cur.All(ctx, &idxs); err != nil {
		return nil, err
	}
	return idxs, nil
}

func (e *Engine) getInspectBackend() (InspectBackend, error) {
	if e.inspect != nil {
		return e.inspect, nil
	}
	if !e.session.Connected() {
		return nil, fmt.Errorf("not connected to a MongoDB server (--nodb mode)")
	}
	return &mongoInspectBackend{eng: e}, nil
}

func isMongoErrorCode(err error, code int32) bool {
	if err == nil {
		return false
	}
	var cmdErr mongo.CommandError
	if errors.As(err, &cmdErr) && cmdErr.Code == code {
		return true
	}
	var srvErr mongo.ServerError
	if errors.As(err, &srvErr) && srvErr.HasErrorCode(int(code)) {
		return true
	}
	return false
}

var mongoURIInErrRe = regexp.MustCompile(`mongodb(?:\+srv)?://[^\s"'<>]+`)

// sanitizeInspectError masks any credentials embedded in MongoDB URIs that
// might appear inside driver or server error messages.
func sanitizeInspectError(err error) string {
	if err == nil {
		return ""
	}
	return mongoURIInErrRe.ReplaceAllStringFunc(err.Error(), func(raw string) string {
		return config.RedactURI(raw)
	})
}

type describeCommand struct {
	collection string
	sampleSize int
}

// IsDescribeCommand reports whether a single statement's first non-comment token
// is DESCRIBE, DESC (followed by a collection identifier), or \d.
func IsDescribeCommand(stmt string) bool {
	_, matched, _ := parseDescribeCommand(stmt)
	return matched
}

// IsDescribeCommandStart reports whether stmt (at a statement boundary) begins
// with a DESCRIBE or DESC command without conflicting with JS expressions like
// `desc = 1`, `desc()`, or `desc.foo`. Used by REPL syntax highlighting.
func IsDescribeCommandStart(stmt string) bool {
	s := stripLeadingCommentsAndSpace(stmt)
	if s == "" {
		return false
	}
	word, rest := readLeadingWord(s)
	lower := strings.ToLower(word)
	if lower != "describe" && lower != "desc" {
		return false
	}
	if rest == "" {
		return lower == "describe"
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if !unicode.IsSpace(r) {
		return false
	}
	if lower == "desc" {
		trimmedHoriz := strings.TrimLeft(rest, " \t")
		if trimmedHoriz == "" || trimmedHoriz[0] == '\n' || trimmedHoriz[0] == '\r' {
			return false
		}
		if !startsCollectionIdent(trimmedHoriz) {
			return false
		}
		nextWord, afterNext := readLeadingWord(trimmedHoriz)
		if (nextWord == "in" || nextWord == "instanceof") && strings.TrimSpace(afterNext) != "" {
			return false
		}
		return true
	}
	trimmed := strings.TrimSpace(rest)
	if trimmed == "" || trimmed == ";" {
		return true
	}
	if !startsCollectionIdent(trimmed) {
		return false
	}
	nextWord, afterNext := readLeadingWord(trimmed)
	if (nextWord == "in" || nextWord == "instanceof") && strings.TrimSpace(afterNext) != "" {
		return false
	}
	return true
}

func parseDescribeCommand(input string) (describeCommand, bool, error) {
	s := stripLeadingCommentsAndSpace(input)
	if s == "" {
		return describeCommand{}, false, nil
	}

	// Handle \d / \D backslash meta-command.
	if len(s) >= 2 && s[0] == '\\' && (s[1] == 'd' || s[1] == 'D') {
		rest := s[2:]
		if rest != "" {
			r, _ := utf8.DecodeRuneInString(rest)
			if !unicode.IsSpace(r) && r != ';' {
				return describeCommand{}, false, nil
			}
		}
		cmd, err := parseDescribeArgs(rest, `\d`, true)
		return cmd, true, err
	}

	word, rest := readLeadingWord(s)
	lower := strings.ToLower(word)
	if lower != "describe" && lower != "desc" {
		return describeCommand{}, false, nil
	}

	// If immediately followed by non-whitespace punctuation (except ';'), this is
	// a JS expression such as `desc()`, `desc.x`, `desc=1`, `desc[0]`, etc.
	if rest != "" {
		r, _ := utf8.DecodeRuneInString(rest)
		if !unicode.IsSpace(r) && r != ';' {
			return describeCommand{}, false, nil
		}
	}

	if lower == "desc" {
		// Statement-level token rule: only `DESC <identifier>` (on the same line)
		// is recognized as a describe command so bare JS `desc`, `desc = 1`,
		// `desc()`, `desc + 1`, `desc in obj`, etc. are never misclassified.
		if rest == "" {
			return describeCommand{}, false, nil
		}
		trimmedHoriz := strings.TrimLeft(rest, " \t")
		if trimmedHoriz == "" || trimmedHoriz[0] == ';' || trimmedHoriz[0] == '\n' || trimmedHoriz[0] == '\r' {
			return describeCommand{}, false, nil
		}
		if !startsCollectionIdent(trimmedHoriz) {
			return describeCommand{}, false, nil
		}
		nextWord, afterNext := readLeadingWord(trimmedHoriz)
		if (nextWord == "in" || nextWord == "instanceof") && strings.TrimSpace(afterNext) != "" {
			return describeCommand{}, false, nil
		}
		cmd, err := parseDescribeArgs(trimmedHoriz, "DESC", false)
		return cmd, true, err
	}

	// DESCRIBE: guard against JS expressions with space before operator (`describe = 1`, `describe (x)`).
	trimmed := strings.TrimSpace(rest)
	if trimmed != "" && !strings.HasPrefix(trimmed, ";") && !startsCollectionIdent(trimmed) {
		return describeCommand{}, false, nil
	}
	nextWord, afterNext := readLeadingWord(trimmed)
	if (nextWord == "in" || nextWord == "instanceof") && strings.TrimSpace(afterNext) != "" {
		return describeCommand{}, false, nil
	}
	cmd, err := parseDescribeArgs(trimmed, "DESCRIBE", false)
	return cmd, true, err
}

func parseDescribeArgs(raw, verb string, allowBareLimit bool) (describeCommand, error) {
	usage := fmt.Sprintf("usage: %s <collection> [LIMIT <n>]", verb)
	if allowBareLimit {
		usage = fmt.Sprintf("usage: %s <collection> [n | LIMIT <n>]", verb)
	}

	s := trimTrailingSemicolonsAndSpace(raw)
	if s == "" {
		return describeCommand{}, errors.New(usage)
	}

	coll, rest, _, err := parseCollectionIdent(s)
	if err != nil {
		return describeCommand{}, err
	}
	if coll == "" {
		return describeCommand{}, errors.New(usage)
	}

	sampleSize := DefaultDescribeSampleSize
	rest = strings.TrimSpace(rest)
	if rest != "" {
		fields := strings.Fields(rest)
		switch {
		case len(fields) == 2 && (strings.EqualFold(fields[0], "LIMIT") || strings.EqualFold(fields[0], "SAMPLE")):
			n, convErr := parseDescribeLimit(fields[1])
			if convErr != nil {
				return describeCommand{}, convErr
			}
			sampleSize = n
		case allowBareLimit && len(fields) == 1:
			n, convErr := parseDescribeLimit(fields[0])
			if convErr != nil {
				return describeCommand{}, convErr
			}
			sampleSize = n
		default:
			return describeCommand{}, fmt.Errorf("unexpected arguments %q (%s)", rest, usage)
		}
	}

	return describeCommand{
		collection: coll,
		sampleSize: sampleSize,
	}, nil
}

func parseDescribeLimit(raw string) (int, error) {
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid LIMIT %q: expected an integer between 1 and %d", raw, MaxDescribeSampleSize)
	}
	if n < 1 || n > MaxDescribeSampleSize {
		return 0, fmt.Errorf("LIMIT %d out of range: must be between 1 and %d", n, MaxDescribeSampleSize)
	}
	return n, nil
}

// IsShowIndexesCommand reports whether stmt is a SHOW INDEXES / SHOW INDEX command.
func IsShowIndexesCommand(stmt string) bool {
	_, matched, _ := parseShowIndexesCommand(stmt)
	return matched
}

func parseShowIndexesCommand(input string) (collName string, matched bool, err error) {
	s := stripLeadingCommentsAndSpace(input)
	if s == "" {
		return "", false, nil
	}
	word, rest := readLeadingWord(s)
	if !strings.EqualFold(word, "show") {
		return "", false, nil
	}
	if rest == "" {
		return "", false, nil
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if !unicode.IsSpace(r) {
		return "", false, nil
	}
	rest = strings.TrimSpace(rest)
	target, afterTarget := readLeadingWord(rest)
	if !strings.EqualFold(target, "indexes") && !strings.EqualFold(target, "index") {
		return "", false, nil
	}
	if afterTarget != "" {
		r2, _ := utf8.DecodeRuneInString(afterTarget)
		if !unicode.IsSpace(r2) && r2 != ';' {
			return "", false, nil
		}
	}
	coll, parseErr := parseShowIndexesArgs(afterTarget)
	return coll, true, parseErr
}

func parseShowIndexesArgs(raw string) (string, error) {
	s := trimTrailingSemicolonsAndSpace(raw)
	if s == "" {
		return "", fmt.Errorf("usage: SHOW INDEXES [FROM|ON] <collection>")
	}

	// Optional unquoted FROM or ON keyword.
	if s[0] != '`' && s[0] != '"' {
		kw, afterKW := readLeadingWord(s)
		if strings.EqualFold(kw, "FROM") || strings.EqualFold(kw, "ON") {
			if afterKW == "" {
				return "", fmt.Errorf("usage: SHOW INDEXES [FROM|ON] <collection>")
			}
			r, _ := utf8.DecodeRuneInString(afterKW)
			if unicode.IsSpace(r) {
				s = strings.TrimSpace(afterKW)
			}
		}
	}

	if s == "" {
		return "", fmt.Errorf("usage: SHOW INDEXES [FROM|ON] <collection>")
	}

	coll, rest, _, err := parseCollectionIdent(s)
	if err != nil {
		return "", err
	}
	if coll == "" {
		return "", fmt.Errorf("usage: SHOW INDEXES [FROM|ON] <collection>")
	}
	rest = strings.TrimSpace(rest)
	if rest != "" {
		return "", fmt.Errorf("unexpected token %q (usage: SHOW INDEXES [FROM|ON] <collection>)", rest)
	}
	return coll, nil
}

func stripLeadingCommentsAndSpace(input string) string {
	s := strings.TrimSpace(input)
	for {
		if strings.HasPrefix(s, "--") {
			if idx := strings.IndexByte(s, '\n'); idx >= 0 {
				s = strings.TrimSpace(s[idx+1:])
				continue
			}
			return ""
		}
		if strings.HasPrefix(s, "/*") {
			if idx := strings.Index(s, "*/"); idx >= 0 {
				s = strings.TrimSpace(s[idx+2:])
				continue
			}
			return ""
		}
		break
	}
	return s
}

func trimTrailingSemicolonsAndSpace(s string) string {
	s = strings.TrimSpace(s)
	for strings.HasSuffix(s, ";") {
		s = strings.TrimSpace(strings.TrimSuffix(s, ";"))
	}
	return s
}

func readLeadingWord(s string) (word, rest string) {
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if i == 0 {
			if !(r == '_' || unicode.IsLetter(r)) {
				return "", s
			}
		} else {
			if !(r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
				break
			}
		}
		i += size
	}
	return s[:i], s[i:]
}

func startsCollectionIdent(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '`' || s[0] == '"' {
		return true
	}
	r, _ := utf8.DecodeRuneInString(s)
	return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// parseCollectionIdent parses an unquoted, backtick-quoted, or double-quoted
// collection identifier at the start of s and returns the unescaped name and
// the remaining unparsed suffix.
func parseCollectionIdent(s string) (name string, rest string, quoted bool, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", false, nil
	}
	if s[0] == '`' || s[0] == '"' {
		quote := s[0]
		var sb strings.Builder
		i := 1
		for i < len(s) {
			if s[i] == quote {
				if i+1 < len(s) && s[i+1] == quote {
					sb.WriteByte(quote)
					i += 2
					continue
				}
				val := sb.String()
				if val == "" {
					return "", "", true, fmt.Errorf("collection name cannot be empty")
				}
				rem := s[i+1:]
				if rem != "" {
					r, _ := utf8.DecodeRuneInString(rem)
					if !unicode.IsSpace(r) && r != ';' {
						return "", "", true, fmt.Errorf("unexpected character %q after quoted collection name", r)
					}
				}
				return val, rem, true, nil
			}
			sb.WriteByte(s[i])
			i++
		}
		return "", "", true, fmt.Errorf("unterminated quoted collection name")
	}

	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) || r == ';' {
			break
		}
		if !(r == '_' || r == '-' || r == '.' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return "", "", false, fmt.Errorf("invalid character %q in collection name", r)
		}
		i += size
	}
	if i == 0 {
		return "", s, false, nil
	}
	return s[:i], s[i:], false, nil
}

// renderStaticTable outputs a complete in-memory result set (such as DESCRIBE or
// SHOW INDEXES) according to the active \format / --json / \out settings without
// touching e.lastCursor or e.lastSQLCursor (preserving `it` pagination state).
//
// In structured formats (json/csv/tsv) or whenever \out file redirection is active,
// stdout / the output file contains only pure row data and any metadata lines in
// metaNotes are written exclusively to stderr.
func (e *Engine) renderStaticTable(docs []bson.D, columns []string, footer string, metaNotes []string) error {
	emitMetaToStderr := func() {
		for _, note := range metaNotes {
			if note != "" {
				fmt.Fprintln(e.errWriter(), note)
			}
		}
	}

	if e.isSQLJSONMode() {
		canonical := e.formatter.Mode == output.ModeCanonical
		jw := output.NewJSONStreamWriter(e.out, canonical)
		for _, doc := range docs {
			if err := jw.Write(doc); err != nil {
				return err
			}
		}
		if err := jw.Close(); err != nil {
			return err
		}
		emitMetaToStderr()
		return nil
	}

	switch e.sqlFormat {
	case "csv":
		cw := output.NewCSVStreamWriter(e.out, columns)
		for _, doc := range docs {
			if err := cw.Write(doc); err != nil {
				return err
			}
		}
		if err := cw.Close(); err != nil {
			return err
		}
		emitMetaToStderr()
		return nil
	case "tsv":
		tw := output.NewTSVStreamWriter(e.out, columns)
		for _, doc := range docs {
			if err := tw.Write(doc); err != nil {
				return err
			}
		}
		if err := tw.Close(); err != nil {
			return err
		}
		emitMetaToStderr()
		return nil
	case "markdown":
		fmt.Fprintln(e.out, output.FormatMarkdown(docs, columns))
		if e.outFile != nil {
			emitMetaToStderr()
		} else if footer != "" {
			fmt.Fprintln(e.out, footer)
		}
		return nil
	case "vertical":
		if e.outFile != nil {
			fmt.Fprintln(e.out, output.FormatVerticalWithFooter(docs, columns, 1, ""))
			emitMetaToStderr()
		} else {
			fmt.Fprintln(e.out, output.FormatVerticalWithFooter(docs, columns, 1, footer))
		}
		return nil
	default:
		if e.outFile != nil {
			fmt.Fprintln(e.out, strings.TrimSuffix(output.FormatTableWithFooter(docs, columns, ""), "\n"))
			emitMetaToStderr()
		} else {
			fmt.Fprintln(e.out, output.FormatTableWithFooter(docs, columns, footer))
		}
		return nil
	}
}

// renderEmptyInspectMessage emits a friendly empty-result message (exit code 0)
// while keeping structured formats (json/csv/tsv) and \out files clean.
func (e *Engine) renderEmptyInspectMessage(msg string) error {
	if e.isSQLJSONMode() {
		if _, err := fmt.Fprintln(e.out, "[]"); err != nil {
			return err
		}
		fmt.Fprintln(e.errWriter(), msg)
		return nil
	}
	if e.sqlFormat == "csv" || e.sqlFormat == "tsv" || e.outFile != nil {
		fmt.Fprintln(e.errWriter(), msg)
		return nil
	}
	_, err := fmt.Fprintln(e.out, msg)
	return err
}
