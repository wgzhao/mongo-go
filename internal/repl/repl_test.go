package repl

import (
	"reflect"
	"testing"

	"github.com/ergochat/readline"
)

type mockProvider struct {
	dbs   []string
	colls []string
}

func (m mockProvider) DatabaseNames() []string   { return m.dbs }
func (m mockProvider) CollectionNames() []string { return m.colls }

func toStrings(rs [][]rune) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = string(r)
	}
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
			name:       "top-level lowercase select verb",
			line:       "sel",
			want:       []string{"ect "},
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
			want:       []string{"ne(", "neAndUpdate(", "neAndReplace(", "neAndDelete("},
			wantLength: 5,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, gotLen := c.Do([]rune(tc.line), len([]rune(tc.line)))
			if gotLen != tc.wantLength {
				t.Fatalf("Do(%q) length = %d, want %d", tc.line, gotLen, tc.wantLength)
			}
			gotStr := toStrings(got)
			if !reflect.DeepEqual(gotStr, tc.want) {
				t.Fatalf("Do(%q) = %v, want %v", tc.line, gotStr, tc.want)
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
		{'†', readline.MetaTranspose},
		{'˙', readline.MetaBackspace},
		{'a', 'a'},
	}
	for _, tc := range tests {
		got, ok := filterInputRune(tc.in)
		if !ok || got != tc.want {
			t.Errorf("filterInputRune(%q) = (%v, %v), want (%v, true)", tc.in, got, ok, tc.want)
		}
	}
}
