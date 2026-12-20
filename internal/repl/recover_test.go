package repl

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

func TestEvalWithRecoverCatchesPanicAndRedactsSecrets(t *testing.T) {
	shouldExit, err := evalWithRecover(func() (bool, error) {
		panic("boom mongodb://admin:supersecret@db.internal:27017/prod")
	})
	if shouldExit {
		t.Fatal("recovered panic must not exit the REPL")
	}
	if err == nil {
		t.Fatal("expected error from recovered panic")
	}
	msg := err.Error()
	if !strings.Contains(msg, "recovered from panic") {
		t.Fatalf("unexpected error message: %q", msg)
	}
	if strings.Contains(msg, "supersecret") {
		t.Fatalf("panic message leaked secret: %q", msg)
	}
}

type panickingLineEditor struct{}

func (panickingLineEditor) ReadLine() (string, error) {
	panic("readline exploded mongodb://u:topsecret@localhost/db")
}
func (panickingLineEditor) SetPrompt(string)           {}
func (panickingLineEditor) SaveToHistory(string) error { return nil }

func TestRunREPLLoopRecoversTopLevelPanic(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	defer sess.Close(context.Background())

	var out, errOut bytes.Buffer
	eng := engine.New(sess, output.New(&out, "", false))
	defer eng.Close()

	runErr := runREPLLoop(panickingLineEditor{}, replLoopConfig{
		session: sess,
		eng:     eng,
		stderr:  &errOut,
	})
	if runErr == nil {
		t.Fatal("expected error from top-level REPL panic recovery")
	}
	if !strings.Contains(runErr.Error(), "recovered from panic") {
		t.Fatalf("unexpected error: %v", runErr)
	}
	if strings.Contains(runErr.Error(), "topsecret") || strings.Contains(errOut.String(), "topsecret") {
		t.Fatalf("secret leaked in recovered panic output: err=%q stderr=%q", runErr.Error(), errOut.String())
	}
}
