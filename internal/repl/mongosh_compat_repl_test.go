package repl

import (
	"strings"
	"testing"
)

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
