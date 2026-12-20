package engine

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/dop251/goja"

	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/sql"
)

var (
	collectionMethods = []string{
		"find", "findOne", "insertOne", "insertMany", "insert", "save",
		"updateOne", "updateMany", "update", "replaceOne",
		"deleteOne", "deleteMany", "remove", "bulkWrite",
		"initializeOrderedBulkOp", "initializeUnorderedBulkOp",
		"findOneAndUpdate", "findOneAndReplace", "findOneAndDelete",
		"countDocuments", "count", "estimatedDocumentCount", "distinct", "aggregate", "mapReduce",
		"createIndex", "createIndexes", "getIndexes", "dropIndex", "dropIndexes",
		"drop", "stats", "dataSize", "storageSize", "totalIndexSize",
		"totalSize", "isCapped", "validate", "renameCollection",
		"getName", "getFullName",
	}
	dbMethods = []string{
		"getName", "toString", "getSiblingDB", "getCollection", "getCollectionNames",
		"getCollectionInfos", "createCollection", "createView", "dropDatabase",
		"runCommand", "adminCommand", "stats", "version",
		"serverStatus", "hostInfo", "hello", "currentOp", "killOp",
		"getProfilingStatus", "setProfilingLevel", "getUsers", "createUser", "dropUser",
	}
	cursorMethods = []string{
		"sort", "limit", "skip", "projection", "batchSize", "hint", "comment",
		"maxTimeMS", "pretty", "toArray", "count", "hasNext", "next",
		"forEach", "map", "close", "isClosed", "explain",
	}
	rsMethods = []string{"status", "conf", "hello", "isMaster"}
	shMethods = []string{"status", "getBalancerState", "isBalancerRunning"}

	unsupportedMethods = map[string]string{
		"watch":             "change streams are not available; use db.runCommand({...}) or poll a collection instead",
		"getMongo":          "getMongo() is not available; use db.runCommand(...) for raw commands and db/rs/sh helpers instead",
		"startSession":      "sessions and transactions are not available; each operation runs directly; use db.runCommand(...) instead",
		"startTransaction":  "transactions are not available; use db.runCommand(...) instead",
		"commitTransaction": "transactions are not available; use db.runCommand(...) instead",
		"abortTransaction":  "transactions are not available; use db.runCommand(...) instead",
		"endSession":        "sessions are not available; each operation runs directly; use db.runCommand(...) instead",
		"withTransaction":   "transactions are not available; use db.runCommand(...) instead",
		"GridFSBucket":      "GridFS is not available; use the fs.files and fs.chunks collections or db.runCommand(...) instead",
		"GridFS":            "GridFS is not available; use the fs.files and fs.chunks collections or db.runCommand(...) instead",
	}

	unsupportedGlobals = map[string]bool{
		"startSession": true, "Mongo": true, "GridFSBucket": true, "GridFS": true,
		"GridFSFile": true, "connect": true, "startTransaction": true,
	}

	noMemberRe   = regexp.MustCompile(`has no member '([^']+)'`)
	notDefinedRe = regexp.MustCompile(`^ReferenceError: ([A-Za-z_$][\w$]*) is not defined`)
)

// sanitizeEngineError redacts credentials from driver/Goja error text while
// leaving structured SQL syntax errors (which contain no secrets) untouched.
func sanitizeEngineError(err error) error {
	if err == nil {
		return nil
	}
	var se *sql.SyntaxError
	if errors.As(err, &se) {
		return err
	}
	msg := config.RedactText(err.Error())
	if msg == err.Error() {
		return err
	}
	if IsSecurityError(err) {
		return &SecurityError{Msg: msg}
	}
	return errors.New(msg)
}

// enrichJSError converts raw Goja "has no member" / "not a function" errors for
// db/collection/cursor/rs/sh calls into actionable guidance: did-you-mean for
// near method names, "not supported yet" plus alternatives for common mongosh
// APIs, or a candidate list with db.runCommand(...). Custom properties are not
// affected because no object is altered here; only raised errors are rewritten.
func enrichJSError(err error, source string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if !strings.Contains(msg, "TypeError:") && !strings.Contains(msg, "ReferenceError:") {
		return err
	}
	valueMsg := msg
	var ex *goja.Exception
	if errors.As(err, &ex) {
		if v := ex.Value(); v != nil {
			valueMsg = v.String()
		}
	}

	// Only rewrite missing-method / non-callable / undefined-global errors;
	// ordinary TypeErrors from method implementations must pass through intact.
	isMissingMethod := strings.Contains(valueMsg, "has no member") ||
		strings.Contains(valueMsg, "is not a function") ||
		strings.HasPrefix(valueMsg, "TypeError: Not a function")

	// ReferenceError for unsupported globals (e.g. startSession()).
	if m := notDefinedRe.FindStringSubmatch(valueMsg); m != nil {
		if unsupportedGlobals[m[1]] {
			return errors.New(formatUnsupported("", m[1]))
		}
		return err
	}
	if !isMissingMethod {
		return err
	}

	member := ""
	if m := noMemberRe.FindStringSubmatch(valueMsg); m != nil {
		member = m[1]
	}
	expr, callMethod := extractCallSite(source, member)
	if member == "" {
		member = callMethod
	}
	if member == "" {
		return err
	}
	if expr == "" {
		expr = rootExprFor(source, member)
	}
	if expr == "" {
		if unsupportedMethods[member] != "" {
			return errors.New(formatUnsupported("", member))
		}
		return err
	}

	kind := classifyReceiver(expr)
	display := expr + "." + member
	if callMethod != "" {
		display = expr + "." + callMethod
	}

	if hint, ok := unsupportedMethods[member]; ok {
		return errors.New(formatUnsupportedDisplay(display, hint))
	}

	var candidates []string
	switch kind {
	case "collection":
		candidates = collectionMethods
	case "db":
		candidates = dbMethods
	case "cursor":
		candidates = cursorMethods
	case "rs":
		candidates = rsMethods
	case "sh":
		candidates = shMethods
	}
	if len(candidates) > 0 {
		if sug := suggestMethod(member, candidates); sug != "" {
			return fmt.Errorf("TypeError: %s is not a function. Did you mean %s?", display, sug)
		}
		sorted := append([]string(nil), candidates...)
		sort.Strings(sorted)
		label := kind
		if kind == "db" {
			label = "db"
		}
		return fmt.Errorf("TypeError: %s is not a function. Available %s methods: %s; or use db.runCommand(...) for raw commands.",
			display, label, strings.Join(sorted, ", "))
	}
	return fmt.Errorf("TypeError: %s is not a function. Use db.runCommand(...) for raw commands.", display)
}

