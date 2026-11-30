package term

import (
	"strings"
	"testing"
)

func TestWrap(t *testing.T) {
	got := Wrap("the quick brown fox jumps over the lazy dog", 10)
	want := []string{"the quick", "brown fox", "jumps over", "the lazy", "dog"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
	if len(Wrap("", 10)) != 0 {
		t.Fatal("empty should give no lines")
	}
}

func TestPluralAndTrunc(t *testing.T) {
	if Plural(1, "file") != "1 file" || Plural(3, "file") != "3 files" || Plural(0, "file") != "0 files" {
		t.Fatal("plural")
	}
	if Trunc("abcdef", 4) != "abc…" || Trunc("ab", 4) != "ab" {
		t.Fatal("trunc")
	}
}
