// Package radar detects when teammates (humans or agents) are working on the
// same code as you, before the collision turns into a conflicted PR.
package radar

import (
	"sort"
	"strings"
	"time"

	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/intent"
)

// Level ranks how bad a collision is.
type Level int

const (
	Claimed  Level = iota // someone declared this path in their intent scope
	Overlap               // same file, different regions
	Conflict              // same lines, or git reports a merge conflict
)

func (l Level) String() string {
	return [...]string{"claimed", "overlap", "conflict"}[l]
}

// MarshalText makes levels render as words in JSON.
func (l Level) MarshalText() ([]byte, error) { return []byte(l.String()), nil }

// Collision is one file two streams of work both touch.
type Collision struct {
	Path        string       `json:"path"`
	Level       Level        `json:"level"`
	Ref         string       `json:"ref"`
	Author      string       `json:"author"`
	When        string       `json:"when"`
	Intent      string       `json:"intent,omitempty"`
	IntentID    string       `json:"intent_id,omitempty"`
	Agent       string       `json:"agent,omitempty"`
	MyRanges    []gitx.Range `json:"my_ranges,omitempty"`
	TheirRanges []gitx.Range `json:"their_ranges,omitempty"`
}

// Stream is another branch with work in flight.
type Stream struct {
	Ref     string           `json:"ref"`
	Author  string           `json:"author"`
	When    string           `json:"when"`
	Files   int              `json:"files"`
	Intents []*intent.Intent `json:"intents,omitempty"`
}

// Report is the output of a scan.
type Report struct {
	Base       string      `json:"base"`
	Branch     string      `json:"branch"`
	MyFiles    []string    `json:"my_files"`
	Streams    []Stream    `json:"streams"`
	Collisions []Collision `json:"collisions"`
}

// Worst returns the highest collision level, or -1 when clear.
func (r *Report) Worst() Level {
	w := Level(-1)
	for _, c := range r.Collisions {
		if c.Level > w {
			w = c.Level
		}
	}
	return w
}

// MaxAge skips branches with no commits for this long (abandoned work).
var MaxAge = 45 * 24 * time.Hour

// Scan compares your work (HEAD + working tree) against every other branch.
func Scan(repo *gitx.Repo, store *intent.Store, base string) (*Report, error) {
	if base == "" {
		base = repo.DefaultBase()
	}
	rep := &Report{Base: base, Branch: repo.Branch()}
	if !repo.HasCommits() {
		return rep, nil
	}
	myBase, err := repo.MergeBase(base, "HEAD")
	if err != nil {
		myBase = base
	}
	mine, err := repo.Diff(myBase, "")
	if err != nil {
		return nil, err
	}
	myByPath := map[string]gitx.FileChange{}
	for _, f := range mine {
		if strings.HasPrefix(f.Path, ".keel/") {
			continue
		}
		myByPath[f.Path] = f
		rep.MyFiles = append(rep.MyFiles, f.Path)
	}
	active, _ := store.Active()

	refs, err := repo.Branches()
	if err != nil {
		return nil, err
	}
	head, _ := repo.Run("rev-parse", "HEAD")
	baseSHA, _ := repo.Run("rev-parse", base)
	seen := map[string]bool{head: true, baseSHA: true}
	cur := rep.Branch
	tips := map[string]string{}
	for _, ref := range refs {
		tips[ref.Name] = ref.SHA
	}
	cutoff := time.Now().Add(-MaxAge).Unix()
	for _, ref := range refs {
		if ref.Name == cur || ref.Name == "origin/"+cur || ref.Name == base || seen[ref.SHA] {
			continue
		}
		if ref.Unix > 0 && ref.Unix < cutoff {
			continue
		}
		// a local branch that its remote copy already contains adds nothing
		if remote, ok := tips["origin/"+ref.Name]; ok && remote != ref.SHA {
			if _, err := repo.Run("merge-base", "--is-ancestor", ref.SHA, remote); err == nil {
				continue
			}
		}
		seen[ref.SHA] = true
		// already merged into us: nothing in flight
		if _, err := repo.Run("merge-base", "--is-ancestor", ref.SHA, "HEAD"); err == nil {
			continue
		}
		theirBase, err := repo.MergeBase(base, ref.SHA)
		if err != nil {
			continue
		}
		theirs, err := repo.Diff(theirBase, ref.SHA)
		if err != nil {
			continue
		}
		var ints []*intent.Intent
		for _, in := range store.ListAt(ref.SHA) {
			if in.Status == intent.Active && (active == nil || in.ID != active.ID) {
				ints = append(ints, in)
			}
		}
		var files []gitx.FileChange
		for _, f := range theirs {
			if !strings.HasPrefix(f.Path, ".keel/") {
				files = append(files, f)
			}
		}
		if len(files) == 0 && len(ints) == 0 {
			continue
		}
		rep.Streams = append(rep.Streams, Stream{Ref: ref.Name, Author: ref.Author, When: ref.Date, Files: len(files), Intents: ints})

		conflicts := map[string]bool{}
		if cs, err := repo.MergeConflicts("HEAD", ref.SHA); err == nil {
			for _, p := range cs {
				conflicts[p] = true
			}
		}
		describe := func(c *Collision) {
			c.Ref, c.Author, c.When = ref.Name, ref.Author, ref.Date
			if in := owner(ints, c.Path); in != nil {
				c.Intent, c.IntentID, c.Agent = in.Title, in.ID, in.Agent
				if in.Author != "" {
					c.Author = strings.SplitN(in.Author, " <", 2)[0]
				}
			}
		}
		hit := map[string]bool{}
		for _, tf := range files {
			mf, ok := myByPath[tf.Path]
			if !ok {
				if active != nil && active.Claims(tf.Path) {
					c := Collision{Path: tf.Path, Level: Claimed, TheirRanges: tf.Ranges}
					describe(&c)
					rep.Collisions = append(rep.Collisions, c)
					hit[tf.Path] = true
				}
				continue
			}
			lvl := Overlap
			if conflicts[tf.Path] || rangesOverlap(mf.Ranges, tf.Ranges) {
				lvl = Conflict
			}
			c := Collision{Path: tf.Path, Level: lvl, MyRanges: mf.Ranges, TheirRanges: tf.Ranges}
			describe(&c)
			rep.Collisions = append(rep.Collisions, c)
			hit[tf.Path] = true
		}
		// their declared scope vs files I've touched
		for p, mf := range myByPath {
			if hit[p] {
				continue
			}
			for _, in := range ints {
				if in.Claims(p) {
					c := Collision{Path: p, Level: Claimed, MyRanges: mf.Ranges}
					describe(&c)
					c.Intent, c.IntentID, c.Agent = in.Title, in.ID, in.Agent
					rep.Collisions = append(rep.Collisions, c)
					break
				}
			}
		}
	}
	sort.SliceStable(rep.Collisions, func(i, j int) bool {
		a, b := rep.Collisions[i], rep.Collisions[j]
		if a.Level != b.Level {
			return a.Level > b.Level
		}
		return a.Path < b.Path
	})
	sort.Strings(rep.MyFiles)
	return rep, nil
}

func owner(ints []*intent.Intent, p string) *intent.Intent {
	for _, in := range ints {
		if in.Claims(p) {
			return in
		}
	}
	if len(ints) > 0 {
		return ints[0]
	}
	return nil
}

func rangesOverlap(a, b []gitx.Range) bool {
	for _, x := range a {
		for _, y := range b {
			if x.Overlaps(y) {
				return true
			}
		}
	}
	return false
}
