package engine

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
	"github.com/wgzhao/mongo-go/internal/sql"
)

const (
	// DefaultDescribeSampleSize is the default document sample limit for DESCRIBE / DESC / \d.
	DefaultDescribeSampleSize = 20
	// MaxDescribeSampleSize is the maximum allowed explicit sample size (LIMIT n / SAMPLE n).
	MaxDescribeSampleSize = 10000
	// DefaultDescribeMaxTime caps execution time for DESCRIBE sampling queries
	// so profiling large collections cannot overload a MongoDB server.
	DefaultDescribeMaxTime = 5 * time.Second

	mongoErrCodeUnauthorized = 13
)

// InspectSampleResult holds documents sampled for DESCRIBE together with the
// collection total and which sampling strategy was used.
//
// TotalEstimated is true when TotalDocs came from MongoDB's EstimatedDocumentCount
// (an estimate that can be slightly low/approximate) or another non-exact source;
// the summary renders it as "~M". LatestSample is true when fast _id-descending
// sampling (find().sort({_id: -1}).limit(N)) was used. RandomSample is true when
// explicit MongoDB $sample random sampling was used. PartialScan is true when
// only a prefix of documents was scanned (e.g. M <= N fetched N+1 docs or fallback
// find().limit(N)), so "(full scan)" must not be claimed.
type InspectSampleResult struct {
	Docs           []bson.D
	TotalDocs      int64
	LatestSample   bool
	RandomSample   bool
	TotalEstimated bool
	PartialScan    bool
}

// InspectBackend abstracts MongoDB metadata & sampling queries so DESCRIBE and
// SHOW INDEXES can be deterministically tested via dependency injection.
type InspectBackend interface {
	CollectionExists(ctx context.Context, dbName, collName string) (exists bool, checked bool, err error)
	SampleDocuments(ctx context.Context, dbName, collName string, limit int, random bool) (InspectSampleResult, error)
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

// describeLatestSort is the sort specification used by default fast DESCRIBE
// sampling to read the newest documents via the built-in _id index.
var describeLatestSort = bson.D{{Key: "_id", Value: -1}}

// withDescribeSampleTimeout bounds DESCRIBE sampling queries to DefaultDescribeMaxTime
// (or the parent context's shorter deadline). MongoDB Go Driver v2 propagates context
// deadlines to the server as maxTimeMS via CSOT.
func withDescribeSampleTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, DefaultDescribeMaxTime)
}

func (b *mongoInspectBackend) SampleDocuments(ctx context.Context, dbName, collName string, limit int, random bool) (InspectSampleResult, error) {
	ctx, cancel := withDescribeSampleTimeout(ctx)
	defer cancel()

	coll := b.eng.session.SiblingDB(dbName).Collection(collName)

	// EstimatedDocumentCount is an estimate (from collection metadata), not an
	// exact count. Use it only to choose the sampling strategy; totals derived
	// from it are reported with "~" in the summary.
	total, countErr := coll.EstimatedDocumentCount(ctx)
	if countErr == nil {
		if !random && total <= int64(limit) {
			// Fetch one extra document beyond N so we can detect whether the
			// estimated count was low and the collection actually has > N docs.
			cur, err := coll.Find(ctx, bson.D{}, options.Find().SetLimit(int64(limit)+1))
			if err != nil {
				return InspectSampleResult{}, err
			}
			defer cur.Close(ctx)

			docs, err := readCursorDocs(ctx, cur, limit+1)
			if err != nil {
				return InspectSampleResult{}, err
			}
			return classifyFullScanResult(docs, limit, total), nil
		}

		if random {
			docs, err := runSampleAggregate(ctx, coll, limit)
			if err != nil {
				return InspectSampleResult{}, err
			}
			if int64(len(docs)) > total {
				total = int64(len(docs))
			}
			return InspectSampleResult{
				Docs:           docs,
				TotalDocs:      total,
				RandomSample:   true,
				TotalEstimated: true,
			}, nil
		}

		// Fast default path for large collections (M > N): read the latest N
		// documents using the mandatory _id index in reverse order, avoiding
		// expensive $sample scans on large collections.
		docs, usedLatest, err := runFastSampleFind(ctx, coll, limit)
		if err != nil {
			return InspectSampleResult{}, err
		}
		if int64(len(docs)) > total {
			total = int64(len(docs))
		}
		return InspectSampleResult{
			Docs:           docs,
			TotalDocs:      total,
			LatestSample:   usedLatest,
			PartialScan:    !usedLatest,
			TotalEstimated: true,
		}, nil
	}

	// Propagate context cancellation/timeout or authorization failures immediately.
	if ctx.Err() != nil || isMongoErrorCode(countErr, mongoErrCodeUnauthorized) {
		return InspectSampleResult{}, countErr
	}

	// Fallback (e.g. MongoDB views that do not support estimatedDocumentCount):
	// honor explicit SAMPLE with $sample; otherwise use a bounded Find().Limit(N+1)
	// so views do not trigger an unindexed sort or $sample scan by default.
	if random {
		docs, err := runSampleAggregate(ctx, coll, limit)
		if err != nil {
			return InspectSampleResult{}, err
		}
		return InspectSampleResult{
			Docs:           docs,
			TotalDocs:      int64(len(docs)),
			RandomSample:   len(docs) >= limit,
			TotalEstimated: len(docs) >= limit,
		}, nil
	}

	cur, err := coll.Find(ctx, bson.D{}, options.Find().SetLimit(int64(limit)+1))
	if err != nil {
		return InspectSampleResult{}, err
	}
	defer cur.Close(ctx)
	docs, err := readCursorDocs(ctx, cur, limit+1)
	if err != nil {
		return InspectSampleResult{}, err
	}
	return classifyFullScanResult(docs, limit, int64(len(docs))), nil
}

