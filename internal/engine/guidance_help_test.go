package engine

import (
	"errors"
	"strings"
	"testing"
)

func TestUnknownJSMethodGuidance(t *testing.T) {
	cases := []struct {
		name      string
		expr      string
		wantParts []string
	}{
		{
			name:      "collection_did_you_mean_case",
			expr:      "db.users.findone()",
			wantParts: []string{"TypeError: db.users.findone is not a function. Did you mean findOne?"},
		},
		{
			name:      "collection_did_you_mean_edit_distance",
			expr:      "db.users.insertOnee({})",
			wantParts: []string{"TypeError: db.users.insertOnee is not a function. Did you mean insertOne?"},
		},
		{
			name:      "collection_unknown_candidates",
			expr:      "db.users.frobnicate()",
			wantParts: []string{"TypeError: db.users.frobnicate is not a function", "Available collection methods:", "find", "db.runCommand(...)"},
		},
		{
			name:      "db_unknown",
			expr:      "db.frobnicate()",
			wantParts: []string{"TypeError: db.frobnicate is not a function", "db.runCommand(...)"},
		},
		{
			name:      "cursor_did_you_mean",
			expr:      "db.users.find().toAray()",
			wantParts: []string{"TypeError: db.users.find().toAray is not a function. Did you mean toArray?"},
		},
		{
			name:      "cursor_unknown_candidates",
			expr:      "db.users.find().frobnicate()",
			wantParts: []string{"TypeError: db.users.find().frobnicate is not a function", "Available cursor methods:", "toArray", "db.runCommand(...)"},
		},
		{
			name:      "rs_unknown_candidates",
			expr:      "rs.frobnicate()",
			wantParts: []string{"TypeError: rs.frobnicate is not a function", "Available rs methods:", "status", "db.runCommand(...)"},
		},
		{
			name:      "sh_unknown_candidates",
			expr:      "sh.frobnicate()",
			wantParts: []string{"TypeError: sh.frobnicate is not a function", "Available sh methods:", "status", "db.runCommand(...)"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, _, _ := newInspectTestEngine(t)
			_, err := eng.Eval(tc.expr)
			if err == nil {
				t.Fatalf("Eval(%q) expected guidance error", tc.expr)
			}
			msg := err.Error()
			for _, want := range tc.wantParts {
				if !strings.Contains(msg, want) {
					t.Fatalf("Eval(%q) error = %q, want substring %q", tc.expr, msg, want)
				}
			}
			if strings.Contains(msg, "GoError") || strings.Contains(msg, " at <eval>:") {
				t.Fatalf("error leaked raw Goja stack/type: %q", msg)
			}
		})
	}
}

func TestUnsupportedMongoshAPIGuidance(t *testing.T) {
	cases := []struct {
		name string
		expr string
		want string
	}{
		{"collection_watch", "db.users.watch()", "db.users.watch"},
		{"db_watch", "db.watch()", "db.watch"},
		{"startSession_global", "startSession()", "startSession"},
		{"getMongo_startSession", "db.getMongo().startSession()", "startSession"},
		{"cursor_startTransaction", "db.users.find().startTransaction()", "startTransaction"},
		{"gridfs_global", "GridFSBucket()", "GridFSBucket"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng, _, _ := newInspectTestEngine(t)
			_, err := eng.Eval(tc.expr)
			if err == nil {
				t.Fatalf("Eval(%q) expected unsupported error", tc.expr)
			}
			msg := err.Error()
			for _, want := range []string{tc.want, "not supported yet", "暂不支持", "db.runCommand"} {
				if !strings.Contains(msg, want) {
					t.Fatalf("Eval(%q) error = %q, want substring %q", tc.expr, msg, want)
				}
			}
			if strings.Contains(msg, "GoError") || strings.Contains(msg, " at <eval>:") {
				t.Fatalf("error leaked raw Goja stack/type: %q", msg)
			}
		})
	}
}

