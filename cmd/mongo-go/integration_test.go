//go:build integration

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIntegrationCLIEndToEnd(t *testing.T) {
	uri := os.Getenv("MONGO_TEST_URI")
	if uri == "" {
		t.Skip("MONGO_TEST_URI not set; skipping CLI integration test")
	}

	binPath := filepath.Join(t.TempDir(), "mongo-go")
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}

	dbName := fmt.Sprintf("mongo_go_cli_it_%d", time.Now().UnixNano())
	targetURI := withDatabase(uri, dbName)

	t.Cleanup(func() {
		_ = exec.Command(binPath, targetURI, "--quiet", "--eval", "db.dropDatabase()").Run()
	})

	// 1. --eval insert & query
	out, err := exec.Command(binPath, targetURI, "--quiet", "--eval",
		`db.cli_items.insertMany([{ name: "alpha", n: NumberInt(1) }, { name: "beta", n: NumberInt(2) }])`,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("--eval insertMany failed: %v\n%s", err, string(out))
	}

	// 2. --json=relaxed returns valid Extended JSON array
	out, err = exec.Command(binPath, targetURI, "--quiet", "--json=relaxed", "--eval",
		`db.cli_items.find().sort({ n: 1 })`,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("--json=relaxed failed: %v\n%s", err, string(out))
	}
	var relaxedDocs []map[string]any
	if err := json.Unmarshal(out, &relaxedDocs); err != nil {
		t.Fatalf("relaxed EJSON is not valid JSON array: %v\n%s", err, string(out))
	}
	if len(relaxedDocs) != 2 || relaxedDocs[0]["name"] != "alpha" {
		t.Fatalf("unexpected relaxed EJSON docs: %#v", relaxedDocs)
	}

	// 3. --json=canonical preserves $numberInt
	out, err = exec.Command(binPath, targetURI, "--quiet", "--json=canonical", "--eval",
		`db.cli_items.findOne({ name: "alpha" })`,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("--json=canonical failed: %v\n%s", err, string(out))
	}
	if !json.Valid(out) || !strings.Contains(string(out), `"$numberInt": "1"`) {
		t.Fatalf("unexpected canonical EJSON output:\n%s", string(out))
	}

	// 4. -f script.js execution
	scriptPath := filepath.Join(t.TempDir(), "check.js")
	scriptContent := `
		db.cli_items.insertOne({ name: "gamma", n: NumberInt(3) });
		print("TOTAL=" + db.cli_items.countDocuments());
	`
	if err := os.WriteFile(scriptPath, []byte(scriptContent), 0o600); err != nil {
		t.Fatalf("write script: %v", err)
	}
	out, err = exec.Command(binPath, targetURI, "--quiet", "-f", scriptPath).CombinedOutput()
	if err != nil {
		t.Fatalf("-f script failed: %v\n%s", err, string(out))
	}
	if !strings.Contains(string(out), "TOTAL=3") {
		t.Fatalf("expected TOTAL=3 from -f script, got:\n%s", string(out))
	}

	// 5. stdin piping
	pipeCmd := exec.Command(binPath, targetURI, "--quiet")
	pipeCmd.Stdin = strings.NewReader("db.cli_items.countDocuments({ n: { $gte: 2 } })\n")
	out, err = pipeCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("stdin pipe failed: %v\n%s", err, string(out))
	}
	if strings.TrimSpace(string(out)) != "2" {
		t.Fatalf("expected 2 from stdin pipe, got:\n%s", string(out))
	}

	// 6. quit(3) propagates exit code 3
	quitCmd := exec.Command(binPath, targetURI, "--quiet", "--eval", "quit(3)")
	err = quitCmd.Run()
	exitErr, ok := err.(*exec.ExitError)
	if !ok || exitErr.ExitCode() != 3 {
		t.Fatalf("expected exit code 3 from quit(3), got err=%v", err)
	}
}

func withDatabase(uri, dbName string) string {
	query := ""
	base := uri
	if idx := strings.Index(uri, "?"); idx >= 0 {
		base = uri[:idx]
		query = uri[idx:]
	}
	if schemeEnd := strings.Index(base, "://"); schemeEnd >= 0 {
		if pathStart := strings.Index(base[schemeEnd+3:], "/"); pathStart >= 0 {
			base = base[:schemeEnd+3+pathStart]
		}
	}
	base = strings.TrimRight(base, "/")
	return base + "/" + dbName + query
}