func runFastSampleFind(ctx context.Context, coll *mongo.Collection, limit int) (docs []bson.D, usedLatest bool, err error) {
	cur, err := coll.Find(ctx, bson.D{}, options.Find().SetSort(describeLatestSort).SetLimit(int64(limit)))
	if err == nil {
		defer cur.Close(ctx)
		docs, err = readCursorDocs(ctx, cur, limit)
		if err == nil {
			return docs, true, nil
		}
	}
	if ctx.Err() != nil || isMongoErrorCode(err, mongoErrCodeUnauthorized) || isNamespaceNotFound(err) {
		return nil, false, err
	}

	// Fallback when sorting by _id is unsupported or fails (e.g. views or
	// collections without a standard _id index): read the first N documents.
	cur2, err2 := coll.Find(ctx, bson.D{}, options.Find().SetLimit(int64(limit)))
	if err2 != nil {
		return nil, false, err2
	}
	defer cur2.Close(ctx)
	docs, err2 = readCursorDocs(ctx, cur2, limit)
	if err2 != nil {
		return nil, false, err2
	}
	return docs, false, nil
}

// classifyFullScanResult interprets documents fetched with a Find limit of
// limit+1 for the M <= N branch.
//
//   - If at most limit docs were returned, the cursor was exhausted and we know
//     the exact document count; the result is a true full scan with an exact
//     total (no "~").
//   - If limit+1 docs were returned, the collection actually has > N documents
//     (EstimatedDocumentCount was too low). Only the first N docs are profiled,
//     the result is marked PartialScan (never labeled full scan), and TotalDocs
//     keeps the estimated "~M" marker while never being lower than N.
func classifyFullScanResult(docs []bson.D, limit int, estimatedTotal int64) InspectSampleResult {
	if len(docs) > limit {
		trimmed := docs[:limit]
		total := estimatedTotal
		if total < int64(len(docs)) {
			total = int64(len(docs))
		}
		if total < int64(limit) {
			total = int64(limit)
		}
		return InspectSampleResult{
			Docs:           trimmed,
			TotalDocs:      total,
			RandomSample:   false,
			TotalEstimated: true,
			PartialScan:    true,
		}
	}
	return InspectSampleResult{
		Docs:           docs,
		TotalDocs:      int64(len(docs)),
		RandomSample:   false,
		TotalEstimated: false,
		PartialScan:    false,
	}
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

const (
	describeUsageHint    = "usage: DESCRIBE <collection> [LIMIT <1-10000>] or \\d <coll> [n]"
	showIndexesUsageHint = "usage: SHOW INDEXES [FROM|ON] <collection>"
)

// inspectSyntaxError is a command syntax/usage error with a 1-based source
// position (computed after skipping leading whitespace and comments), a clear
// message, and a "hint: usage: ..." repair suggestion.
type inspectSyntaxError struct {
	line       int
	column     int
	msg        string
	near       string
	hint       string
	missingArg bool
}

func (e *inspectSyntaxError) Error() string {
	if e.hint != "" {
		return fmt.Sprintf("SQL syntax error at line %d, column %d: %s\nnear: %s\nhint: %s", e.line, e.column, e.msg, e.near, e.hint)
	}
	return fmt.Sprintf("SQL syntax error at line %d, column %d: %s\nnear: %s", e.line, e.column, e.msg, e.near)
}

func newInspectSyntaxError(input string, offset int, msg, hint string) error {
	line, column := lineColumnAt(input, offset)
	return &inspectSyntaxError{line: line, column: column, msg: msg, near: sql.NearSnippet(input, offset), hint: hint}
}

func newInspectMissingArgError(input string, offset int, msg, hint string) error {
	line, column := lineColumnAt(input, offset)
	return &inspectSyntaxError{line: line, column: column, msg: msg, near: sql.NearSnippet(input, offset), hint: hint, missingArg: true}
}

// lineColumnAt converts a byte offset in input into a 1-based line and rune
// column. It is always called with offsets relative to the original input
// (after skipping leading whitespace/comments), so positions are accurate.
func lineColumnAt(input string, offset int) (line, column int) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(input) {
		offset = len(input)
	}
	line, column = 1, 1
	for i := 0; i < offset; {
		r, size := utf8.DecodeRuneInString(input[i:])
		if r == '\n' {
			line++
			column = 1
		} else if r != '\r' {
			column++
		}
		i += size
	}
	return line, column
}

