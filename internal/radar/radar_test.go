package radar_test

import (
	"testing"
	"time"

	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/intent"
	"github.com/venkymullapudi/keel/internal/radar"
	"github.com/venkymullapudi/keel/internal/testutil"
)

// setup: main has shared.txt (40 lines) and other.txt; teammate branch edits
// shared.txt line 10, declares scope "docs/", and we are on "me".
func setup(t *testing.T) (*testutil.Repo, *intent.Store) {
	tr := testutil.New(t)
	body := testutil.Lines(40)
	tr.Write("shared.txt", body)
	tr.Write("other.txt", testutil.Lines(5))
	tr.Write("docs/guide.md", "guide\n")
	tr.Commit("init")

	r, _ := gitx.Open(tr.Dir)
	s := &intent.Store{Repo: r}
	tr.Git("checkout", "-q", "-b", "alice/feature")
	if err := s.Save(&intent.Intent{ID: "k-alice1", Title: "Alice's feature", Author: "Alice <a@x>", Agent: "claude-code",
		Scope: []string{"docs/"}, Status: intent.Active, CreatedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	tr.Write("shared.txt", testutil.Replace(body, 10, "alice"))
	tr.Commit("alice work")
	tr.Git("checkout", "-q", "main")
	tr.Git("checkout", "-q", "-b", "me")
	return tr, s
}

func TestConflictOnSameLines(t *testing.T) {
	tr, s := setup(t)
	tr.Write("shared.txt", testutil.Replace(testutil.Lines(40), 10, "me"))
	rep, err := radar.Scan(s.Repo, s, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Collisions) != 1 {
		t.Fatalf("want 1 collision, got %+v", rep.Collisions)
	}
	c := rep.Collisions[0]
	if c.Level != radar.Conflict || c.Path != "shared.txt" || c.Ref != "alice/feature" || c.Intent != "Alice's feature" || c.Agent != "claude-code" || c.Author != "Alice" {
		t.Fatalf("bad collision: %+v", c)
	}
}

func TestOverlapOnDifferentLines(t *testing.T) {
	tr, s := setup(t)
	tr.Write("shared.txt", testutil.Replace(testutil.Lines(40), 35, "me"))
	rep, _ := radar.Scan(s.Repo, s, "main")
	if len(rep.Collisions) != 1 || rep.Collisions[0].Level != radar.Overlap {
		t.Fatalf("want overlap, got %+v", rep.Collisions)
	}
}

func TestCommittedConflictUsesMergeTree(t *testing.T) {
	tr, s := setup(t)
	tr.Write("shared.txt", testutil.Replace(testutil.Lines(40), 10, "me"))
	tr.Commit("mine")
	rep, _ := radar.Scan(s.Repo, s, "main")
	if rep.Worst() != radar.Conflict {
		t.Fatalf("want conflict, got %+v", rep.Collisions)
	}
}

func TestClaimedScope(t *testing.T) {
	tr, s := setup(t)
	tr.Write("docs/guide.md", "my edit\n")
	rep, _ := radar.Scan(s.Repo, s, "main")
	if len(rep.Collisions) != 1 || rep.Collisions[0].Level != radar.Claimed || rep.Collisions[0].Path != "docs/guide.md" {
		t.Fatalf("want claimed docs/guide.md, got %+v", rep.Collisions)
	}
}

func TestClearWhenDisjoint(t *testing.T) {
	tr, s := setup(t)
	tr.Write("other.txt", "different\n")
	rep, _ := radar.Scan(s.Repo, s, "main")
	if len(rep.Collisions) != 0 {
		t.Fatalf("want clear, got %+v", rep.Collisions)
	}
	if len(rep.Streams) != 1 || rep.Streams[0].Ref != "alice/feature" {
		t.Fatalf("streams = %+v", rep.Streams)
	}
}

func TestMergedBranchesIgnored(t *testing.T) {
	tr, s := setup(t)
	tr.Git("merge", "-q", "--no-edit", "alice/feature")
	tr.Write("shared.txt", testutil.Replace(testutil.Lines(40), 10, "after merge"))
	rep, _ := radar.Scan(s.Repo, s, "main")
	if len(rep.Collisions) != 0 || len(rep.Streams) != 0 {
		t.Fatalf("merged branch should be ignored: %+v", rep)
	}
}

func TestStaleBranchesIgnored(t *testing.T) {
	tr, s := setup(t)
	tr.Write("shared.txt", testutil.Replace(testutil.Lines(40), 10, "me"))
	old := radar.MaxAge
	radar.MaxAge = -time.Hour // everything counts as stale
	defer func() { radar.MaxAge = old }()
	rep, _ := radar.Scan(s.Repo, s, "main")
	if len(rep.Collisions) != 0 {
		t.Fatalf("stale branch should be skipped: %+v", rep.Collisions)
	}
}

func TestLocalBehindRemoteDeduped(t *testing.T) {
	tr, s := setup(t)
	// origin/alice/feature is ahead of the local alice/feature
	tr.Git("update-ref", "refs/remotes/origin/alice/feature", "alice/feature")
	tr.Git("update-ref", "refs/heads/alice/feature", "alice/feature~1")
	tr.Write("shared.txt", testutil.Replace(testutil.Lines(40), 10, "me"))
	rep, _ := radar.Scan(s.Repo, s, "main")
	if len(rep.Streams) != 1 || rep.Streams[0].Ref != "origin/alice/feature" {
		t.Fatalf("streams = %+v", rep.Streams)
	}
}
