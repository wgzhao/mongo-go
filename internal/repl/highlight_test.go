package repl

import (
	"regexp"
	"strings"
	"testing"
)

var ansiCSIRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiCSIRe.ReplaceAllString(s, "")
}

func colorWrap(code, tok string) string {
	return code + tok + ansiReset
}

func TestHighlightLinePreservesContent(t *testing.T) {
	samples := []struct {
		name  string
		line  string
		state highlightState
	}{
		{"empty", "", highlightState{}},
		{"js_find", `db.users.find({ age: { $gt: 25 }, name: 'Alice', active: true, deletedAt: null })`, highlightState{}},
		{"js_aggregate", `db.orders.aggregate([{ $match: { status: "paid", total: 99.5 } }, { $group: { _id: "$uid", n: { $sum: 1 } } }])`, highlightState{}},
		{"js_bson_and_regex", `db.users.find({ _id: ObjectId('507f1f77bcf86cd799439011'), email: /^alice@/i })`, highlightState{}},
		{"js_division_not_regex", `const avg = total / count + 1`, highlightState{}},
		{"js_unterminated_string", `db.users.find({ name: 'unterminated`, highlightState{}},
		{"js_unterminated_block_comment", `db.users.find() /* still typing`, highlightState{}},
		{"js_line_comment", `let x = 0xff // hex value`, highlightState{}},
		{"js_cjk", `db.users.find({ name: '张三', 备注: "测试中文" })`, highlightState{}},
		{"sql_select", `SELECT name, COUNT(*) AS cnt FROM users WHERE age >= 18 AND active = TRUE GROUP BY name ORDER BY cnt DESC LIMIT 10;`, highlightState{}},
		{"sql_lowercase_and_comment", `select * from users where name = 'O''Brien' -- filter`, highlightState{}},
		{"sql_quoted_ident", "SELECT \"select\", `from` FROM users WHERE status IS NOT NULL", highlightState{}},
		{"shell_commands", `show collections`, highlightState{}},
		{"shell_backslash", `\format table`, highlightState{}},
		{"multi_stmt_shell_and_sql", `use app_prod; select * from users where age > 20`, highlightState{}},
		{"multiline_sql_cont", `  WHERE age > 20 AND status = 'ok'`, highlightState{inSQL: true}},
		{"multiline_block_comment_cont", `still in comment */ db.users.find()`, highlightState{inBlockComment: true}},
		{"multiline_template_cont", `second line of template` + "`" + `; const n = 42`, highlightState{inTemplate: true}},
	}

	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			got := string(highlightLine([]rune(tc.line), tc.state))
			if stripped := stripANSI(got); stripped != tc.line {
				t.Fatalf("highlightLine altered text:\n got: %q\nwant: %q", stripped, tc.line)
			}
		})
	}
}

func TestHighlightLineJSTokens(t *testing.T) {
	line := `db.users.find({ age: { $gt: 25 }, name: 'Alice', ok: true, empty: null })`
	got := string(highlightLine([]rune(line), highlightState{}))

	wants := []string{
		colorWrap(ansiMagenta, "db"),
		colorWrap(ansiMagenta, "$gt"),
		colorWrap(ansiYellow, "25"),
		colorWrap(ansiGreen, "'Alice'"),
		colorWrap(ansiYellow, "true"),
		colorWrap(ansiDim, "null"),
	}
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("expected highlighted output to contain %q, got %q", w, got)
		}
	}
	// Property access after dot must not be highlighted as keyword/builtin.
	if strings.Contains(got, colorWrap(ansiCyan, "find")) {
		t.Errorf("property name 'find' should not be highlighted as keyword: %q", got)
	}
}

func TestHighlightLinePropertyAfterDotNotKeyword(t *testing.T) {
	line := `db.from.delete({ in: 1 })`
	got := string(highlightLine([]rune(line), highlightState{}))

	if strings.Contains(got, colorWrap(ansiCyan, "delete")) {
		t.Errorf("method name after dot should not be highlighted as JS keyword: %q", got)
	}
	if !strings.Contains(got, colorWrap(ansiMagenta, "db")) {
		t.Errorf("expected 'db' to be highlighted: %q", got)
	}
}

