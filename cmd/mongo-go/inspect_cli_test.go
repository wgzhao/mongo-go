package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

type cliMockInspectBackend struct {
	exists    bool
	sample    engine.InspectSampleResult
	sampleErr error
	indexes   []bson.D

	sampleCalls int
}

func newCLIMockBackend() *cliMockInspectBackend {
	return &cliMockInspectBackend{exists: true}
}

func (m *cliMockInspectBackend) CollectionExists(ctx context.Context, dbName, collName string) (bool, bool, error) {
	return m.exists, true, nil
}

func (m *cliMockInspectBackend) SampleDocuments(ctx context.Context, dbName, collName string, limit int, random bool) (engine.InspectSampleResult, error) {
	m.sampleCalls++
	return m.sample, m.sampleErr
}

func (m *cliMockInspectBackend) ListIndexes(ctx context.Context, dbName, collName string) ([]bson.D, error) {
	return m.indexes, nil
}

func fixedCLISample() engine.InspectSampleResult {
	oid, _ := bson.ObjectIDFromHex("656565656565656565656565")
	return engine.InspectSampleResult{
		Docs: []bson.D{
			{
				{Key: "_id", Value: oid},
				{Key: "name", Value: "Alice"},
				{Key: "profile", Value: bson.D{{Key: "city", Value: "Beijing"}}},
			},
			{
				{Key: "_id", Value: oid},
				{Key: "name", Value: "Bob"},
				{Key: "profile", Value: bson.D{{Key: "city", Value: "Shanghai"}}},
			},
		},
		TotalDocs:      250,
		RandomSample:   true,
		TotalEstimated: true,
	}
}

func newInspectCLIEngine(t *testing.T, jsonMode string, backend engine.InspectBackend) (*engine.Engine, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var outBuf, errBuf bytes.Buffer
	eng := engine.New(sess, output.New(&outBuf, jsonMode, false))
	eng.SetErrOut(&errBuf)
	eng.SetInspectBackend(backend)
	t.Cleanup(func() {
		_ = eng.Close()
		_ = sess.Close(context.Background())
	})
	return eng, &outBuf, &errBuf
}

