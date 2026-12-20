package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/config"
)

func openDevNullForTest() (*os.File, error) {
	return os.OpenFile(os.DevNull, os.O_RDONLY, 0)
}

func TestEvalExprsGuidanceAndHelpExitCodes(t *testing.T) {
	cases := []struct {
		name         string
		expr         string
		wantCode     int
		wantDone     bool
		wantOut      string
		wantErrParts []string
	}{
		{
			name:     "js_did_you_mean_exit_1",
			expr:     "db.users.findone()",
			wantCode: 1, wantDone: true,
			wantErrParts: []string{"Error: TypeError: db.users.findone is not a function. Did you mean findOne?"},
		},
		{
			name:     "js_unsupported_api_exit_1",
			expr:     "db.users.watch()",
			wantCode: 1, wantDone: true,
			wantErrParts: []string{"Error: TypeError: db.users.watch is not supported yet", "db.runCommand"},
		},
		{
			name:     "js_unknown_db_method_exit_1",
			expr:     "db.frobnicate()",
			wantCode: 1, wantDone: true,
			wantErrParts: []string{"Error: TypeError: db.frobnicate is not a function", "db.runCommand(...)"},
		},
		{
			name:     "js_custom_property_exit_0",
			expr:     `db.users.x = 1; print(db.users.x)`,
			wantCode: 0, wantDone: false, wantOut: "1",
		},
		{
			name:     "js_typeof_missing_exit_0",
			expr:     `print(typeof db.users.nonExistent === "undefined")`,
			wantCode: 0, wantDone: false, wantOut: "true",
		},
		{
			name:     "help_topic_exit_0",
			expr:     `help("sql")`,
			wantCode: 0, wantDone: false, wantOut: "Help: sql",
		},
		{
			name:     "help_bare_topic_exit_0",
			expr:     `help format`,
			wantCode: 0, wantDone: false, wantOut: "Help: format",
		},
		{
			name:     "help_unknown_topic_exit_1",
			expr:     `help("nope")`,
			wantCode: 1, wantDone: true,
			wantErrParts: []string{
				`Error: unknown help topic "nope"`,
				"Available topics: cluster, connect, crud, describe, find, format, index, pset, shell, sql",
			},
		},
		{
			name:     "sql_syntax_error_exit_1",
			expr:     "SELECT * FORM users",
			wantCode: 1, wantDone: true,
			wantErrParts: []string{
				"Error: SQL syntax error at line 1, column 10:",
				"near: SELECT * FORM users",
				"hint: FORM → FROM",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			eng := newTestNoDBEngine(t, &out)
			code, done := evalExprsTo(eng, []string{tc.expr}, &errOut)
			if code != tc.wantCode || done != tc.wantDone {
				t.Fatalf("evalExprsTo(%q) = (code %d, done %v), want (%d, %v); stderr=%q", tc.expr, code, done, tc.wantCode, tc.wantDone, errOut.String())
			}
			if tc.wantOut != "" && !strings.Contains(out.String(), tc.wantOut) {
				t.Fatalf("stdout = %q, want substring %q", out.String(), tc.wantOut)
			}
			for _, want := range tc.wantErrParts {
				if !strings.Contains(errOut.String(), want) {
					t.Fatalf("stderr = %q, want substring %q", errOut.String(), want)
				}
			}
			if tc.wantCode == 0 && errOut.Len() != 0 {
				t.Fatalf("stderr should be empty on success, got %q", errOut.String())
			}
			if tc.wantCode != 0 && out.Len() != 0 {
				t.Fatalf("stdout should be empty on error, got %q", out.String())
			}
		})
	}
}

