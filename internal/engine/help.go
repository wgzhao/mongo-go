package engine

import (
	"fmt"
	"sort"
	"strings"
)

type helpTopic struct {
	summary  string
	examples []string
}

var helpTopics = map[string]helpTopic{
	"sql": {
		summary: "Run SQL-like queries directly in the shell (compiled to MongoDB Find / Aggregation pipelines).\nSupports SELECT, WITH CTEs, subqueries, UNNEST, CASE WHEN, INSERT/ON CONFLICT, UPDATE, DELETE, and EXPLAIN.",
		examples: []string{
			"SELECT name, age FROM users WHERE age >= 25 ORDER BY age DESC LIMIT 10;",
			"EXPLAIN SELECT dept, COUNT(*) AS cnt FROM employees GROUP BY dept;",
		},
	},
	"find": {
		summary: "Query documents with find() / findOne() and chain cursor helpers such as sort, limit, skip, and project.",
		examples: []string{
			"db.users.find({ age: { $gte: 25 } }, { _id: 0, name: 1 }).sort({ age: -1 }).limit(10)",
			"db.users.findOne({ name: \"Alice\" })",
		},
	},
	"format": {
		summary: "Choose how SQL and query results are rendered, and optionally redirect output to a file.",
		examples: []string{
			"\\format json",
			"\\format csv",
		},
	},
	"crud": {
		summary: "Create, read, update, and delete documents with collection helpers.",
		examples: []string{
			"db.users.insertOne({ name: \"Alice\", age: 28 })",
			"db.users.updateOne({ name: \"Alice\" }, { $set: { age: 29 } })",
		},
	},
	"index": {
		summary: "Create, inspect, and drop collection indexes.",
		examples: []string{
			"db.users.createIndex({ name: 1 }, { unique: true })",
			"db.users.getIndexes()",
		},
	},
	"describe": {
		summary: "Profile a collection's schema (field types, presence, examples) or inspect its indexes.",
		examples: []string{
			"DESCRIBE users",
			"\\d users 200",
		},
	},
	"cluster": {
		summary: "Inspect replica set and sharded cluster topology.",
		examples: []string{
			"rs.status()",
			"sh.status()",
		},
	},
	"shell": {
		summary: "Shell navigation, database switching, profiles, history, and local helpers.",
		examples: []string{
			"show dbs",
			"use shop",
		},
	},
}

func sortedHelpTopics() []string {
	keys := make([]string, 0, len(helpTopics))
	for k := range helpTopics {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// parseHelpCommand recognizes help, help(), help("topic"), help('topic'), and
// help topic (case-insensitive topic) without swallowing JS identifiers such
// as helper() or helper variables.
func parseHelpCommand(line string) (topic string, matched bool, err error) {
	trimmed := strings.TrimSpace(line)
	for strings.HasSuffix(trimmed, ";") {
		trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, ";"))
	}
	if len(trimmed) < 4 || !strings.EqualFold(trimmed[:4], "help") {
		return "", false, nil
	}
	rest := trimmed[4:]
	if rest == "" {
		return "", true, nil
	}
	switch rest[0] {
	case ' ', '\t', '\n', '\r':
		inner := strings.TrimSpace(rest)
		if inner == "" {
			return "", true, nil
		}
		if inner[0] == '=' || inner[0] == '+' || inner[0] == '-' || inner[0] == '*' || inner[0] == '/' || inner[0] == '.' || inner[0] == '[' {
			return "", false, nil
		}
		if topic, ok := unquoteHelpTopic(inner); ok {
			return topic, true, nil
		}
		return inner, true, nil
	case '(':
		if !strings.HasSuffix(rest, ")") {
			return "", true, fmt.Errorf("invalid help call: expected help() or help(\"<topic>\")")
		}
		inner := strings.TrimSpace(rest[1 : len(rest)-1])
		if inner == "" {
			return "", true, nil
		}
		if topic, ok := unquoteHelpTopic(inner); ok {
			return topic, true, nil
		}
		if strings.ContainsAny(inner, ",()") {
			return "", true, fmt.Errorf("invalid help call: expected help() or help(\"<topic>\")")
		}
		return inner, true, nil
	default:
		return "", false, nil
	}
}

func unquoteHelpTopic(s string) (string, bool) {
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1], true
	}
	return "", false
}

func (e *Engine) printHelpTopic(topic string) error {
	t := strings.ToLower(strings.TrimSpace(topic))
	if t == "" {
		e.printHelp()
		return nil
	}
	entry, ok := helpTopics[t]
	if !ok {
		return fmt.Errorf("unknown help topic %q\nAvailable topics: %s", topic, strings.Join(sortedHelpTopics(), ", "))
	}
	fmt.Fprintf(e.baseOut, "Help: %s\n%s\n\nExamples:\n", t, entry.summary)
	for _, ex := range entry.examples {
		fmt.Fprintf(e.baseOut, "  %s\n", ex)
	}
	return nil
}
