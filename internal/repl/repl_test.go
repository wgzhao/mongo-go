package repl

import (
	"bytes"
	"context"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ergochat/readline"

	"github.com/wgzhao/mongo-go/internal/client"
	"github.com/wgzhao/mongo-go/internal/config"
	"github.com/wgzhao/mongo-go/internal/engine"
	"github.com/wgzhao/mongo-go/internal/output"
)

type mockProvider struct {
	dbs   []string
	colls []string
}

func (m mockProvider) DatabaseNames() []string   { return m.dbs }
func (m mockProvider) CollectionNames() []string { return m.colls }

func toSortedStrings(rs [][]rune) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = string(r)
	}
	sort.Strings(out)
	return out
}

func TestCompleterSQLCollectionsAndKeywords(t *testing.T) {
	c := &completer{
		provider: mockProvider{
			dbs:   []string{"admin", "analytics", "app_prod"},
			colls: []string{"orders", "products", "user_logs", "users"},
		},
	}

	tests := []struct {
		name       string
		line       string
		want       []string
		wantLength int
	}{
		{
			name:       "select star from empty lists all collections",
			line:       "select * from ",
			want:       []string{"orders", "products", "user_logs", "users"},
			wantLength: 0,
		},
		{
			name:       "SELECT FROM partial collection name",
			line:       "SELECT name FROM us",
			want:       []string{"er_logs", "ers"},
			wantLength: 2,
		},
		{
			name:       "lowercase select from partial collection name",
			line:       "select * from o",
			want:       []string{"rders"},
			wantLength: 1,
		},
		{
			name:       "EXPLAIN SELECT FROM collection",
			line:       "EXPLAIN SELECT * FROM p",
			want:       []string{"roducts"},
			wantLength: 1,
		},
		{
			name:       "JOIN collection completion",
			line:       "SELECT * FROM users LEFT JOIN o",
			want:       []string{"rders"},
			wantLength: 1,
		},
		{
			name:       "INSERT INTO collection completion",
			line:       "INSERT INTO us",
			want:       []string{"er_logs", "ers"},
			wantLength: 2,
		},
		{
			name:       "UPDATE collection completion",
			line:       "update u",
			want:       []string{"ser_logs", "sers"},
			wantLength: 1,
		},
		{
			name:       "DELETE FROM collection completion",
			line:       "DELETE FROM ",
			want:       []string{"orders", "products", "user_logs", "users"},
			wantLength: 0,
		},
		{
			name:       "multi-line SQL FROM continuation",
			line:       "  FROM us",
			want:       []string{"er_logs", "ers"},
			wantLength: 2,
		},
		{
			name:       "multi-statement line after semicolon",
			line:       "use app_prod; select * from us",
			want:       []string{"er_logs", "ers"},
			wantLength: 2,
		},
		{
			name:       "multi-statement SQL after semicolon",
			line:       "select 1; select * from o",
			want:       []string{"rders"},
			wantLength: 1,
		},
		{
			name:       "multi-byte UTF-8 whitespace after FROM",
			line:       "select * from\u3000",
			want:       []string{"orders", "products", "user_logs", "users"},
			wantLength: 0,
		},
		{
			name:       "SQL clause keyword completion lowercase",
			line:       "select * from users wh",
			want:       []string{"ere "},
			wantLength: 2,
		},
		{
			name:       "SQL clause keyword completion uppercase",
			line:       "SELECT * FROM users ORD",
			want:       []string{"ER BY "},
			wantLength: 3,
		},
		{
			name:       "use database case-insensitive",
			line:       "USE a",
			want:       []string{"dmin", "nalytics", "pp_prod"},
			wantLength: 1,
		},
		{
			name:       "show target completion",
			line:       "SHOW d",
			want:       []string{"atabases", "bs"},
			wantLength: 1,
		},
		{
			name:       "format target completion",
			line:       "\\format j",
			want:       []string{"son"},
			wantLength: 1,
		},
		{
			name:       "format csv completion",
			line:       "\\format c",
			want:       []string{"sv"},
			wantLength: 1,
		},
		{
			name:       "format vertical completion",
			line:       "\\format ve",
			want:       []string{"rtical"},
			wantLength: 2,
		},
		{
			name:       "timing on/off completion",
			line:       "\\timing o",
			want:       []string{"ff", "n"},
			wantLength: 1,
		},
		{
			name:       "top-level lowercase select verb",
			line:       "sel",
			want:       []string{"ect "},
			wantLength: 3,
		},
		{
			name:       "top-level lowercase with verb",
			line:       "wi",
			want:       []string{"th "},
			wantLength: 2,
		},
		{
			name:       "WITH CTE collection completion",
			line:       "WITH paid AS (SELECT * FROM o",
			want:       []string{"rders"},
			wantLength: 1,
		},
		{
			name:       "CROSS JOIN keyword completion",
			line:       "SELECT * FROM orders CROSS ",
			want:       []string{"JOIN "},
			wantLength: 0,
		},
		{
			name:       "UNNEST keyword completion",
			line:       "SELECT * FROM orders, un",
			want:       []string{"nest("},
			wantLength: 2,
		},
		{
			name:       "CASE WHEN keyword completion",
			line:       "SELECT cas",
			want:       []string{"e when "},
			wantLength: 3,
		},
		{
			name:       "ON CONFLICT keyword completion",
			line:       "INSERT INTO users (_id) VALUES (1) ON con",
			want:       []string{"flict ("},
			wantLength: 3,
		},
		{
			name:       "db collection and method completion preserved",
			line:       "db.us",
			want:       []string{"er_logs", "ers"},
			wantLength: 2,
		},
		{
			name:       "db collection method completion preserved",
			line:       "db.users.findO",
			want:       []string{"ne(", "neAndDelete(", "neAndReplace(", "neAndUpdate("},
			wantLength: 5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, gotLen := c.Do([]rune(tc.line), len([]rune(tc.line)))
			if gotLen != tc.wantLength {
				t.Fatalf("Do(%q) length = %d, want %d", tc.line, gotLen, tc.wantLength)
			}
			gotSorted := toSortedStrings(got)
			wantSorted := append([]string(nil), tc.want...)
			sort.Strings(wantSorted)
			if !reflect.DeepEqual(gotSorted, wantSorted) {
				t.Fatalf("Do(%q) = %v, want %v", tc.line, gotSorted, wantSorted)
			}
		})
	}
}

