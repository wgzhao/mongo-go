package repl

import (
	"regexp"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/output"
)

var ansiCSIRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func stripANSI(s string) string {
	return ansiCSIRe.ReplaceAllString(s, "")
}

func colorWrap(code, tok string) string {
	return code + tok + output.ANSIReset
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
		{"js_postfix_inc_division", `a++ / 2 / 3`, highlightState{}},
		{"js_unterminated_string", `db.users.find({ name: 'unterminated`, highlightState{}},
		{"js_unterminated_block_comment", `db.users.find() /* still typing`, highlightState{}},
		{"js_line_comment", `let x = 0xff // hex value`, highlightState{}},
		{"js_cjk", `db.users.find({ name: '张三', 备注: "测试中文" })`, highlightState{}},
		{"sql_select", `SELECT name, COUNT(*) AS cnt FROM users WHERE age >= 18 AND active = TRUE GROUP BY name ORDER BY cnt DESC LIMIT 10;`, highlightState{}},
		{"sql_lowercase_and_comment", `select * from users where name = 'O''Brien' -- filter`, highlightState{}},
		{"sql_backslash_in_string", `SELECT * FROM paths WHERE p = 'C:\' AND x = 1`, highlightState{}},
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
		colorWrap(output.ANSIMagenta, "db"),
		colorWrap(output.ANSIMagenta, "$gt"),
		colorWrap(output.ANSIYellow, "25"),
		colorWrap(output.ANSIGreen, "'Alice'"),
		colorWrap(output.ANSIYellow, "true"),
		colorWrap(output.ANSIDim, "null"),
	}
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("expected highlighted output to contain %q, got %q", w, got)
		}
	}
	if strings.Contains(got, colorWrap(output.ANSICyan, "find")) {
		t.Errorf("property name 'find' should not be highlighted as keyword: %q", got)
	}
}

func TestHighlightLinePropertyAfterDotNotKeyword(t *testing.T) {
	line := `db.from.delete({ in: 1 })`
	got := string(highlightLine([]rune(line), highlightState{}))

	if strings.Contains(got, colorWrap(output.ANSICyan, "delete")) {
		t.Errorf("method name after dot should not be highlighted as JS keyword: %q", got)
	}
	if !strings.Contains(got, colorWrap(output.ANSIMagenta, "db")) {
		t.Errorf("expected 'db' to be highlighted: %q", got)
	}
}

func TestHighlightLineRegexVsDivision(t *testing.T) {
	regexLine := `db.users.find({ name: /^alice/i })`
	gotRegex := string(highlightLine([]rune(regexLine), highlightState{}))
	if !strings.Contains(gotRegex, colorWrap(output.ANSIGreen, "/^alice/i")) {
		t.Errorf("expected regex literal to be highlighted green, got %q", gotRegex)
	}

	divLine := `const ratio = a / b / 2`
	gotDiv := string(highlightLine([]rune(divLine), highlightState{}))
	if strings.Contains(gotDiv, colorWrap(output.ANSIGreen, "/ b /")) {
		t.Errorf("division expression must not be highlighted as regex: %q", gotDiv)
	}
	if !strings.Contains(gotDiv, colorWrap(output.ANSICyan, "const")) {
		t.Errorf("expected 'const' keyword highlighted, got %q", gotDiv)
	}

	// Postfix ++ / -- followed by / is division, not a regex literal.
	incDiv := `a++ / 2 / 3`
	gotIncDiv := string(highlightLine([]rune(incDiv), highlightState{}))
	if strings.Contains(gotIncDiv, colorWrap(output.ANSIGreen, "/ 2 /")) {
		t.Errorf("postfix ++ followed by / must not be highlighted as regex: %q", gotIncDiv)
	}
	if !strings.Contains(gotIncDiv, colorWrap(output.ANSIYellow, "2")) {
		t.Errorf("expected number 2 highlighted in %q", gotIncDiv)
	}
}