func trimLeftSpaceOffset(s string) (trimmed string, removed int) {
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += size
	}
	return s[i:], i
}

type fieldSpan struct {
	text   string
	offset int
}

func splitFieldsWithOffsets(s string) []fieldSpan {
	var fields []fieldSpan
	i := 0
	for i < len(s) {
		for i < len(s) {
			r, size := utf8.DecodeRuneInString(s[i:])
			if !unicode.IsSpace(r) {
				break
			}
			i += size
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) {
			r, size := utf8.DecodeRuneInString(s[i:])
			if unicode.IsSpace(r) {
				break
			}
			i += size
		}
		fields = append(fields, fieldSpan{text: s[start:i], offset: start})
	}
	return fields
}

// isOnlySemicolonsSpaceAndComments reports whether s contains nothing besides
// whitespace, ';', and SQL-style comments (-- line comments, /* ... */ block
// comments). Used to detect bare DESCRIBE/DESC statements that end with an
// optional semicolon/trailing comment but have no collection argument.
func isOnlySemicolonsSpaceAndComments(s string) bool {
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) || r == ';' {
			i += size
			continue
		}
		if strings.HasPrefix(s[i:], "--") {
			if idx := strings.IndexByte(s[i:], '\n'); idx >= 0 {
				i += idx + 1
				continue
			}
			return true
		}
		if strings.HasPrefix(s[i:], "/*") {
			if idx := strings.Index(s[i+2:], "*/"); idx >= 0 {
				i += 2 + idx + 2
				continue
			}
			return true
		}
		return false
	}
	return true
}

type inspectArgError struct {
	offset  int
	msg     string
	missing bool
}

type inspectCollectionError struct {
	offset int
	msg    string
}

type describeCommand struct {
	collection string
	sampleSize int
	random     bool
}

// IsDescribeCommand reports whether a single statement's first non-comment token
// is DESCRIBE, DESC (optionally followed by a collection identifier), or \d.
func IsDescribeCommand(stmt string) bool {
	_, matched, _ := parseDescribeCommand(stmt)
	return matched
}

// isBareDescribeMissingArg reports whether stmt is a bare DESCRIBE/DESC command
// statement (any case) with no collection argument. It is used by multi-statement
// routing so lines like `var desc = 1; desc` still execute as JavaScript instead
// of splitting on the trailing bare identifier.
func isBareDescribeMissingArg(stmt string) bool {
	_, matched, err := parseDescribeCommand(stmt)
	if !matched || err == nil {
		return false
	}
	var se *inspectSyntaxError
	return errors.As(err, &se) && se.missingArg
}

// IsDescribeCommandStart reports whether stmt (at a statement boundary) begins
// with a DESCRIBE or DESC command without conflicting with JS expressions like
// `desc = 1`, `desc()`, or `desc.foo`. Used by REPL syntax highlighting.
func IsDescribeCommandStart(stmt string) bool {
	return IsDescribeCommand(stmt)
}

