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
			want:       []string{"ERE "},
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
			want:       []string{"ECT "},
			wantLength: 3,
		},
		{
			name:       "top-level lowercase with verb",
			line:       "wi",
			want:       []string{"TH "},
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
			want:       []string{"NEST("},
			wantLength: 2,
		},
		{
			name:       "CASE WHEN keyword completion",
			line:       "SELECT cas",
			want:       []string{"E WHEN "},
			wantLength: 3,
		},
		{
			name:       "ON CONFLICT keyword completion",
			line:       "INSERT INTO users (_id) VALUES (1) ON con",
			want:       []string{"FLICT ("},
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