func TestDescribeCLIEvalMode(t *testing.T) {
	t.Run("table_output_and_determinism", func(t *testing.T) {
		run := func() (string, string, int, bool) {
			backend := newCLIMockBackend()
			backend.sample = fixedCLISample()
			eng, out, errOut := newInspectCLIEngine(t, "", backend)
			code, done := evalExprsTo(eng, []string{"DESCRIBE users"}, errOut)
			return out.String(), errOut.String(), code, done
		}
		out1, err1, code1, done1 := run()
		out2, err2, code2, done2 := run()
		if code1 != 0 || done1 || code2 != 0 || done2 {
			t.Fatalf("eval exit codes = (%d,%v)/(%d,%v), want 0,false", code1, done1, code2, done2)
		}
		if err1 != "" || err2 != "" {
			t.Fatalf("table mode stderr should be empty: %q / %q", err1, err2)
		}
		if out1 != out2 {
			t.Fatalf("DESCRIBE output must be deterministic:\n--- run1 ---\n%s\n--- run2 ---\n%s", out1, out2)
		}
		for _, want := range []string{"profile.city", "Sampled 2 of ~250 documents (random sample)"} {
			if !strings.Contains(out1, want) {
				t.Fatalf("stdout missing %q:\n%s", want, out1)
			}
		}
	})

	t.Run("structured_stdout_pure_data_stderr_sample_note", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			jsonMode     string
			presetFormat string
			evalCmd      string
		}{
			{"global_json_relaxed", "relaxed", "", "DESCRIBE users"},
			{"format_csv", "", "csv", "DESCRIBE users"},
			{"format_tsv", "", "tsv", "DESC users"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				backend := newCLIMockBackend()
				backend.sample = fixedCLISample()
				eng, out, errOut := newInspectCLIEngine(t, tc.jsonMode, backend)
				if tc.presetFormat != "" {
					if _, err := eng.Eval(`\format ` + tc.presetFormat); err != nil {
						t.Fatalf("preset format: %v", err)
					}
					out.Reset()
					errOut.Reset()
				}
				code, done := evalExprsTo(eng, []string{tc.evalCmd}, errOut)
				if code != 0 || done {
					t.Fatalf("exit code = %d done=%v, stderr=%q", code, done, errOut.String())
				}
				stdout := out.String()
				if strings.Contains(stdout, "Sampled") || strings.Contains(stdout, "SQL output format set") {
					t.Fatalf("stdout must be pure row data, got:\n%s", stdout)
				}
				if !strings.Contains(errOut.String(), "Sampled 2 of ~250 documents (random sample)") {
					t.Fatalf("stderr missing sample note: %q", errOut.String())
				}
				switch tc.name {
				case "global_json_relaxed":
					var rows []map[string]any
					if err := json.Unmarshal([]byte(stdout), &rows); err != nil || len(rows) == 0 {
						t.Fatalf("stdout is not pure JSON data: err=%v\n%s", err, stdout)
					}
				case "format_csv":
					if !strings.HasPrefix(stdout, "field,types,presence,example\n") {
						t.Fatalf("stdout is not pure CSV data:\n%s", stdout)
					}
				case "format_tsv":
					if !strings.HasPrefix(stdout, "field\ttypes\tpresence\texample\n") {
						t.Fatalf("stdout is not pure TSV data:\n%s", stdout)
					}
				}
			})
		}
	})

	t.Run("invalid_limit_exit_1", func(t *testing.T) {
		for _, expr := range []string{"DESC users LIMIT 0", "DESCRIBE users LIMIT 99999", "\\d users LIMIT abc"} {
			backend := newCLIMockBackend()
			backend.sample = fixedCLISample()
			eng, out, errOut := newInspectCLIEngine(t, "", backend)
			code, done := evalExprsTo(eng, []string{expr}, errOut)
			if code != 1 || !done {
				t.Fatalf("eval(%q) = code %d done=%v, want 1,true", expr, code, done)
			}
			if out.Len() != 0 {
				t.Fatalf("eval(%q) stdout = %q, want empty", expr, out.String())
			}
			if !strings.HasPrefix(errOut.String(), "Error: ") {
				t.Fatalf("eval(%q) stderr must contain clear error, got %q", expr, errOut.String())
			}
			if backend.sampleCalls != 0 {
				t.Fatalf("eval(%q) must not sample invalid limit", expr)
			}
		}
	})

	t.Run("missing_collection_exit_1", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.exists = false
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		code, done := evalExprsTo(eng, []string{"DESCRIBE missing"}, errOut)
		if code != 1 || !done {
			t.Fatalf("exit code = %d done=%v, want 1,true", code, done)
		}
		if !strings.Contains(errOut.String(), `Error: Collection "test.missing" not found.`) {
			t.Fatalf("stderr = %q, want exact not-found message", errOut.String())
		}
		if out.Len() != 0 {
			t.Fatalf("stdout should be empty, got %q", out.String())
		}
	})

	t.Run("empty_collection_exit_0", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.sample = engine.InspectSampleResult{Docs: nil, TotalDocs: 0}
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		code, done := evalExprsTo(eng, []string{"DESCRIBE empty"}, errOut)
		if code != 0 || done {
			t.Fatalf("exit code = %d done=%v, want 0,false", code, done)
		}
		want := `Collection "test.empty" is empty (0 documents).`
		if strings.TrimSpace(out.String()) != want {
			t.Fatalf("stdout = %q, want %q", out.String(), want)
		}
		if errOut.Len() != 0 {
			t.Fatalf("stderr should be empty, got %q", errOut.String())
		}
	})
}