func TestHighlightLineJSNotMisclassifiedAsSQL(t *testing.T) {
	// JS `with (obj)` must remain JS: double-quoted string is green and `//` is a comment.
	withLine := `with (obj) { x = "s" // c`
	gotWith := string(highlightLine([]rune(withLine), highlightState{}))
	if !strings.Contains(gotWith, colorWrap(output.ANSIGreen, `"s"`)) {
		t.Errorf("expected JS string in with(obj) to be green, got %q", gotWith)
	}
	if !strings.Contains(gotWith, colorWrap(output.ANSIDim, "// c")) {
		t.Errorf("expected JS line comment in with(obj) to be dim, got %q", gotWith)
	}

	// JS `delete obj.x` and `update = { a: 1 }` must remain JS.
	delLine := `delete obj.x // drop`
	gotDel := string(highlightLine([]rune(delLine), highlightState{}))
	if !strings.Contains(gotDel, colorWrap(output.ANSIDim, "// drop")) {
		t.Errorf("expected JS line comment in delete statement, got %q", gotDel)
	}

	updLine := `update = { name: "x" }`
	gotUpd := string(highlightLine([]rune(updLine), highlightState{}))
	if !strings.Contains(gotUpd, colorWrap(output.ANSIGreen, `"x"`)) {
		t.Errorf("expected JS string in update assignment, got %q", gotUpd)
	}
}

func TestHighlightLineSQLAndComments(t *testing.T) {
	line := `select name, count(*) from users where age >= 20 and deleted is null -- active only`
	got := string(highlightLine([]rune(line), highlightState{}))

	wants := []string{
		colorWrap(output.ANSICyan, "select"),
		colorWrap(output.ANSICyan, "count"),
		colorWrap(output.ANSICyan, "from"),
		colorWrap(output.ANSICyan, "where"),
		colorWrap(output.ANSIYellow, "20"),
		colorWrap(output.ANSICyan, "and"),
		colorWrap(output.ANSICyan, "is"),
		colorWrap(output.ANSIDim, "null"),
		colorWrap(output.ANSIDim, "-- active only"),
	}
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("expected SQL output to contain %q, got %q", w, got)
		}
	}
	if strings.Contains(got, colorWrap(output.ANSICyan, "users")) {
		t.Errorf("table/collection identifier 'users' should not be highlighted: %q", got)
	}
}

func TestHighlightLineSQLStringEscapes(t *testing.T) {
	// Backslash does not escape single quotes in SQL.
	line := `SELECT * FROM t WHERE p = 'C:\' AND x = 1`
	got := string(highlightLine([]rune(line), highlightState{}))
	if !strings.Contains(got, colorWrap(output.ANSIGreen, `'C:\'`)) {
		t.Errorf("expected SQL string to end at closing quote after backslash, got %q", got)
	}
	if !strings.Contains(got, colorWrap(output.ANSICyan, "AND")) {
		t.Errorf("expected AND after SQL string to be highlighted as keyword, got %q", got)
	}

	// Doubled single quotes escape inside SQL strings.
	escaped := `SELECT 'O''Brien' FROM t`
	gotEsc := string(highlightLine([]rune(escaped), highlightState{}))
	if !strings.Contains(gotEsc, colorWrap(output.ANSIGreen, `'O''Brien'`)) {
		t.Errorf("expected doubled quote SQL string to be one green token, got %q", gotEsc)
	}
}

