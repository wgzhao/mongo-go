package sql

import (
	"errors"
	"strings"
	"testing"
)

func TestSyntaxErrorDidYouMean(t *testing.T) {
	cases := []struct {
		name     string
		sql      string
		wantLine int
		wantCol  int
		wantHint string
		wantNear string
	}{
		{
			name:     "FORM_to_FROM",
			sql:      "SELECT * FORM users",
			wantLine: 1, wantCol: 10,
			wantHint: "FORM → FROM",
			wantNear: "SELECT * FORM users",
		},
		{
			name:     "SELCT_to_SELECT",
			sql:      "SELCT * FROM users",
			wantLine: 1, wantCol: 1,
			wantHint: "SELCT → SELECT",
		},
		{
			name:     "WHER_to_WHERE",
			sql:      "SELECT * FROM users WHER age = 1",
			wantLine: 1, wantCol: 21,
			wantHint: "WHER → WHERE",
		},
		{
			name:     "GROPU_to_GROUP",
			sql:      "SELECT * FROM users GROPU BY dept",
			wantLine: 1, wantCol: 21,
			wantHint: "GROPU → GROUP",
		},
		{
			name:     "ORDR_to_ORDER",
			sql:      "SELECT * FROM users ORDR BY age",
			wantLine: 1, wantCol: 21,
			wantHint: "ORDR → ORDER",
		},
		{
			name:     "LIMT_to_LIMIT",
			sql:      "SELECT * FROM users LIMT 5",
			wantLine: 1, wantCol: 21,
			wantHint: "LIMT → LIMIT",
		},
		{
			name:     "INSRET_to_INSERT",
			sql:      "INSRET INTO users (a) VALUES (1)",
			wantLine: 1, wantCol: 1,
			wantHint: "INSRET → INSERT",
		},
		{
			name:     "UPDAT_to_UPDATE",
			sql:      "UPDAT users SET a = 1",
			wantLine: 1, wantCol: 1,
			wantHint: "UPDAT → UPDATE",
		},
		{
			name:     "DELET_to_DELETE",
			sql:      "DELET FROM users",
			wantLine: 1, wantCol: 1,
			wantHint: "DELET → DELETE",
		},
		{
			name:     "JOI_to_JOIN",
			sql:      "SELECT * FROM users u JOI orders o ON u._id = o.uid",
			wantLine: 1, wantCol: 23,
			wantHint: "JOI → JOIN",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseStmt(tc.sql)
			if err == nil {
				t.Fatalf("ParseStmt(%q) expected syntax error", tc.sql)
			}
			var se *SyntaxError
			if !errors.As(err, &se) {
				t.Fatalf("ParseStmt(%q) error type = %T, want *SyntaxError: %v", tc.sql, err, err)
			}
			msg := err.Error()
			wantPrefix := "SQL syntax error at line " + itoa(tc.wantLine) + ", column " + itoa(tc.wantCol) + ": "
			if !strings.HasPrefix(msg, wantPrefix) {
				t.Fatalf("error = %q, want prefix %q", msg, wantPrefix)
			}
			if !strings.Contains(msg, "\nnear: ") {
				t.Fatalf("error missing near snippet: %q", msg)
			}
			if tc.wantNear != "" && !strings.Contains(msg, "near: "+tc.wantNear) {
				t.Fatalf("error missing near %q: %q", tc.wantNear, msg)
			}
			if !strings.Contains(msg, "hint: "+tc.wantHint) {
				t.Fatalf("error missing hint %q: %q", tc.wantHint, msg)
			}
		})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func TestSyntaxErrorLexerDetails(t *testing.T) {
	cases := []struct {
		sql      string
		wantSub  string
		wantHint string
	}{
		{"SELECT ! FROM users", "unexpected character '!'", "!="},
		{"SELECT * FROM users WHERE name = 'unterminated", "unterminated string literal", "closing single quote"},
		{"SELECT * FROM `unterminated", "unterminated quoted identifier", "closing"},
		{"SELECT * FROM users WHERE x = @", "unexpected character '@'", "quotes"},
	}
	for _, tc := range cases {
		_, err := ParseStmt(tc.sql)
		if err == nil {
			t.Fatalf("ParseStmt(%q) expected error", tc.sql)
		}
		var se *SyntaxError
		if !errors.As(err, &se) {
			t.Fatalf("ParseStmt(%q) error type = %T", tc.sql, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "SQL syntax error at line 1, column ") ||
			!strings.Contains(msg, "near: ") ||
			!strings.Contains(msg, tc.wantSub) ||
			!strings.Contains(msg, "hint: ") ||
			!strings.Contains(msg, tc.wantHint) {
			t.Fatalf("ParseStmt(%q) error = %q, want sub=%q hint=%q", tc.sql, msg, tc.wantSub, tc.wantHint)
		}
	}
}

func TestParseStmtAtAbsoluteCoordinates(t *testing.T) {
	src := "SELECT name,\n       age\n  FORM users"
	_, err := ParseStmtAt(src, 10, 5)
	if err == nil {
		t.Fatal("expected syntax error")
	}
	// Relative error is line 3, column 3; base (10, 5) combines to line 12, column 3.
	msg := err.Error()
	if !strings.Contains(msg, "SQL syntax error at line 12, column 3:") {
		t.Fatalf("unexpected error: %q", msg)
	}
	if !strings.Contains(msg, "hint: FORM → FROM") {
		t.Fatalf("missing hint: %q", msg)
	}
}

func TestSplitStatementsWithSpans(t *testing.T) {
	src := "-- header\nEXPLAIN SELECT * FROM users;\n\n  SELECT name,\n         age\n  FORM users;\n"
	spans := SplitStatementsWithSpans(src)
	if len(spans) != 2 {
		t.Fatalf("expected 2 spans, got %d: %#v", len(spans), spans)
	}
	if spans[0].Line != 1 || spans[0].Column != 1 {
		t.Fatalf("span[0] position = %d:%d, want 1:1 (leading comment included)", spans[0].Line, spans[0].Column)
	}
	if spans[1].Line != 4 || spans[1].Column != 3 {
		t.Fatalf("span[1] position = %d:%d, want 4:3", spans[1].Line, spans[1].Column)
	}
	_, err := ParseStmtAt(spans[1].Text, spans[1].Line, spans[1].Column)
	if err == nil {
		t.Fatal("expected error in second statement")
	}
	if !strings.Contains(err.Error(), "SQL syntax error at line 6, column 3:") {
		t.Fatalf("unexpected absolute position error: %v", err)
	}
}

func TestSplitStatementsWithSpansMultiStatementSameLine(t *testing.T) {
	src := "EXPLAIN SELECT 1 FROM a; SELECT * FORM b"
	spans := SplitStatementsWithSpans(src)
	if len(spans) != 2 {
		t.Fatalf("expected 2 spans, got %#v", spans)
	}
	if spans[1].Line != 1 || spans[1].Column != 26 {
		t.Fatalf("span[1] position = %d:%d, want 1:26", spans[1].Line, spans[1].Column)
	}
	_, err := ParseStmtAt(spans[1].Text, spans[1].Line, spans[1].Column)
	if err == nil || !strings.Contains(err.Error(), "line 1, column 35:") {
		t.Fatalf("unexpected error: %v", err)
	}
}