func TestSQLSyntaxErrorsAbsolutePositionsFileStdinEval(t *testing.T) {
	t.Run("file_multiple_statements", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "bad.sql")
		content := "-- header\nEXPLAIN SELECT * FROM users;\n\n  SELECT name,\n         age\n  FORM users;\n"
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		var out, errOut bytes.Buffer
		eng := newTestNoDBEngine(t, &out)
		code, exited := evalFilesTo(eng, []string{path}, &errOut)
		if code != 1 || !exited {
			t.Fatalf("evalFilesTo = (code %d, exited %v), stderr=%q", code, exited, errOut.String())
		}
		if !strings.Contains(out.String(), "db.users.find(") {
			t.Fatalf("first EXPLAIN statement stdout missing: %q", out.String())
		}
		if !strings.Contains(errOut.String(), "Error: SQL syntax error at line 6, column 3: expected FROM, got \"FORM\"") ||
			!strings.Contains(errOut.String(), "near: FORM users") ||
			!strings.Contains(errOut.String(), "hint: FORM → FROM") {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("stdin_absolute_lines", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newTestNoDBEngine(t, &out)
		input := "-- header\nEXPLAIN SELECT * FROM users;\n\nSELECT * FROM foo WHER x = 1\n"
		code := evalStdinTo(strings.NewReader(input), eng, &errOut)
		if code != 1 {
			t.Fatalf("evalStdinTo code = %d, stderr=%q", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "Error: SQL syntax error at line 4, column 19:") ||
			!strings.Contains(errOut.String(), "near: SELECT * FROM foo WHER x = 1") ||
			!strings.Contains(errOut.String(), "hint: WHER → WHERE") {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("stdin_leading_spaces_column", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newTestNoDBEngine(t, &out)
		code := evalStdinTo(strings.NewReader("  SELECT name,\n    age\n  FORM users\n"), eng, &errOut)
		if code != 1 {
			t.Fatalf("code = %d, stderr=%q", code, errOut.String())
		}
		if !strings.Contains(errOut.String(), "Error: SQL syntax error at line 3, column 3:") {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("eval_multiline_absolute_lines", func(t *testing.T) {
		var out, errOut bytes.Buffer
		eng := newTestNoDBEngine(t, &out)
		expr := "-- header\nEXPLAIN SELECT * FROM users;\nSELECT * FORM users"
		code, done := evalExprsTo(eng, []string{expr}, &errOut)
		if code != 1 || !done {
			t.Fatalf("code=%d done=%v stderr=%q", code, done, errOut.String())
		}
		if !strings.Contains(errOut.String(), "Error: SQL syntax error at line 3, column 10:") ||
			!strings.Contains(errOut.String(), "hint: FORM → FROM") {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})
}

func TestHandleProfileActionsPolicyAndSecrets(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	opts, _, err := config.Parse([]string{
		"--config", cfgPath,
		"--save-profile", "prod",
		"mongodb://alice:topsecret@db.example.com:27017/app",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var out, errOut bytes.Buffer
	if handled, code := handleProfileActionsTo(opts, &out, &errOut); !handled || code != 0 {
		t.Fatalf("save failed: handled=%v code=%d stderr=%q", handled, code, errOut.String())
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile profile: %v", err)
	}
	if strings.Contains(string(raw), "topsecret") || strings.Contains(string(raw), `"password"`) {
		t.Fatalf("profile file leaked plaintext password:\n%s", raw)
	}
	if strings.Contains(out.String(), "topsecret") || !strings.Contains(out.String(), "alice@") {
		t.Fatalf("save stdout leaked or unexpected: %q", out.String())
	}
	if !strings.Contains(errOut.String(), "MONGO_GO_PASSWORD") || !strings.Contains(errOut.String(), "-p") {
		t.Fatalf("save stderr missing password policy warning: %q", errOut.String())
	}

	// Listing does not leak anything and shows redacted legacy profiles.
	out.Reset()
	errOut.Reset()
	opts, _, err = config.Parse([]string{"--config", cfgPath, "--list-profiles"})
	if err != nil {
		t.Fatalf("Parse list: %v", err)
	}
	if handled, code := handleProfileActionsTo(opts, &out, &errOut); !handled || code != 0 {
		t.Fatalf("list failed: code=%d stderr=%q", code, errOut.String())
	}
	if strings.Contains(out.String(), "topsecret") || !strings.Contains(out.String(), "mongodb://alice@db.example.com:27017/app") {
		t.Fatalf("list output unexpected: %q", out.String())
	}
}

func TestSaveProfileWithoutPasswordDoesNotWarn(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "profiles.json")
	opts, _, err := config.Parse([]string{
		"--config", cfgPath,
		"--save-profile", "local",
		"--host", "db.example.com",
		"app",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var out, errOut bytes.Buffer
	if handled, code := handleProfileActionsTo(opts, &out, &errOut); !handled || code != 0 {
		t.Fatalf("save failed: handled=%v code=%d stderr=%q", handled, code, errOut.String())
	}
	if !strings.Contains(out.String(), "Saved profile") {
		t.Fatalf("unexpected stdout: %q", out.String())
	}
	if strings.Contains(errOut.String(), "password was not saved") ||
		strings.Contains(errOut.String(), "MONGO_GO_PASSWORD") {
		t.Fatalf("password-free save should not print the password warning: %q", errOut.String())
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(raw), `"password"`) {
		t.Fatalf("saved profile should not contain a password field:\n%s", raw)
	}
}