func TestCustomPropertiesNotBrokenByGuidance(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	if _, err := eng.Eval("db.users.x = 1; print(db.users.x)"); err != nil {
		t.Fatalf("custom property assignment/read failed: %v", err)
	}
	if strings.TrimSpace(out.String()) != "1" {
		t.Fatalf("custom property output = %q, want 1", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(`print(typeof db.users.nonExistent === "undefined")`); err != nil {
		t.Fatalf("typeof missing property failed: %v", err)
	}
	if strings.TrimSpace(out.String()) != "true" {
		t.Fatalf("typeof output = %q, want true", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(`print(typeof db.users.nonExistent)`); err != nil {
		t.Fatalf("typeof missing property failed: %v", err)
	}
	if strings.TrimSpace(out.String()) != "undefined" {
		t.Fatalf("typeof output = %q, want undefined", out.String())
	}
	out.Reset()
	if _, err := eng.Eval(`db.users.flag = false; db.users.count = 42; print(db.users.flag, db.users.count)`); err != nil {
		t.Fatalf("multiple custom props failed: %v", err)
	}
	if strings.TrimSpace(out.String()) != "false 42" {
		t.Fatalf("custom props output = %q", out.String())
	}
}

func TestHelpOverviewAndTopics(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	if _, err := eng.Eval("help()"); err != nil {
		t.Fatalf("help() error: %v", err)
	}
	overview := out.String()
	for _, want := range []string{"Shell Help:", `help("<topic>")`, "sql", "find", "format", "crud", "index", "describe", "cluster", "shell"} {
		if !strings.Contains(overview, want) {
			t.Fatalf("help() overview missing %q:\n%s", want, overview)
		}
	}

	topics := []string{"sql", "find", "format", "crud", "index", "describe", "cluster", "shell"}
	for _, topic := range topics {
		for _, form := range []string{
			`help("` + topic + `")`,
			`help("` + strings.ToUpper(topic) + `")`,
			`help('` + topic + `')`,
			`help ` + topic,
		} {
			out.Reset()
			if _, err := eng.Eval(form); err != nil {
				t.Fatalf("Eval(%q) error: %v", form, err)
			}
			got := out.String()
			if !strings.Contains(got, "Help: "+topic) || !strings.Contains(got, "Examples:") {
				t.Fatalf("Eval(%q) output missing topic/example:\n%s", form, got)
			}
		}
	}

	out.Reset()
	if _, err := eng.Eval(`help("sql")`); err != nil {
		t.Fatalf("help sql: %v", err)
	}
	first := out.String()
	out.Reset()
	if _, err := eng.Eval(`help("sql")`); err != nil {
		t.Fatalf("help sql second: %v", err)
	}
	if out.String() != first {
		t.Fatalf("help output not stable:\n%s\n---\n%s", first, out.String())
	}
}

func TestHelpUnknownTopic(t *testing.T) {
	eng, out, _ := newInspectTestEngine(t)
	_, err := eng.Eval(`help("nope")`)
	if err == nil {
		t.Fatal("expected error for unknown help topic")
	}
	wantList := "Available topics: cluster, connect, crud, describe, find, format, index, pset, shell, sql"
	msg := err.Error()
	if !strings.Contains(msg, `unknown help topic "nope"`) || !strings.Contains(msg, wantList) {
		t.Fatalf("unexpected error: %q", msg)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout should be empty on unknown topic: %q", out.String())
	}
	_, err2 := eng.Eval(`help("nope")`)
	if err2 == nil || err2.Error() != msg {
		t.Fatalf("unknown help error not stable: %q vs %q", msg, err2)
	}
	// The engine remains usable after an error (REPL returns to prompt).
	out.Reset()
	if _, err := eng.Eval(`print("still-alive")`); err != nil {
		t.Fatalf("engine unusable after help error: %v", err)
	}
	if strings.TrimSpace(out.String()) != "still-alive" {
		t.Fatalf("unexpected output after error: %q", out.String())
	}
}

func TestSanitizeEngineErrorRedactsCredentials(t *testing.T) {
	raw := errors.New("server selection failed for mongodb://alice:s3cr3t@db.example.com:27017/app: unauthorized")
	got := sanitizeEngineError(raw)
	if got == nil || strings.Contains(got.Error(), "s3cr3t") || !strings.Contains(got.Error(), "alice:***@") {
		t.Fatalf("sanitizeEngineError = %v", got)
	}
}

func TestBackslashDMissingArgHintMentionsUsage(t *testing.T) {
	_, matched, err := parseDescribeCommand(`\d`)
	if !matched || err == nil {
		t.Fatalf("\\d missing arg: matched=%v err=%v", matched, err)
	}
	if !strings.Contains(err.Error(), `hint: usage: DESCRIBE <collection> [LIMIT <1-10000>] or \d <coll> [n]`) {
		t.Fatalf("unexpected \\d hint: %v", err)
	}
}
