package repl

import (
	"strings"
	"testing"
)

func TestRecordHistoryRedactsBeforeSaving(t *testing.T) {
	var saved []string
	saver := func(s string) error {
		saved = append(saved, s)
		return nil
	}
	for _, line := range []string{
		`db.auth("u","p@ss")`,
		`db.auth('u', 'p@ss')`,
		`db.getSiblingDB("admin").auth("root","Secret!")`,
		`connect("mongodb://u:p@h/db").auth("u","p")`,
		`connect("mongodb://alice:Secret123@db1:27017/shop")`,
		`\connect mongodb://alice:Secret123@db1:27017/shop`,
		`\connect "mongodb://bob:Hunter2@db2:27018/app?authSource=admin"`,
		`\connect`,
		`db.users.find()`,
	} {
		if err := recordHistory(saver, line); err != nil {
			t.Fatalf("recordHistory(%q): %v", line, err)
		}
	}
	want := []string{
		`db.auth("u","***")`,
		`db.auth('u', '***')`,
		`db.getSiblingDB("admin").auth("root","***")`,
		`connect("mongodb://u:***@h/db").auth("u","***")`,
		`connect("mongodb://alice:***@db1:27017/shop")`,
		`\connect mongodb://alice:***@db1:27017/shop`,
		`\connect "mongodb://bob:***@db2:27018/app?authSource=admin"`,
		`\connect`,
		`db.users.find()`,
	}
	if len(saved) != len(want) {
		t.Fatalf("saved %d lines, want %d", len(saved), len(want))
	}
	for i := range want {
		if saved[i] != want[i] {
			t.Fatalf("saved[%d] = %q, want %q", i, saved[i], want[i])
		}
	}
}

func TestHistoryPathDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	got := HistoryPath()
	if got == "" || !strings.HasSuffix(got, ".mongo_go_history") {
		t.Fatalf("HistoryPath() = %q", got)
	}
}