func TestDescribeCLIFileMode(t *testing.T) {
	t.Run("sql_file_table", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.sample = fixedCLISample()
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		filePath := filepath.Join(t.TempDir(), "inspect.sql")
		if err := os.WriteFile(filePath, []byte("-- inspect schema\nDESCRIBE users;\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		code, exited := evalFilesTo(eng, []string{filePath}, errOut)
		if code != 0 || exited {
			t.Fatalf("evalFilesTo = (%d,%v), stderr=%q", code, exited, errOut.String())
		}
		if !strings.Contains(out.String(), "profile.city") || !strings.Contains(out.String(), "Sampled 2 of ~250 documents (random sample)") {
			t.Fatalf("unexpected file-mode stdout:\n%s", out.String())
		}
		if errOut.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("sql_file_structured_pure_stdout", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.sample = fixedCLISample()
		eng, out, errOut := newInspectCLIEngine(t, "relaxed", backend)
		filePath := filepath.Join(t.TempDir(), "inspect.sql")
		if err := os.WriteFile(filePath, []byte("DESC users; -- trailing\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		code, exited := evalFilesTo(eng, []string{filePath}, errOut)
		if code != 0 || exited {
			t.Fatalf("evalFilesTo = (%d,%v), stderr=%q", code, exited, errOut.String())
		}
		if strings.Contains(out.String(), "Sampled") {
			t.Fatalf("structured file-mode stdout must be pure data:\n%s", out.String())
		}
		var rows []map[string]any
		if err := json.Unmarshal([]byte(out.String()), &rows); err != nil || len(rows) == 0 {
			t.Fatalf("stdout is not pure JSON: err=%v\n%s", err, out.String())
		}
		if !strings.Contains(errOut.String(), "Sampled 2 of ~250 documents (random sample)") {
			t.Fatalf("stderr missing sample note: %q", errOut.String())
		}
	})

	t.Run("sql_file_missing_collection_exit_1", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.exists = false
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		filePath := filepath.Join(t.TempDir(), "missing.sql")
		if err := os.WriteFile(filePath, []byte("DESCRIBE missing;\n"), 0600); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
		code, exited := evalFilesTo(eng, []string{filePath}, errOut)
		if code != 1 || !exited {
			t.Fatalf("evalFilesTo = (%d,%v), want 1,true", code, exited)
		}
		if !strings.Contains(errOut.String(), `Error: Collection "test.missing" not found.`) {
			t.Fatalf("stderr = %q", errOut.String())
		}
		if out.Len() != 0 {
			t.Fatalf("stdout should be empty, got %q", out.String())
		}
	})
}

func TestDescribeCLIStdinMode(t *testing.T) {
	t.Run("stdin_table_and_multi_statement", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.sample = fixedCLISample()
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		input := "EXPLAIN SELECT name FROM users WHERE age > 20; DESC users\n"
		if code := evalStdinTo(strings.NewReader(input), eng, errOut); code != 0 {
			t.Fatalf("stdin code = %d, stderr=%q", code, errOut.String())
		}
		got := out.String()
		if !strings.Contains(got, `db.users.find({"age":{"$gt":20}}`) ||
			!strings.Contains(got, "profile.city") ||
			!strings.Contains(got, "Sampled 2 of ~250 documents (random sample)") {
			t.Fatalf("unexpected stdin output:\n%s", got)
		}
		if errOut.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("stdin_structured_pure_stdout", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.sample = fixedCLISample()
		eng, out, errOut := newInspectCLIEngine(t, "relaxed", backend)
		if code := evalStdinTo(strings.NewReader("DESCRIBE users\n"), eng, errOut); code != 0 {
			t.Fatalf("stdin code = %d, stderr=%q", code, errOut.String())
		}
		if strings.Contains(out.String(), "Sampled") {
			t.Fatalf("structured stdin stdout must be pure JSON:\n%s", out.String())
		}
		var rows []map[string]any
		if err := json.Unmarshal([]byte(out.String()), &rows); err != nil || len(rows) == 0 {
			t.Fatalf("stdout is not pure JSON: err=%v\n%s", err, out.String())
		}
		if !strings.Contains(errOut.String(), "Sampled 2 of ~250 documents (random sample)") {
			t.Fatalf("stderr missing sample note: %q", errOut.String())
		}
	})

	t.Run("stdin_invalid_limit_exit_1", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.sample = fixedCLISample()
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		if code := evalStdinTo(strings.NewReader("DESC users LIMIT 0\n"), eng, errOut); code != 1 {
			t.Fatalf("stdin code = %d, want 1", code)
		}
		stderr := errOut.String()
		if out.Len() != 0 ||
			!strings.Contains(stderr, "Error: SQL syntax error at line 1, column 18: LIMIT 0 out of range") ||
			!strings.Contains(stderr, "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]") {
			t.Fatalf("stdout=%q stderr=%q", out.String(), stderr)
		}
		if backend.sampleCalls != 0 {
			t.Fatalf("invalid limit must not sample")
		}
	})

	t.Run("stdin_bare_desc_exit_1_with_hint", func(t *testing.T) {
		backend := newCLIMockBackend()
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		if code := evalStdinTo(strings.NewReader("desc\n"), eng, errOut); code != 1 {
			t.Fatalf("stdin bare desc code = %d, want 1", code)
		}
		stderr := errOut.String()
		if out.Len() != 0 ||
			!strings.Contains(stderr, "SQL syntax error at line 1, column 1: missing collection name") ||
			!strings.Contains(stderr, "hint: usage: DESCRIBE <collection> [LIMIT <1-10000>]") {
			t.Fatalf("stdout=%q stderr=%q", out.String(), stderr)
		}

		// Multi-line --eval input keeps accurate line/column after leading comment.
		eng2, out2, errOut2 := newInspectCLIEngine(t, "", backend)
		code, done := evalExprsTo(eng2, []string{"-- header\ndesc"}, errOut2)
		if code != 1 || !done || out2.Len() != 0 ||
			!strings.Contains(errOut2.String(), "SQL syntax error at line 2, column 1: missing collection name") {
			t.Fatalf("eval bare desc: code=%d done=%v stdout=%q stderr=%q", code, done, out2.String(), errOut2.String())
		}
	})

	t.Run("stdin_missing_collection_exit_1", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.exists = false
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		if code := evalStdinTo(strings.NewReader("DESCRIBE missing\n"), eng, errOut); code != 1 {
			t.Fatalf("stdin code = %d, want 1", code)
		}
		if out.Len() != 0 || !strings.Contains(errOut.String(), `Error: Collection "test.missing" not found.`) {
			t.Fatalf("stdout=%q stderr=%q", out.String(), errOut.String())
		}
	})

	t.Run("stdin_show_indexes_empty_exit_0", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.indexes = nil
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		if code := evalStdinTo(strings.NewReader("SHOW INDEXES FROM users\n"), eng, errOut); code != 0 {
			t.Fatalf("stdin code = %d, stderr=%q", code, errOut.String())
		}
		if !strings.Contains(out.String(), `No indexes found on collection "test.users".`) {
			t.Fatalf("unexpected stdout: %q", out.String())
		}
		if errOut.Len() != 0 {
			t.Fatalf("unexpected stderr: %q", errOut.String())
		}
	})

	t.Run("stdin_show_indexes_missing_collection_exit_1", func(t *testing.T) {
		backend := newCLIMockBackend()
		backend.exists = false
		eng, out, errOut := newInspectCLIEngine(t, "", backend)
		if code := evalStdinTo(strings.NewReader("SHOW INDEXES FROM missing\n"), eng, errOut); code != 1 {
			t.Fatalf("stdin code = %d, want 1", code)
		}
		if out.Len() != 0 || !strings.Contains(errOut.String(), `Error: Collection "test.missing" not found.`) {
			t.Fatalf("stdout=%q stderr=%q", out.String(), errOut.String())
		}
	})
}