func TestHighlightLineRegexVsDivision(t *testing.T) {
	regexLine := `db.users.find({ name: /^alice/i })`
	gotRegex := string(highlightLine([]rune(regexLine), highlightState{}))
	if !strings.Contains(gotRegex, colorWrap(ansiGreen, "/^alice/i")) {
		t.Errorf("expected regex literal to be highlighted green, got %q", gotRegex)
	}

	divLine := `const ratio = a / b / 2`
	gotDiv := string(highlightLine([]rune(divLine), highlightState{}))
	if strings.Contains(gotDiv, colorWrap(ansiGreen, "/ b /")) {
		t.Errorf("division expression must not be highlighted as regex: %q", gotDiv)
	}
	if !strings.Contains(gotDiv, colorWrap(ansiCyan, "const")) {
		t.Errorf("expected 'const' keyword highlighted, got %q", gotDiv)
	}
}

func TestHighlightLineSQLAndComments(t *testing.T) {
	line := `select name, count(*) from users where age >= 20 and deleted is null -- active only`
	got := string(highlightLine([]rune(line), highlightState{}))

	wants := []string{
		colorWrap(ansiCyan, "select"),
		colorWrap(ansiCyan, "count"),
		colorWrap(ansiCyan, "from"),
		colorWrap(ansiCyan, "where"),
		colorWrap(ansiYellow, "20"),
		colorWrap(ansiCyan, "and"),
		colorWrap(ansiCyan, "is"),
		colorWrap(ansiDim, "null"),
		colorWrap(ansiDim, "-- active only"),
	}
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("expected SQL output to contain %q, got %q", w, got)
		}
	}
	// Collection name 'users' should remain plain.
	if strings.Contains(got, colorWrap(ansiCyan, "users")) {
		t.Errorf("table/collection identifier 'users' should not be highlighted: %q", got)
	}
}

func TestHighlightLineShellAndMultiStatement(t *testing.T) {
	gotShell := string(highlightLine([]rune(`\format json`), highlightState{}))
	if !strings.Contains(gotShell, colorWrap(ansiCyan, `\format`)) {
		t.Errorf("expected backslash command highlighted, got %q", gotShell)
	}

	gotMulti := string(highlightLine([]rune(`use app; select * from orders`), highlightState{}))
	if !strings.Contains(gotMulti, colorWrap(ansiCyan, "use")) {
		t.Errorf("expected 'use' highlighted, got %q", gotMulti)
	}
	if !strings.Contains(gotMulti, colorWrap(ansiCyan, "select")) || !strings.Contains(gotMulti, colorWrap(ansiCyan, "from")) {
		t.Errorf("expected SQL keywords after semicolon highlighted, got %q", gotMulti)
	}
}

func TestScanHighlightStateMultiLine(t *testing.T) {
	t.Run("sql_continuation", func(t *testing.T) {
		st := scanHighlightState("SELECT name\n  FROM users")
		if !st.inSQL || st.inBlockComment || st.inTemplate {
			t.Fatalf("unexpected state: %+v", st)
		}
		got := string(highlightLine([]rune("  WHERE age > 10"), st))
		if !strings.Contains(got, colorWrap(ansiCyan, "WHERE")) {
			t.Errorf("expected WHERE highlighted in SQL continuation, got %q", got)
		}
	})

	t.Run("block_comment_continuation", func(t *testing.T) {
		st := scanHighlightState("/* header comment")
		if !st.inBlockComment {
			t.Fatalf("expected inBlockComment=true, got %+v", st)
		}
		got := string(highlightLine([]rune("end */ show dbs"), st))
		if !strings.Contains(got, colorWrap(ansiDim, "end */")) {
			t.Errorf("expected closing block comment dimmed, got %q", got)
		}
	})

	t.Run("template_literal_continuation", func(t *testing.T) {
		st := scanHighlightState("const msg = `hello")
		if !st.inTemplate {
			t.Fatalf("expected inTemplate=true, got %+v", st)
		}
		got := string(highlightLine([]rune("world`; const x = 1"), st))
		if !strings.Contains(got, colorWrap(ansiGreen, "world`")) {
			t.Errorf("expected template tail highlighted green, got %q", got)
		}
		if !strings.Contains(got, colorWrap(ansiCyan, "const")) {
			t.Errorf("expected const after template highlighted, got %q", got)
		}
	})

	t.Run("semicolon_resets_sql_mode", func(t *testing.T) {
		st := scanHighlightState("SELECT 1; db.users.find({\n")
		if st.inSQL {
			t.Fatalf("expected inSQL=false after semicolon + JS statement, got %+v", st)
		}
	})
}

func TestHighlightLineSkipsOversizedInput(t *testing.T) {
	big := []rune(strings.Repeat("select ", maxHighlightRunes/7+10))
	got := highlightLine(big, highlightState{})
	if string(got) != string(big) {
		t.Fatalf("expected oversized line (>%d runes) to bypass highlighting", maxHighlightRunes)
	}
}