// parseDescribeCommand recognizes DESCRIBE / DESC / \d commands at the start of
// a single statement (after skipping leading whitespace and comments).
//
// Statement-level rule: the first non-comment token must be DESCRIBE, DESC (any
// case), or \d. A bare DESC/DESCRIBE/\d statement (trailing ';', whitespace, or
// comments only) is reported as a missing-collection usage error with line/column
// and hint. JS expressions such as `desc = 1`, `desc()`, `desc.x`, `var desc = 1`,
// `print(desc)`, and `db.desc.find()` are deliberately not matched.
func parseDescribeCommand(input string) (describeCommand, bool, error) {
	s, base := stripLeadingCommentsAndSpaceOffset(input)
	if s == "" {
		return describeCommand{}, false, nil
	}
	failMissing := func(msg string) (describeCommand, bool, error) {
		return describeCommand{}, true, newInspectMissingArgError(input, base, msg, describeUsageHint)
	}
	failAt := func(offset int, msg string) (describeCommand, bool, error) {
		return describeCommand{}, true, newInspectSyntaxError(input, base+offset, msg, describeUsageHint)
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
		if isOnlySemicolonsSpaceAndComments(rest) {
			return failMissing("missing collection name")
		}
		cmd, argErr := parseDescribeArgs(rest, true)
		if argErr != nil {
			if argErr.missing {
				return failMissing(argErr.msg)
			}
			return failAt(2+argErr.offset, argErr.msg)
		}
		return cmd, true, nil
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

	// Bare DESC/DESCRIBE (any case; trailing ';', whitespace, or comments only)
	// is a missing-collection usage error rather than a JS ReferenceError.
	if isOnlySemicolonsSpaceAndComments(rest) {
		return failMissing("missing collection name")
	}

	trimmedLeft, leftRemoved := trimLeftSpaceOffset(rest)
	wordEnd := len(word)

	if lower == "desc" {
		// Statement-level token rule: only `DESC <identifier>` (same line) is a
		// valid describe command so JS like `desc = 1`, `desc + 1`, `desc in obj`,
		// `desc()` (guarded above) stays with the JS engine.
		if trimmedLeft == "" || trimmedLeft[0] == '\n' || trimmedLeft[0] == '\r' || !startsCollectionIdent(trimmedLeft) {
			return describeCommand{}, false, nil
		}
		nextWord, afterNext := readLeadingWord(trimmedLeft)
		if (nextWord == "in" || nextWord == "instanceof") && strings.TrimSpace(afterNext) != "" {
			return describeCommand{}, false, nil
		}
		cmd, argErr := parseDescribeArgs(trimmedLeft, false)
		if argErr != nil {
			if argErr.missing {
				return failMissing(argErr.msg)
			}
			return failAt(wordEnd+leftRemoved+argErr.offset, argErr.msg)
		}
		return cmd, true, nil
	}

	// DESCRIBE: guard against JS expressions with space before operator
	// (`describe = 1`, `describe (x)`).
	if !startsCollectionIdent(trimmedLeft) {
		return describeCommand{}, false, nil
	}
	nextWord, afterNext := readLeadingWord(trimmedLeft)
	if (nextWord == "in" || nextWord == "instanceof") && strings.TrimSpace(afterNext) != "" {
		return describeCommand{}, false, nil
	}
	cmd, argErr := parseDescribeArgs(trimmedLeft, false)
	if argErr != nil {
		if argErr.missing {
			return failMissing(argErr.msg)
		}
		return failAt(wordEnd+leftRemoved+argErr.offset, argErr.msg)
	}
	return cmd, true, nil
}

func parseDescribeArgs(raw string, allowBareLimit bool) (describeCommand, *inspectArgError) {
	trimmedLeft, lead := trimLeftSpaceOffset(raw)
	s := trimTrailingSemicolonsAndSpace(trimmedLeft)
	if s == "" {
		return describeCommand{}, &inspectArgError{offset: lead, msg: "missing collection name", missing: true}
	}

	coll, rest, _, cerr := parseCollectionIdentAt(s)
	if cerr != nil {
		return describeCommand{}, &inspectArgError{offset: lead + cerr.offset, msg: cerr.msg}
	}
	if coll == "" {
		return describeCommand{}, &inspectArgError{offset: lead, msg: "missing collection name", missing: true}
	}

	restStart := lead + (len(s) - len(rest))
	fields := splitFieldsWithOffsets(rest)
	if len(fields) == 0 {
		return describeCommand{collection: coll, sampleSize: DefaultDescribeSampleSize}, nil
	}

	sampleSize := DefaultDescribeSampleSize
	random := false
	switch {
	case strings.EqualFold(fields[0].text, "LIMIT"):
		if len(fields) == 1 {
			return describeCommand{}, &inspectArgError{
				offset: restStart + fields[0].offset,
				msg:    fmt.Sprintf("LIMIT requires an integer between 1 and %d", MaxDescribeSampleSize),
			}
		}
		if len(fields) > 2 {
			return describeCommand{}, &inspectArgError{
				offset: restStart + fields[2].offset,
				msg:    fmt.Sprintf("unexpected argument %q after LIMIT", fields[2].text),
			}
		}
		n, convErr := parseDescribeLimit(fields[1].text)
		if convErr != nil {
			return describeCommand{}, &inspectArgError{offset: restStart + fields[1].offset, msg: convErr.Error()}
		}
		sampleSize = n
	case strings.EqualFold(fields[0].text, "SAMPLE"):
		random = true
		if len(fields) == 2 {
			n, convErr := parseDescribeLimit(fields[1].text)
			if convErr != nil {
				return describeCommand{}, &inspectArgError{offset: restStart + fields[1].offset, msg: convErr.Error()}
			}
			sampleSize = n
		} else if len(fields) > 2 {
			return describeCommand{}, &inspectArgError{
				offset: restStart + fields[2].offset,
				msg:    fmt.Sprintf("unexpected argument %q after SAMPLE", fields[2].text),
			}
		}
	case allowBareLimit && len(fields) == 1:
		n, convErr := parseDescribeLimit(fields[0].text)
		if convErr != nil {
			return describeCommand{}, &inspectArgError{offset: restStart + fields[0].offset, msg: convErr.Error()}
		}
		sampleSize = n
	default:
		texts := make([]string, len(fields))
		for i, f := range fields {
			texts[i] = f.text
		}
		msg := fmt.Sprintf("unexpected arguments %q", strings.Join(texts, " "))
		if len(fields) == 1 {
			msg = fmt.Sprintf("unexpected argument %q", fields[0].text)
		}
		return describeCommand{}, &inspectArgError{offset: restStart + fields[0].offset, msg: msg}
	}

	return describeCommand{
		collection: coll,
		sampleSize: sampleSize,
		random:     random,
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
	s, base := stripLeadingCommentsAndSpaceOffset(input)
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
	restTrim, restLead := trimLeftSpaceOffset(rest)
	target, afterTarget := readLeadingWord(restTrim)
	if !strings.EqualFold(target, "indexes") && !strings.EqualFold(target, "index") {
		return "", false, nil
	}
	if afterTarget != "" {
		r2, _ := utf8.DecodeRuneInString(afterTarget)
		if !unicode.IsSpace(r2) && r2 != ';' {
			return "", false, nil
		}
	}
	argBase := base + len(word) + restLead + len(target)
	coll, argErr := parseShowIndexesArgs(afterTarget)
	if argErr != nil {
		if argErr.missing {
			return "", true, newInspectMissingArgError(input, base, argErr.msg, showIndexesUsageHint)
		}
		return "", true, newInspectSyntaxError(input, argBase+argErr.offset, argErr.msg, showIndexesUsageHint)
	}
	return coll, true, nil
}

func parseShowIndexesArgs(raw string) (string, *inspectArgError) {
	trimmedLeft, lead := trimLeftSpaceOffset(raw)
	s := trimTrailingSemicolonsAndSpace(trimmedLeft)
	if s == "" {
		return "", &inspectArgError{offset: lead, msg: "missing collection name", missing: true}
	}
	sOffset := lead

	// Optional unquoted FROM or ON keyword.
	if s[0] != '`' && s[0] != '"' {
		kw, afterKW := readLeadingWord(s)
		if strings.EqualFold(kw, "FROM") || strings.EqualFold(kw, "ON") {
			if afterKW == "" {
				return "", &inspectArgError{offset: lead, msg: "missing collection name", missing: true}
			}
			r, _ := utf8.DecodeRuneInString(afterKW)
			if unicode.IsSpace(r) {
				afterTrim, afterLead := trimLeftSpaceOffset(afterKW)
				if trimTrailingSemicolonsAndSpace(afterTrim) == "" {
					return "", &inspectArgError{offset: lead, msg: "missing collection name", missing: true}
				}
				sOffset += len(kw) + afterLead
				s = trimTrailingSemicolonsAndSpace(afterTrim)
			}
		}
	}

	if s == "" {
		return "", &inspectArgError{offset: sOffset, msg: "missing collection name", missing: true}
	}

	coll, rest, _, cerr := parseCollectionIdentAt(s)
	if cerr != nil {
		return "", &inspectArgError{offset: sOffset + cerr.offset, msg: cerr.msg}
	}
	if coll == "" {
		return "", &inspectArgError{offset: sOffset, msg: "missing collection name", missing: true}
	}
	restTrimmed := strings.TrimSpace(rest)
	if restTrimmed != "" {
		_, restLead := trimLeftSpaceOffset(rest)
		restStart := sOffset + (len(s) - len(rest))
		return "", &inspectArgError{
			offset: restStart + restLead,
			msg:    fmt.Sprintf("unexpected token %q", restTrimmed),
		}
	}
	return coll, nil
}

// stripLeadingCommentsAndSpaceOffset skips leading whitespace and SQL comments
// and returns the remaining suffix together with its byte offset in input.
func stripLeadingCommentsAndSpaceOffset(input string) (string, int) {
	i := 0
	for i < len(input) {
		r, size := utf8.DecodeRuneInString(input[i:])
		if unicode.IsSpace(r) {
			i += size
			continue
		}
		if strings.HasPrefix(input[i:], "--") {
			if idx := strings.IndexByte(input[i:], '\n'); idx >= 0 {
				i += idx + 1
				continue
			}
			return "", len(input)
		}
		if strings.HasPrefix(input[i:], "/*") {
			if idx := strings.Index(input[i+2:], "*/"); idx >= 0 {
				i += 2 + idx + 2
				continue
			}
			return "", len(input)
		}
		break
	}
	return input[i:], i
}

func stripLeadingCommentsAndSpace(input string) string {
	s, _ := stripLeadingCommentsAndSpaceOffset(input)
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

// parseCollectionIdentAt parses an unquoted, backtick-quoted, or double-quoted
// collection identifier at the start of s and returns the unescaped name, the
// remaining suffix, and error offsets relative to s.
func parseCollectionIdentAt(s string) (name string, rest string, quoted bool, cerr *inspectCollectionError) {
	_, lead := trimLeftSpaceOffset(s)
	if len(s) == 0 {
		return "", "", false, nil
	}
	if lead == len(s) {
		return "", "", false, nil
	}
	if s[lead] == '`' || s[lead] == '"' {
		quote := s[lead]
		var sb strings.Builder
		i := lead + 1
		for i < len(s) {
			if s[i] == quote {
				if i+1 < len(s) && s[i+1] == quote {
					sb.WriteByte(quote)
					i += 2
					continue
				}
				val := sb.String()
				if val == "" {
					return "", "", true, &inspectCollectionError{offset: lead, msg: "collection name cannot be empty"}
				}
				rem := s[i+1:]
				if rem != "" {
					r, _ := utf8.DecodeRuneInString(rem)
					if !unicode.IsSpace(r) && r != ';' {
						return "", "", true, &inspectCollectionError{
							offset: i + 1,
							msg:    fmt.Sprintf("unexpected character %q after quoted collection name", r),
						}
					}
				}
				return val, rem, true, nil
			}
			sb.WriteByte(s[i])
			i++
		}
		return "", "", true, &inspectCollectionError{offset: lead, msg: "unterminated quoted collection name"}
	}

	i := lead
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) || r == ';' {
			break
		}
		if !(r == '_' || r == '-' || r == '.' || r == '$' || unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return "", "", false, &inspectCollectionError{
				offset: i,
				msg:    fmt.Sprintf("invalid character %q in collection name", r),
			}
		}
		i += size
	}
	if i == lead {
		return "", s[lead:], false, nil
	}
	return s[lead:i], s[i:], false, nil
}

// parseCollectionIdent parses an unquoted, backtick-quoted, or double-quoted
// collection identifier at the start of s and returns the unescaped name and
// the remaining unparsed suffix.
func parseCollectionIdent(s string) (name string, rest string, quoted bool, err error) {
	name, rest, quoted, cerr := parseCollectionIdentAt(s)
	if cerr != nil {
		return "", "", quoted, errors.New(cerr.msg)
	}
	return name, rest, quoted, nil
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
