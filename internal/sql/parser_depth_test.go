package sql

import (
	"strings"
	"testing"
)

func TestParserRecursionDepthLimit(t *testing.T) {
	t.Run("deeply nested parentheses", func(t *testing.T) {
		depth := maxParseDepth + 20
		q := "SELECT 1 FROM t WHERE " + strings.Repeat("(", depth) + "a = 1" + strings.Repeat(")", depth)
		_, err := Parse(q)
		if err == nil || !strings.Contains(err.Error(), "nesting depth exceeds limit") {
			t.Fatalf("expected nesting depth error, got %v", err)
		}
	})

	t.Run("deeply nested NOT", func(t *testing.T) {
		depth := maxParseDepth + 20
		q := "SELECT 1 FROM t WHERE " + strings.Repeat("NOT ", depth) + "a = 1"
		_, err := Parse(q)
		if err == nil || !strings.Contains(err.Error(), "nesting depth exceeds limit") {
			t.Fatalf("expected nesting depth error, got %v", err)
		}
	})

	t.Run("deeply nested subqueries", func(t *testing.T) {
		depth := maxParseDepth + 20
		q := strings.Repeat("SELECT * FROM (", depth) + "t" + strings.Repeat(")", depth)
		_, err := Parse(q)
		if err == nil || !strings.Contains(err.Error(), "nesting depth exceeds limit") {
			t.Fatalf("expected nesting depth error, got %v", err)
		}
	})

	t.Run("moderate nesting still succeeds", func(t *testing.T) {
		q := "SELECT 1 FROM t WHERE " + strings.Repeat("(", 10) + "a = 1" + strings.Repeat(")", 10)
		if _, err := Parse(q); err != nil {
			t.Fatalf("expected moderate nesting to parse, got %v", err)
		}
	})
}