func TestFilterInputRuneMacOSOptionKeys(t *testing.T) {
	tests := []struct {
		in   rune
		want rune
	}{
		{'ƒ', readline.MetaForward},
		{'∫', readline.MetaBackward},
		{'∂', readline.MetaDelete},
		{'˙', readline.MetaBackspace},
		{'†', '†'}, // MetaTranspose is not implemented in ergochat/readline v0.1.3
		{'a', 'a'},
	}
	for _, tc := range tests {
		got, ok := filterInputRune(tc.in)
		if !ok || got != tc.want {
			t.Errorf("filterInputRune(%q) = (%v, %v), want (%v, true)", tc.in, got, ok, tc.want)
		}
	}
}

func TestStartInterruptHandlerStopsCleanly(t *testing.T) {
	opts, _, err := config.Parse([]string{"--nodb"})
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	sess, err := client.Connect(context.Background(), opts)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}

	ctx, cancel := sess.OpContext()
	defer cancel()

	sigCh := make(chan os.Signal, 1)
	var errOut bytes.Buffer
	stop := startInterruptHandler(sigCh, sess, &errOut)

	sigCh <- os.Interrupt
	<-ctx.Done()
	// Calling stop() must terminate the goroutine cleanly without closing sigCh.
	stop()

	if !strings.Contains(errOut.String(), "Operation cancelled.") {
		t.Fatalf("expected cancellation message, got %q", errOut.String())
	}
}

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

func TestMongoshCompatCompletionAndHighlighting(t *testing.T) {
	c := &completer{provider: mockProvider{dbs: []string{"admin"}, colls: []string{"users"}}}

	got, length := c.Do([]rune("db.getMo"), len([]rune("db.getMo")))
	if length != len("getMo") {
		t.Fatalf("db.getMo completion length = %d, want %d", length, len("getMo"))
	}
	if txt := strings.Join(toSortedStrings(got), ","); txt != "ngo()" {
		t.Fatalf("db.getMo completion = %q, want %q", txt, "ngo()")
	}

	got, length = c.Do([]rune("EJSON.str"), len([]rune("EJSON.str")))
	if length != len("str") {
		t.Fatalf("EJSON.str completion length = %d, want %d", length, len("str"))
	}
	if txt := strings.Join(toSortedStrings(got), ","); txt != "ingify(" {
		t.Fatalf("EJSON.str completion = %q, want %q", txt, "ingify(")
	}

	got, length = c.Do([]rune("EJSON.pa"), len([]rune("EJSON.pa")))
	if length != len("pa") {
		t.Fatalf("EJSON.pa completion length = %d, want %d", length, len("pa"))
	}
	if txt := strings.Join(toSortedStrings(got), ","); txt != "rse(" {
		t.Fatalf("EJSON.pa completion = %q, want %q", txt, "rse(")
	}

	highlighted := string(highlightLine([]rune(`EJSON.stringify({ _id: ObjectId("507f1f77bcf86cd799439011") })`), highlightState{}))
	if !strings.Contains(highlighted, "\x1b[") {
		t.Fatalf("expected EJSON/ObjectId line to be highlighted, got %q", highlighted)
	}
	if !strings.Contains(highlighted, "EJSON") || !strings.Contains(highlighted, "ObjectId") {
		t.Fatalf("highlighting altered identifiers: %q", highlighted)
	}
}
