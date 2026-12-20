package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/output"
)

func newTestHardeningEngine(t *testing.T) (*Engine, *bytes.Buffer) {
	t.Helper()
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	var buf bytes.Buffer
	return New(sess, output.New(&buf, "", false)), &buf
}

func TestInterruptJSWhileLoop(t *testing.T) {
	eng, buf := newTestHardeningEngine(t)

	done := make(chan error, 1)
	go func() {
		_, err := eng.Eval("while (true) {}")
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !eng.InterruptJS() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for JS execution to become interruptible")
		}
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error when interrupting infinite loop, got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("infinite JS loop did not terminate after InterruptJS")
	}

	// Engine must recover cleanly for subsequent evaluations.
	buf.Reset()
	if _, err := eng.Eval("1 + 2"); err != nil {
		t.Fatalf("subsequent Eval failed after interrupt: %v", err)
	}
	if !strings.Contains(buf.String(), "3") {
		t.Fatalf("expected 3 in output, got %q", buf.String())
	}
}

func TestInterruptJSSleep(t *testing.T) {
	eng, buf := newTestHardeningEngine(t)

	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := eng.Eval("sleep(60000)")
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for !eng.InterruptJS() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for sleep() to become interruptible")
		}
		time.Sleep(5 * time.Millisecond)
	}

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected error when interrupting sleep(), got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sleep() did not terminate after InterruptJS")
	}

	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("sleep() took too long to interrupt: %v", elapsed)
	}

	buf.Reset()
	if _, err := eng.Eval("40 + 2"); err != nil {
		t.Fatalf("subsequent Eval failed after sleep interrupt: %v", err)
	}
	if !strings.Contains(buf.String(), "42") {
		t.Fatalf("expected 42 in output, got %q", buf.String())
	}
}

func TestJSCallStackLimit(t *testing.T) {
	eng, _ := newTestHardeningEngine(t)
	_, err := eng.Eval("(function f() { return f(); })()")
	if err == nil {
		t.Fatal("expected stack overflow error, got nil")
	}
}

func TestReadBoundedFileLimits(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.txt")
	if err := os.WriteFile(small, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := readBoundedFile(small, 10)
	if err != nil {
		t.Fatalf("unexpected error reading small file: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("expected 'hello', got %q", string(data))
	}

	if _, err := readBoundedFile(small, 3); err == nil || !strings.Contains(err.Error(), "exceeds maximum allowed size") {
		t.Fatalf("expected size limit error, got %v", err)
	}

	// Directory is not a regular file.
	if _, err := readBoundedFile(dir, 1024); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("expected non-regular file error for directory, got %v", err)
	}

	if runtime.GOOS != "windows" {
		if _, err := readBoundedFile("/dev/zero", 1024); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("expected non-regular file error for /dev/zero, got %v", err)
		}
	}
}

