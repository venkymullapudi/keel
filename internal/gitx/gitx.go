// Package gitx is a thin, dependency-free wrapper around the git CLI.
package gitx

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Repo is a git working tree rooted at Dir.
type Repo struct {
	Dir string
}

// ErrNotRepo is returned when a directory is not inside a git work tree.
var ErrNotRepo = errors.New("not a git repository (run `git init` first)")

// Open finds the repository containing dir.
func Open(dir string) (*Repo, error) {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return nil, ErrNotRepo
	}
	return &Repo{Dir: strings.TrimSpace(string(out))}, nil
}

// Run executes git with args and returns trimmed stdout.
func (r *Repo) Run(args ...string) (string, error) {
	out, _, err := r.RunFull(nil, args...)
	return out, err
}

// RunFull executes git with optional stdin and returns stdout, stderr and error.
func (r *Repo) RunFull(stdin []byte, args ...string) (string, string, error) {
	cmd := exec.Command("git", append([]string{"-C", r.Dir}, args...)...)
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(se.String()))
	}
	return strings.TrimRight(so.String(), "\n"), se.String(), err
}

// GitDir returns the absolute path of the .git directory.
func (r *Repo) GitDir() string {
	out, err := r.Run("rev-parse", "--absolute-git-dir")
	if err != nil {
		return filepath.Join(r.Dir, ".git")
	}
	return out
}

// Config reads a git config value ("" if unset).
func (r *Repo) Config(key string) string {
	out, _ := r.Run("config", "--get", key)
	return out
}

// Identity returns "Name <email>" for the configured user.
func (r *Repo) Identity() string {
	name, email := r.Config("user.name"), r.Config("user.email")
	switch {
	case name != "" && email != "":
		return name + " <" + email + ">"
	case name != "":
		return name
	case email != "":
		return email
	}
	return "unknown"
}

// Branch returns the current branch name ("HEAD" when detached).
func (r *Repo) Branch() string {
	if out, err := r.Run("symbolic-ref", "-q", "--short", "HEAD"); err == nil && out != "" {
		return out // works before the first commit too
	}
	out, err := r.Run("rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "HEAD"
	}
	return out
}

// HasCommits reports whether HEAD points at a commit.
func (r *Repo) HasCommits() bool {
	_, err := r.Run("rev-parse", "--verify", "-q", "HEAD")
	return err == nil
}

// Exists reports whether a revision resolves.
func (r *Repo) Exists(rev string) bool {
	_, err := r.Run("rev-parse", "--verify", "-q", rev+"^{commit}")
	return err == nil
}

// DefaultBase guesses the integration branch: origin/HEAD, main, master.
func (r *Repo) DefaultBase() string {
	if out, err := r.Run("symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil && out != "" {
		return out
	}
	for _, c := range []string{"origin/main", "main", "origin/master", "master", "trunk"} {
		if r.Exists(c) {
			return c
		}
	}
	if !r.HasCommits() {
		return r.Branch()
	}
	return "HEAD"
}

// MergeBase returns the merge base of a and b.
func (r *Repo) MergeBase(a, b string) (string, error) {
	return r.Run("merge-base", a, b)
}

// Lines splits non-empty output lines.
func Lines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// Ref is a branch tip.
type Ref struct {
	Name   string // short name, e.g. "origin/alice/login"
	SHA    string
	Author string
	Date   string
	Unix   int64 // committer time
}