func formatUnsupported(display, method string) string {
	if display == "" {
		display = method
	}
	hint := unsupportedMethods[method]
	if hint == "" {
		hint = "use db.runCommand(...) instead"
	}
	return formatUnsupportedDisplay(display, hint)
}

func formatUnsupportedDisplay(display, hint string) string {
	return fmt.Sprintf("TypeError: %s is not supported yet (暂不支持); %s", display, hint)
}

func suggestMethod(got string, candidates []string) string {
	lower := strings.ToLower(got)
	for _, c := range candidates {
		if strings.ToLower(c) == lower {
			if c == got {
				return ""
			}
			return c
		}
	}
	best := ""
	bestDist := 3
	sorted := append([]string(nil), candidates...)
	sort.Strings(sorted)
	for _, c := range sorted {
		if strings.EqualFold(c, got) {
			continue
		}
		d := sql.DamerauLevenshtein(got, c)
		if d <= 2 && d < bestDist {
			bestDist = d
			best = c
		}
	}
	return best
}

// extractCallSite finds "<receiver>.<method>(" in source, preferring member
// when supplied by the Goja error message. It returns the receiver expression
// before the dot and the called method name.
func extractCallSite(source, member string) (expr, method string) {
	// Try member-specific search first.
	if member != "" {
		re := regexp.MustCompile(`\.\s*` + regexp.QuoteMeta(member) + `\s*\(`)
		locs := re.FindAllStringIndex(source, -1)
		for i := len(locs) - 1; i >= 0; i-- {
			loc := locs[i]
			prefix := strings.TrimSpace(source[:loc[0]])
			if e := trailingReceiver(prefix); e != "" {
				return e, member
			}
		}
	}
	// Fallback: any db./rs./sh. call chain followed by a paren.
	re := regexp.MustCompile(`((?:db|rs|sh)(?:\.[A-Za-z_$][\w$]*(?:\s*\([^()]*\))?)*)\.\s*([A-Za-z_$][\w$]*)\s*\(`)
	matches := re.FindAllStringSubmatch(source, -1)
	if len(matches) > 0 {
		m := matches[0]
		return m[1], m[2]
	}
	return "", ""
}

func trailingReceiver(prefix string) string {
	// Walk backwards over a member/call chain ending at prefix's end.
	i := len(prefix)
	end := i
	// Optional whitespace between chain and dot already trimmed.
	for i > 0 {
		r := prefix[i-1]
		if r == ')' {
			// Skip balanced parens backwards.
			depth := 0
			for i > 0 {
				i--
				switch prefix[i] {
				case ')':
					depth++
				case '(':
					depth--
				}
				if depth == 0 {
					goto afterParen
				}
			}
			break
		afterParen:
			// Skip optional [..] similar simple.
			for i > 0 && (prefix[i-1] == ' ' || prefix[i-1] == '\t') {
				i--
			}
			if i > 0 && prefix[i-1] == ']' {
				depth := 0
				for i > 0 {
					i--
					switch prefix[i] {
					case ']':
						depth++
					case '[':
						depth--
					}
					if depth == 0 {
						break
					}
				}
			}
			continue
		}
		if isReceiverPart(r) {
			i--
			continue
		}
		break
	}
	expr := strings.TrimSpace(prefix[i:end])
	if expr == "" {
		return ""
	}
	// Ensure chain starts at a valid identifier boundary.
	if i > 0 && isReceiverPart(prefix[i-1]) {
		return ""
	}
	return expr
}

func isReceiverPart(r byte) bool {
	return r == '_' || r == '$' || r == '.' ||
		(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
}

func rootExprFor(source, member string) string {
	re := regexp.MustCompile(`((?:db|rs|sh)(?:\.[A-Za-z_$][\w$]*)*)\.\s*` + regexp.QuoteMeta(member) + `\s*\(`)
	if m := re.FindStringSubmatch(source); m != nil {
		return m[1]
	}
	return ""
}

func classifyReceiver(expr string) string {
	e := strings.TrimSpace(expr)
	switch {
	case e == "rs" || strings.HasPrefix(e, "rs."):
		if strings.Contains(e, "(") || strings.Count(e, ".") > 1 {
			return "cursor"
		}
		return "rs"
	case e == "sh" || strings.HasPrefix(e, "sh."):
		if strings.Contains(e, "(") || strings.Count(e, ".") > 1 {
			return "cursor"
		}
		return "sh"
	case e == "db":
		return "db"
	case strings.HasPrefix(e, "db."):
		if strings.Contains(e, "(") {
			return "cursor"
		}
		// db.coll or db.coll.sub.name: two segments after db is a collection's method.
		if strings.Count(e, ".") == 1 {
			return "collection"
		}
		// db.a.b.method could be sub-document; give collection candidates anyway.
		return "collection"
	}
	return "collection"
}