func TestLoadRecursionDepthLimit(t *testing.T) {
	eng, _ := newTestHardeningEngine(t)
	dir := t.TempDir()
	self := filepath.Join(dir, "self.js")
	script := "load(" + `"` + filepath.ToSlash(self) + `"` + ");\n"
	if err := os.WriteFile(self, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	err := eng.EvalFile(self)
	if err == nil || !strings.Contains(err.Error(), "maximum nesting depth") {
		t.Fatalf("expected maximum nesting depth error, got %v", err)
	}
}

func TestWriteGuardP0Hardening(t *testing.T) {
	g := NewWriteGuard()
	nonREPL := SafetyPolicy{}

	cases := []struct {
		name     string
		cmd      bson.D
		wantCat  OpCategory
		wantWarn string
	}{
		{
			name: "raw delete empty filter limit 0 is destructive",
			cmd: bson.D{
				{Key: "delete", Value: "users"},
				{Key: "deletes", Value: bson.A{
					bson.D{{Key: "q", Value: bson.D{}}, {Key: "limit", Value: 0}},
				}},
			},
			wantCat:  OpDestructive,
			wantWarn: "DELETE ALL DOCUMENTS",
		},
		{
			name: "raw delete empty filter limit 1 is plain write",
			cmd: bson.D{
				{Key: "delete", Value: "users"},
				{Key: "deletes", Value: bson.A{
					bson.D{{Key: "q", Value: bson.D{}}, {Key: "limit", Value: 1}},
				}},
			},
			wantCat: OpWrite,
		},
		{
			name: "raw delete non-empty filter limit 0 is plain write",
			cmd: bson.D{
				{Key: "delete", Value: "users"},
				{Key: "deletes", Value: bson.A{
					bson.D{{Key: "q", Value: bson.D{{Key: "active", Value: false}}}, {Key: "limit", Value: 0}},
				}},
			},
			wantCat: OpWrite,
		},
		{
			name: "raw update empty filter multi true is destructive",
			cmd: bson.D{
				{Key: "update", Value: "users"},
				{Key: "updates", Value: bson.A{
					bson.D{
						{Key: "q", Value: bson.D{}},
						{Key: "u", Value: bson.D{{Key: "$set", Value: bson.D{{Key: "x", Value: 1}}}}},
						{Key: "multi", Value: true},
					},
				}},
			},
			wantCat:  OpDestructive,
			wantWarn: "UPDATE ALL DOCUMENTS",
		},
		{
			name: "raw update empty filter multi false is plain write",
			cmd: bson.D{
				{Key: "update", Value: "users"},
				{Key: "updates", Value: bson.A{
					bson.D{
						{Key: "q", Value: bson.D{}},
						{Key: "u", Value: bson.D{{Key: "$set", Value: bson.D{{Key: "x", Value: 1}}}}},
						{Key: "multi", Value: false},
					},
				}},
			},
			wantCat: OpWrite,
		},
		{
			name:     "shutdown is destructive",
			cmd:      bson.D{{Key: "shutdown", Value: 1}},
			wantCat:  OpDestructive,
			wantWarn: "SHUT DOWN",
		},
		{
			name:     "replSetStepDown is destructive",
			cmd:      bson.D{{Key: "replSetStepDown", Value: 60}},
			wantCat:  OpDestructive,
			wantWarn: "STEP DOWN",
		},
		{
			name:     "replSetReconfig is destructive",
			cmd:      bson.D{{Key: "replSetReconfig", Value: bson.D{{Key: "_id", Value: "rs0"}}}},
			wantCat:  OpDestructive,
			wantWarn: "RECONFIGURE",
		},
		{
			name:     "fsync with lock true is destructive",
			cmd:      bson.D{{Key: "fsync", Value: 1}, {Key: "lock", Value: true}},
			wantCat:  OpDestructive,
			wantWarn: "LOCK",
		},
		{
			name:    "fsync without lock is plain write",
			cmd:     bson.D{{Key: "fsync", Value: 1}},
			wantCat: OpWrite,
		},
		{
			name:    "killOp remains plain write",
			cmd:     bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: 42}},
			wantCat: OpWrite,
		},
		{
			name: "aggregate $facet branch with $out is destructive",
			cmd: bson.D{
				{Key: "aggregate", Value: "orders"},
				{Key: "pipeline", Value: bson.A{
					bson.D{{Key: "$facet", Value: bson.D{
						{Key: "branchA", Value: bson.A{bson.D{{Key: "$out", Value: "leaked"}}}},
					}}},
				}},
			},
			wantCat:  OpDestructive,
			wantWarn: "$out",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := g.Check(WriteOp{
				Kind:    OpKindCommand,
				DB:      "shop",
				Command: tc.cmd,
			}, nonREPL)
			if res.Category != tc.wantCat {
				t.Fatalf("got category %v, want %v", res.Category, tc.wantCat)
			}
			if tc.wantWarn != "" && !strings.Contains(res.Warning, tc.wantWarn) {
				t.Fatalf("expected warning containing %q, got %q", tc.wantWarn, res.Warning)
			}
		})
	}

	// Also verify pipelineHasMerge detects $merge inside $facet.
	facetMerge := bson.A{
		bson.D{{Key: "$facet", Value: bson.D{
			{Key: "b", Value: bson.A{bson.D{{Key: "$merge", Value: "out"}}}},
		}}},
	}
	if !pipelineHasMerge(facetMerge) || classifyPipeline(facetMerge) != OpWrite {
		t.Fatalf("expected $facet $merge to be detected as OpWrite")
	}
}
