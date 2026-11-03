package configbackup

import (
	"fmt"
	"strings"
	"testing"
)

func TestDiff(t *testing.T) {
	text, added, removed, ok := Diff("a\nb\nc\n", "a\nx\nc\nd\n")
	if !ok || added != 2 || removed != 1 {
		t.Fatalf("%d %d %v", added, removed, ok)
	}
	if text != " a\n-b\n+x\n c\n+d\n" {
		t.Fatalf("%q", text)
	}
	if text, added, removed, ok := Diff("same\n", "same\r\n"); !ok || text != "" || added+removed != 0 {
		t.Fatalf("line endings aren't a change: %q", text)
	}
	if _, added, removed, ok := Diff("", "a\nb\n"); !ok || added != 2 || removed != 0 {
		t.Fatalf("from nothing: %d %d", added, removed)
	}
	if _, added, removed, ok := Diff("a\nb\n", ""); !ok || added != 0 || removed != 2 {
		t.Fatalf("to nothing: %d %d", added, removed)
	}
}

func TestDiffHidesWhatsFarFromAChange(t *testing.T) {
	var before []string
	for i := range 40 {
		before = append(before, fmt.Sprintf("line %d", i))
	}
	after := append([]string{}, before...)
	after[2], after[35] = "first", "second"
	text, added, removed, ok := Diff(strings.Join(before, "\n"), strings.Join(after, "\n"))
	if !ok || added != 2 || removed != 2 {
		t.Fatalf("%d %d %v", added, removed, ok)
	}
	if strings.Count(text, "@@") != 1 || strings.Contains(text, "line 20") || !strings.Contains(text, " line 34") {
		t.Fatalf("%s", text)
	}
}

func TestDiffRefusesWhatsTooLarge(t *testing.T) {
	var a, b strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&a, "a%d\n", i)
		fmt.Fprintf(&b, "b%d\n", i)
	}
	if _, _, _, ok := Diff(a.String(), b.String()); ok {
		t.Fatal("this should be too large to compare")
	}
}
