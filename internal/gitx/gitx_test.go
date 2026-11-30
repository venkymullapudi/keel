package gitx_test

import (
	"testing"

	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/testutil"
)

func TestDiffRangesAndUntracked(t *testing.T) {
	tr := testutil.New(t)
	body := testutil.Lines(20)
	tr.Write("a.txt", body)
	tr.Commit("init")
	tr.Write("a.txt", testutil.Replace(testutil.Replace(body, 3, "changed"), 15, "changed"))
	tr.Write("new.txt", "hello\n")

	r, err := gitx.Open(tr.Dir)
	if err != nil {
		t.Fatal(err)
	}
	fs, err := r.Diff("HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 2 {
		t.Fatalf("want 2 files, got %+v", fs)
	}
	a := fs[0]
	if a.Path != "a.txt" || a.Added != 2 || a.Deleted != 2 {
		t.Fatalf("bad stats: %+v", a)
	}
	if len(a.Ranges) != 2 || a.Ranges[0] != (gitx.Range{3, 3}) || a.Ranges[1] != (gitx.Range{15, 15}) {
		t.Fatalf("bad ranges: %+v", a.Ranges)
	}
	if fs[1].Path != "new.txt" {
		t.Fatalf("untracked file missing: %+v", fs[1])
	}
}

func TestRangeOverlap(t *testing.T) {
	cases := []struct {
		a, b gitx.Range
		want bool
	}{
		{gitx.Range{1, 5}, gitx.Range{5, 9}, true},
		{gitx.Range{1, 5}, gitx.Range{6, 9}, true}, // adjacent edits conflict in git
		{gitx.Range{1, 5}, gitx.Range{8, 9}, false},
	}
	for _, c := range cases {
		if got := c.a.Overlaps(c.b); got != c.want {
			t.Errorf("%v overlaps %v = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestMergeConflicts(t *testing.T) {
	tr := testutil.New(t)
	body := testutil.Lines(10)
	tr.Write("f.txt", body)
	tr.Commit("init")
	tr.Git("checkout", "-q", "-b", "other")
	tr.Write("f.txt", testutil.Replace(body, 5, "theirs"))
	tr.Commit("theirs")
	tr.Git("checkout", "-q", "main")
	tr.Write("f.txt", testutil.Replace(body, 5, "ours"))
	tr.Commit("ours")

	r, _ := gitx.Open(tr.Dir)
	cs, err := r.MergeConflicts("main", "other")
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0] != "f.txt" {
		t.Fatalf("want f.txt conflict, got %v", cs)
	}
}

func TestDiffContentThatLooksLikeHeaders(t *testing.T) {
	tr := testutil.New(t)
	tr.Write("q.sql", "select 1;\n-- comment\n++ weird\nselect 2;\n")
	tr.Commit("init")
	tr.Write("q.sql", "select 1;\nselect 2;\n")
	r, _ := gitx.Open(tr.Dir)
	fs, err := r.Diff("HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Path != "q.sql" || fs[0].Deleted != 2 {
		t.Fatalf("removed lines starting with -- confused the parser: %+v", fs)
	}
}

func TestDiffUnicodePath(t *testing.T) {
	tr := testutil.New(t)
	tr.Write("résumé.txt", "a\n")
	tr.Commit("init")
	tr.Write("résumé.txt", "b\n")
	r, _ := gitx.Open(tr.Dir)
	fs, _ := r.Diff("HEAD", "")
	if len(fs) != 1 || fs[0].Path != "résumé.txt" {
		t.Fatalf("got %+v", fs)
	}
}