func TestHighlightLineShellAndMultiStatement(t *testing.T) {
	gotShell := string(highlightLine([]rune(`\format json`), highlightState{}))
	if !strings.Contains(gotShell, colorWrap(output.ANSICyan, `\format`)) {
		t.Errorf("expected backslash command highlighted, got %q", gotShell)
	}

	gotMulti := string(highlightLine([]rune(`use app; select * from orders`), highlightState{}))
	if !strings.Contains(gotMulti, colorWrap(output.ANSICyan, "use")) {
		t.Errorf("expected 'use' highlighted, got %q", gotMulti)
	}
	if !strings.Contains(gotMulti, colorWrap(output.ANSICyan, "select")) || !strings.Contains(gotMulti, colorWrap(output.ANSICyan, "from")) {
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
		if !strings.Contains(got, colorWrap(output.ANSICyan, "WHERE")) {
			t.Errorf("expected WHERE highlighted in SQL continuation, got %q", got)
		}
	})

	t.Run("block_comment_continuation", func(t *testing.T) {
		st := scanHighlightState("/* header comment")
		if !st.inBlockComment {
			t.Fatalf("expected inBlockComment=true, got %+v", st)
		}
		got := string(highlightLine([]rune("end */ show dbs"), st))
		if !strings.Contains(got, colorWrap(output.ANSIDim, "end */")) {
			t.Errorf("expected closing block comment dimmed, got %q", got)
		}
	})

	t.Run("template_literal_continuation", func(t *testing.T) {
		st := scanHighlightState("const msg = `hello")
		if !st.inTemplate {
			t.Fatalf("expected inTemplate=true, got %+v", st)
		}
		got := string(highlightLine([]rune("world`; const x = 1"), st))
		if !strings.Contains(got, colorWrap(output.ANSIGreen, "world`")) {
			t.Errorf("expected template tail highlighted green, got %q", got)
		}
		if !strings.Contains(got, colorWrap(output.ANSICyan, "const")) {
			t.Errorf("expected const after template highlighted, got %q", got)
		}
	})

	t.Run("semicolon_resets_sql_mode", func(t *testing.T) {
		st := scanHighlightState("SELECT 1; db.users.find({\n")
		if st.inSQL {
			t.Fatalf("expected inSQL=false after semicolon + JS statement, got %+v", st)
		}
	})

	t.Run("regex_with_slash_star_not_block_comment", func(t *testing.T) {
		st := scanHighlightState(`db.c.find({p: /^\/*/,`)
		if st.inBlockComment || st.inTemplate || st.inSQL {
			t.Fatalf("regex literal must not trigger block comment/template/SQL state, got %+v", st)
		}
	})

	t.Run("regex_with_quote_not_string", func(t *testing.T) {
		st := scanHighlightState(`db.c.find({p: /it's/,`)
		if st.inBlockComment || st.inTemplate || st.inSQL {
			t.Fatalf("regex literal with quote must not corrupt state, got %+v", st)
		}
	})

	t.Run("js_with_statement_not_sql", func(t *testing.T) {
		st := scanHighlightState("with (obj) {")
		if st.inSQL {
			t.Fatalf("JS with(obj) must not set inSQL=true, got %+v", st)
		}
	})
}

func TestAtomicHighlightState(t *testing.T) {
	var a atomicHighlightState
	if got := a.Load(); got != (highlightState{}) {
		t.Fatalf("initial Load() = %+v, want zero", got)
	}
	want := highlightState{inBlockComment: true, inTemplate: false, inSQL: true}
	a.Store(want)
	if got := a.Load(); got != want {
		t.Fatalf("Load() = %+v, want %+v", got, want)
	}
	a.Store(highlightState{})
	if got := a.Load(); got != (highlightState{}) {
		t.Fatalf("Load() after reset = %+v, want zero", got)
	}
}

func TestRepaintOnInsertListener(t *testing.T) {
	t.Run("printable_at_eol_triggers_repaint", func(t *testing.T) {
		line := []rune("db.users")
		gotLine, gotPos, ok := repaintOnInsertListener(line, len(line), 's')
		if !ok || gotPos != len(line) || string(gotLine) != "db.users" {
			t.Fatalf("got (%q, %d, %v), want (%q, %d, true)", string(gotLine), gotPos, ok, "db.users", len(line))
		}
	})

	t.Run("mid_line_insert_skips_extra_repaint", func(t *testing.T) {
		line := []rune("db.users")
		if _, _, ok := repaintOnInsertListener(line, 3, 'x'); ok {
			t.Fatal("expected ok=false for mid-line edit (readline already repaints)")
		}
	})

	t.Run("control_meta_and_init_keys_skip_repaint", func(t *testing.T) {
		line := []rune("db")
		if _, _, ok := repaintOnInsertListener(nil, 0, 0); ok {
			t.Fatal("expected ok=false for initial listener invocation")
		}
		if _, _, ok := repaintOnInsertListener(line, len(line), '\t'); ok {
			t.Fatal("expected ok=false for control key")
		}
		if _, _, ok := repaintOnInsertListener(line, len(line), -1); ok {
			t.Fatal("expected ok=false for negative readline Meta/Alt key")
		}
	})

	t.Run("mismatched_key_at_eol_skips_repaint", func(t *testing.T) {
		// e.g. Ctrl-R search or completion mode where key was not inserted at pos-1.
		line := []rune("db.users")
		if _, _, ok := repaintOnInsertListener(line, len(line), 'x'); ok {
			t.Fatal("expected ok=false when line[pos-1] != key")
		}
	})

	t.Run("oversized_line_skips_repaint", func(t *testing.T) {
		big := []rune(strings.Repeat("a", maxRepaintRunes+1))
		if _, _, ok := repaintOnInsertListener(big, len(big), 'a'); ok {
			t.Fatal("expected ok=false for oversized line")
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
