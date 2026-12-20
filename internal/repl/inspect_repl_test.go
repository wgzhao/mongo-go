package repl

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/wgzhao/mongo-go/internal/output"
)

func TestCompleterDescribeAndShowIndexes(t *testing.T) {
	c := &completer{
		provider: mockProvider{
			dbs:   []string{"app"},
			colls: []string{"orders", "users"},
		},
	}

	tests := []struct {
		name       string
		line       string
		want       []string
		wantLength int
	}{
		{
			name:       "DESC partial collection",
			line:       "DESC us",
			want:       []string{"ers"},
			wantLength: 2,
		},
		{
			name:       "DESCRIBE empty collection",
			line:       "DESCRIBE ",
			want:       []string{"orders", "users"},
			wantLength: 0,
		},
		{
			name:       `\d partial collection`,
			line:       `\d o`,
			want:       []string{"rders"},
			wantLength: 1,
		},
		{
			name:       "DESC after collection completes LIMIT",
			line:       "DESC users ",
			want:       []string{"LIMIT "},
			wantLength: 0,
		},
		{
			name:       "DESC lowercase LIMIT prefix",
			line:       "desc users li",
			want:       []string{"MIT "},
			wantLength: 2,
		},
		{
			name:       "SHOW INDEXES FROM collection",
			line:       "SHOW INDEXES FROM us",
			want:       []string{"ers"},
			wantLength: 2,
		},
		{
			name:       "SHOW INDEX ON collection",
			line:       "show index on o",
			want:       []string{"rders"},
			wantLength: 1,
		},
		{
			name:       "SHOW INDEXES keyword and collection candidates",
			line:       "SHOW INDEXES ",
			want:       []string{"FROM ", "ON ", "orders", "users"},
			wantLength: 0,
		},
		{
			name:       "SHOW INDEXES direct collection",
			line:       "SHOW INDEXES us",
			want:       []string{"ers"},
			wantLength: 2,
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

	// JS assignments/method calls must not trigger collection completion as DESCRIBE.
	coll := &completer{provider: mockProvider{colls: []string{"users"}}}
	for _, line := range []string{"desc = ", "desc()", "db.desc."} {
		got, _ := coll.Do([]rune(line), len([]rune(line)))
		for _, g := range toSortedStrings(got) {
			if g == "s" || g == "ers" {
				t.Fatalf("Do(%q) unexpectedly completed collection as DESCRIBE: %v", line, toSortedStrings(got))
			}
		}
	}
}

func TestHighlightDescribeAndShowIndexes(t *testing.T) {
	t.Run("DESC and LIMIT highlighted", func(t *testing.T) {
		got := string(highlightLine([]rune("DESC users LIMIT 10"), highlightState{}))
		for _, want := range []string{
			colorWrap(output.ANSICyan, "DESC"),
			colorWrap(output.ANSICyan, "LIMIT"),
			colorWrap(output.ANSIYellow, "10"),
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("highlight missing %q:\n%q", want, got)
			}
		}
	})

	t.Run("backslash d highlighted", func(t *testing.T) {
		got := string(highlightLine([]rune(`\d users 20`), highlightState{}))
		if !strings.Contains(got, colorWrap(output.ANSICyan, `\d`)) {
			t.Fatalf("\\d not highlighted:\n%q", got)
		}
	})

	t.Run("SHOW INDEXES keywords highlighted", func(t *testing.T) {
		got := string(highlightLine([]rune("SHOW INDEXES FROM users"), highlightState{}))
		for _, kw := range []string{"SHOW", "INDEXES", "FROM"} {
			if !strings.Contains(got, colorWrap(output.ANSICyan, kw)) {
				t.Fatalf("highlight missing keyword %q:\n%q", kw, got)
			}
		}
		gotOn := string(highlightLine([]rune("show index on users"), highlightState{}))
		if !strings.Contains(gotOn, colorWrap(output.ANSICyan, "index")) ||
			!strings.Contains(gotOn, colorWrap(output.ANSICyan, "on")) {
			t.Fatalf("show index on keywords not highlighted:\n%q", gotOn)
		}
	})

	t.Run("SQL ORDER BY DESC still SQL", func(t *testing.T) {
		line := "SELECT * FROM users ORDER BY a DESC, b DESC LIMIT 1"
		got := string(highlightLine([]rune(line), highlightState{}))
		if !strings.Contains(got, colorWrap(output.ANSICyan, "SELECT")) ||
			!strings.Contains(got, colorWrap(output.ANSICyan, "ORDER")) ||
			!strings.Contains(got, colorWrap(output.ANSICyan, "DESC")) {
			t.Fatalf("SQL ORDER BY DESC highlighting changed:\n%q", got)
		}
		if st := scanHighlightState(line); !st.inSQL {
			t.Fatalf("expected SQL state for ORDER BY query, got %+v", st)
		}
	})

	t.Run("JS desc expressions not highlighted as DESCRIBE", func(t *testing.T) {
		for _, line := range []string{"desc = 1", "desc()", "var desc = 1", "db.desc.find()"} {
			got := string(highlightLine([]rune(line), highlightState{}))
			if strings.Contains(got, colorWrap(output.ANSICyan, "desc")) {
				t.Fatalf("%q must not highlight JS desc as DESCRIBE command:\n%q", line, got)
			}
		}
	})

	t.Run("comments before DESC and multi-statement", func(t *testing.T) {
		got := string(highlightLine([]rune("SELECT 1; DESC users LIMIT 5"), highlightState{}))
		if !strings.Contains(got, colorWrap(output.ANSICyan, "DESC")) ||
			!strings.Contains(got, colorWrap(output.ANSICyan, "LIMIT")) {
			t.Fatalf("DESC after semicolon not highlighted:\n%q", got)
		}
		gotAfterComment := string(highlightLine([]rune("DESC users"), scanHighlightState("-- comment")))
		if !strings.Contains(gotAfterComment, colorWrap(output.ANSICyan, "DESC")) {
			t.Fatalf("DESC after comment line not highlighted:\n%q", gotAfterComment)
		}
	})
}
