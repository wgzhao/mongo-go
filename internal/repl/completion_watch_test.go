package repl

import (
	"reflect"
	"testing"
)

func TestCompleterWatchDiffOptions(t *testing.T) {
	f := newCompletionFake()
	c := newTestCompleter(f, nil)

	got, length := completeSuffixes(t, c, `\watch `)
	if length != 0 {
		t.Fatalf(`\watch length = %d`, length)
	}
	assertContainsAll(t, got, "--diff", "--no-diff", "--diff-only")

	got, length = completeSuffixes(t, c, `\watch --d`)
	if length != 3 {
		t.Fatalf(`\watch --d length = %d`, length)
	}
	if !reflect.DeepEqual(got, []string{"iff", "iff-only"}) {
		t.Fatalf(`\watch --d = %v`, got)
	}

	got, length = completeSuffixes(t, c, `\watch 0.5 --no`)
	if length != 4 {
		t.Fatalf(`\watch 0.5 --no length = %d`, length)
	}
	if !reflect.DeepEqual(got, []string{"-diff"}) {
		t.Fatalf(`\watch 0.5 --no = %v`, got)
	}

	got, _ = completeSuffixes(t, c, `\watch --diff `)
	if !reflect.DeepEqual(got, []string{"--diff-only", "--no-diff"}) {
		t.Fatalf(`\watch --diff trailing space = %v`, got)
	}
}
