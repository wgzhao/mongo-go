package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func decodeExplain(t *testing.T, raw string) explainResult {
	t.Helper()
	var res explainResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal explainResult failed: %v (raw=%s)", err, raw)
	}
	return res
}

func TestExplainSQL(t *testing.T) {
	tests := []struct {
		name         string
		query        string
		wantOK       bool
		wantKind     string
		wantContains string
		wantWarn     bool
	}{
		{
			name:         "basic find",
			query:        "SELECT name, age FROM users WHERE age >= 25 ORDER BY age DESC LIMIT 10;",
			wantOK:       true,
			wantKind:     "find",
			wantContains: "db.users.find(",
		},
		{
			name:         "CTE and IN subquery",
			query:        "WITH paid AS (SELECT userId, SUM(amount) AS total FROM orders WHERE status = 'paid' GROUP BY userId) SELECT u.name, p.total FROM users u LEFT JOIN paid p ON u._id = p.userId WHERE u._id IN (SELECT userId FROM paid WHERE total >= 100);",
			wantOK:       true,
			wantKind:     "aggregate",
			wantContains: "$lookup",
		},
		{
			name:         "UNNEST with ordinality",
			query:        "SELECT o.id, t.tag, t.pos FROM orders o CROSS JOIN UNNEST(o.tags) WITH ORDINALITY AS t(tag, pos);",
			wantOK:       true,
			wantKind:     "aggregate",
			wantContains: "$unwind",
		},
		{
			name:         "INSERT ON CONFLICT UPSERT",
			query:        "INSERT INTO users (_id, name, visits) VALUES (1, 'Alice', 1) ON CONFLICT (_id) DO UPDATE SET name = EXCLUDED.name, visits = visits + 1;",
			wantOK:       true,
			wantKind:     "upsert",
			wantContains: "db.users.updateOne(",
		},
		{
			name:         "CASE WHEN and scalar functions",
			query:        "SELECT YEAR(createdAt) AS yr, SUM(CASE WHEN status = 'paid' THEN amount ELSE 0 END) AS paid_total FROM orders GROUP BY yr;",
			wantOK:       true,
			wantKind:     "aggregate",
			wantContains: "$switch",
		},
		{
			name:         "ObjectId auto-coercion warning",
			query:        "SELECT * FROM users WHERE _id = '656565656565656565656565';",
			wantOK:       true,
			wantKind:     "find",
			wantContains: "$oid",
			wantWarn:     true,
		},
		{
			name:         "DELETE without WHERE compiles to full-collection delete",
			query:        "DELETE FROM users;",
			wantOK:       true,
			wantKind:     "delete",
			wantContains: "deleteMany({})",
		},
		{
			name:         "parse error on invalid SQL",
			query:        "SELECT FROM",
			wantOK:       false,
			wantContains: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			res := decodeExplain(t, explainSQL(tc.query))
			if res.OK != tc.wantOK {
				t.Fatalf("explainSQL(%q).OK = %v, want %v (err=%q)", tc.query, res.OK, tc.wantOK, res.Error)
			}
			if tc.wantOK {
				if res.Kind != tc.wantKind {
					t.Errorf("Kind = %q, want %q", res.Kind, tc.wantKind)
				}
				if tc.wantContains != "" && !strings.Contains(res.Output, tc.wantContains) {
					t.Errorf("Output %q does not contain %q", res.Output, tc.wantContains)
				}
				if tc.wantWarn && len(res.Warnings) == 0 {
					t.Errorf("expected compiler warning, got none")
				}
			} else if tc.wantContains != "" && !strings.Contains(res.Error, tc.wantContains) {
				t.Errorf("Error %q does not contain %q", res.Error, tc.wantContains)
			}
		})
	}
}

func TestExplainSQLStructuredSyntaxError(t *testing.T) {
	res := decodeExplain(t, explainSQL("SELECT * FORM users"))
	if res.OK {
		t.Fatal("expected parse failure")
	}
	if res.Stage != "parse" {
		t.Fatalf("Stage = %q, want parse", res.Stage)
	}
	for _, want := range []string{
		"SQL syntax error at line 1, column 10:",
		"near: SELECT * FORM users",
		"hint: FORM → FROM",
	} {
		if !strings.Contains(res.Error, want) {
			t.Fatalf("Error = %q, want substring %q", res.Error, want)
		}
	}
}