// Branches lists local and remote-tracking branches.
func (r *Repo) Branches() ([]Ref, error) {
	out, err := r.Run("for-each-ref", "--sort=-committerdate", "--format=%(refname:short)\t%(objectname)\t%(authorname)\t%(committerdate:relative)\t%(committerdate:unix)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	var refs []Ref
	for _, l := range Lines(out) {
		p := strings.SplitN(l, "\t", 5)
		if len(p) < 5 || strings.HasSuffix(p[0], "/HEAD") || p[0] == "origin" {
			continue
		}
		unix, _ := strconv.ParseInt(p[4], 10, 64)
		refs = append(refs, Ref{Name: p[0], SHA: p[1], Author: p[2], Date: p[3], Unix: unix})
	}
	return refs, nil
}

// Range is an inclusive line range in the base version of a file.
type Range struct{ Start, End int }

// Overlaps reports whether two ranges intersect (with a little slack so that
// adjacent edits, which git also treats as conflicts, count).
func (a Range) Overlaps(b Range) bool {
	return a.Start <= b.End+1 && b.Start <= a.End+1
}

// FileChange describes how a file changed relative to a base.
type FileChange struct {
	Path    string
	Added   int
	Deleted int
	Ranges  []Range // touched ranges in base coordinates
}

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+\d+(?:,\d+)? @@`)

// Diff returns per-file changes between base and target. An empty target means
// the working tree (including staged changes) and untracked files.
func (r *Repo) Diff(base, target string) ([]FileChange, error) {
	args := []string{"-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "-U0", "--no-renames", base}
	if target != "" {
		args = append(args, target)
	}
	out, err := r.Run(args...)
	if err != nil {
		return nil, err
	}
	files := map[string]*FileChange{}
	var cur *FileChange
	header := false // between "diff --git" and the first hunk
	for _, l := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(l, "diff --git "):
			cur, header = nil, true
		case header && (strings.HasPrefix(l, "--- ") || strings.HasPrefix(l, "+++ ")):
			p := strings.TrimSpace(l[4:])
			if p == "/dev/null" {
				continue
			}
			p = strings.TrimPrefix(strings.TrimPrefix(p, "a/"), "b/")
			if files[p] == nil {
				files[p] = &FileChange{Path: p}
			}
			cur = files[p]
		case strings.HasPrefix(l, "@@") && cur != nil:
			header = false
			m := hunkRe.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			start, _ := strconv.Atoi(m[1])
			n := 1
			if m[2] != "" {
				n, _ = strconv.Atoi(m[2])
			}
			// pure insertion after line `start`: model as touching that line
			end := start + n - 1
			if n == 0 {
				end = start
			}
			cur.Ranges = append(cur.Ranges, Range{start, end})
		case cur != nil && strings.HasPrefix(l, "+"):
			cur.Added++
		case cur != nil && strings.HasPrefix(l, "-"):
			cur.Deleted++
		}
	}
	if target == "" {
		if u, err := r.Run("ls-files", "--others", "--exclude-standard"); err == nil {
			for _, p := range Lines(u) {
				if files[p] == nil {
					files[p] = &FileChange{Path: p, Ranges: []Range{{1, 1 << 30}}}
				}
			}
		}
	}
	res := make([]FileChange, 0, len(files))
	for _, f := range files {
		res = append(res, *f)
	}
	sort.Slice(res, func(i, j int) bool { return res[i].Path < res[j].Path })
	return res, nil
}

// MergeConflicts runs a virtual merge of a and b (no working tree changes) and
// returns the conflicting paths. Requires git >= 2.38.
func (r *Repo) MergeConflicts(a, b string) ([]string, error) {
	out, _, err := r.RunFull(nil, "merge-tree", "--write-tree", "--name-only", "--no-messages", a, b)
	if err == nil {
		return nil, nil
	}
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		return nil, err
	}
	lines := Lines(out)
	if len(lines) > 0 {
		lines = lines[1:] // first line is the tree OID
	}
	return lines, nil
}

// Show returns the content of path at rev.
func (r *Repo) Show(rev, path string) (string, error) {
	return r.Run("show", rev+":"+path)
}

// ListTree lists files under dir at rev.
func (r *Repo) ListTree(rev, dir string) []string {
	out, err := r.Run("ls-tree", "-r", "--name-only", rev, "--", dir)
	if err != nil {
		return nil
	}
	return Lines(out)
}
