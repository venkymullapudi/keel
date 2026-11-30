// Package intent records *why* code changes: the prompt, context and author
// (human or agent) behind a unit of work. Intents live in .keel/intents as
// small JSON files that travel with the branch, so teammates see each other's
// in-flight work as soon as a branch is pushed.
package intent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/venkymullapudi/keel/internal/gitx"
)

// Dir is the repo-relative directory holding intents.
const Dir = ".keel/intents"

// Trailer is the commit trailer key linking commits to intents.
const Trailer = "Keel-Intent"

// NotesRef stores per-commit prompt snapshots.
const NotesRef = "refs/notes/keel"

// Status values.
const (
	Active    = "active"
	Shipped   = "shipped"
	Abandoned = "abandoned"
)

// Intent is a declared unit of work.
type Intent struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Prompt    string    `json:"prompt,omitempty"`
	Context   []string  `json:"context,omitempty"`
	Author    string    `json:"author"`
	Agent     string    `json:"agent,omitempty"`
	Branch    string    `json:"branch,omitempty"`
	Scope     []string  `json:"scope,omitempty"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Ref is filled in when the intent was read from another branch.
	Ref string `json:"-"`
}

// NewID returns a short random id like "k-3f9a2c".
func NewID() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return "k-" + hex.EncodeToString(b)
}

// Claims reports whether the intent's declared scope covers p.
func (in *Intent) Claims(p string) bool {
	for _, s := range in.Scope {
		if MatchScope(s, p) {
			return true
		}
	}
	return false
}

// MatchScope matches a scope pattern against a slash path. Patterns support
// globs, a trailing "/" or "/**" for whole directories, and plain prefixes.
func MatchScope(pattern, p string) bool {
	pattern = strings.TrimPrefix(pattern, "./")
	switch {
	case pattern == "" || pattern == "**":
		return true
	case strings.HasSuffix(pattern, "/**"):
		return strings.HasPrefix(p, strings.TrimSuffix(pattern, "**"))
	case strings.HasSuffix(pattern, "/"):
		return strings.HasPrefix(p, pattern)
	}
	if ok, _ := path.Match(pattern, p); ok {
		return true
	}
	if ok, _ := path.Match(pattern, path.Base(p)); ok && !strings.Contains(pattern, "/") {
		return true
	}
	return p == pattern || strings.HasPrefix(p, pattern+"/")
}

// Store reads and writes intents for one repository.
type Store struct {
	Repo *gitx.Repo
}

func (s *Store) dir() string { return filepath.Join(s.Repo.Dir, filepath.FromSlash(Dir)) }

func (s *Store) activeFile() string { return filepath.Join(s.Repo.GitDir(), "keel", "active") }

// Save writes an intent to disk.
func (s *Store) Save(in *Intent) error {
	if err := os.MkdirAll(s.dir(), 0o755); err != nil {
		return err
	}
	in.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	b, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.dir(), in.ID+".json"), append(b, '\n'), 0o644)
}

// Load reads a local intent by id (prefix match allowed).
func (s *Store) Load(id string) (*Intent, error) {
	all, err := s.List()
	if err != nil {
		return nil, err
	}
	var match []*Intent
	for _, in := range all {
		if in.ID == id {
			return in, nil
		}
		if strings.HasPrefix(in.ID, id) || strings.HasPrefix(in.ID, "k-"+id) {
			match = append(match, in)
		}
	}
	switch len(match) {
	case 1:
		return match[0], nil
	case 0:
		return nil, fmt.Errorf("no intent %q", id)
	}
	return nil, fmt.Errorf("intent id %q is ambiguous", id)
}

// List returns all intents in the working tree, newest first.
func (s *Store) List() ([]*Intent, error) {
	ents, err := os.ReadDir(s.dir())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Intent
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.dir(), e.Name()))
		if err != nil {
			return nil, err
		}
		var in Intent
		if err := json.Unmarshal(b, &in); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		out = append(out, &in)
	}
	sortNewest(out)
	return out, nil
}

// ListAt returns intents committed at rev (e.g. a teammate's branch).
func (s *Store) ListAt(rev string) []*Intent {
	var out []*Intent
	for _, f := range s.Repo.ListTree(rev, Dir) {
		if !strings.HasSuffix(f, ".json") {
			continue
		}
		body, err := s.Repo.Show(rev, f)
		if err != nil {
			continue
		}
		var in Intent
		if json.Unmarshal([]byte(body), &in) == nil {
			in.Ref = rev
			out = append(out, &in)
		}
	}
	sortNewest(out)
	return out
}

func sortNewest(v []*Intent) {
	sort.Slice(v, func(i, j int) bool { return v[i].CreatedAt.After(v[j].CreatedAt) })
}

// Active returns the intent currently being worked on, or nil.
func (s *Store) Active() (*Intent, error) {
	b, err := os.ReadFile(s.activeFile())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(string(b))
	if id == "" {
		return nil, nil
	}
	in, err := s.Load(id)
	if err != nil {
		return nil, nil // stale pointer (e.g. switched branch)
	}
	return in, nil
}

// SetActive marks id as the current intent ("" clears it).
func (s *Store) SetActive(id string) error {
	if id == "" {
		err := os.Remove(s.activeFile())
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.activeFile()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(s.activeFile(), []byte(id+"\n"), 0o644)
}

// Step is a per-commit prompt snapshot stored in git notes.
type Step struct {
	Intent string `json:"intent"`
	Prompt string `json:"prompt,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
}

// AddStep attaches a prompt snapshot to a commit.
func (s *Store) AddStep(sha string, st Step) error {
	b, _ := json.Marshal(st)
	_, err := s.Repo.Run("notes", "--ref", NotesRef, "add", "-f", "-m", string(b), sha)
	return err
}

// StepFor reads the prompt snapshot for a commit, if any.
func (s *Store) StepFor(sha string) *Step {
	out, err := s.Repo.Run("notes", "--ref", NotesRef, "show", sha)
	if err != nil {
		return nil
	}
	var st Step
	if json.Unmarshal([]byte(out), &st) != nil {
		return nil
	}
	return &st
}

// Commit is a commit annotated with its intent.
type Commit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	When    string `json:"when"`
	Intent  string `json:"intent,omitempty"`
	Prompt  string `json:"prompt,omitempty"`
	Agent   string `json:"agent,omitempty"`
}

// Log returns the last n commits reachable from rev with intent metadata.
func (s *Store) Log(rev string, n int) ([]Commit, error) {
	if !s.Repo.HasCommits() {
		return nil, nil
	}
	const sep = "\x1e"
	out, err := s.Repo.Run("log", fmt.Sprintf("-n%d", n),
		"--format=%H"+sep+"%s"+sep+"%an"+sep+"%cr"+sep+"%(trailers:key="+Trailer+",valueonly,separator=%x2C)", rev)
	if err != nil {
		return nil, err
	}
	var res []Commit
	for _, l := range gitx.Lines(out) {
		p := strings.Split(l, sep)
		if len(p) < 5 {
			continue
		}
		c := Commit{SHA: p[0], Subject: p[1], Author: p[2], When: p[3], Intent: strings.TrimSpace(p[4])}
		if st := s.StepFor(c.SHA); st != nil {
			c.Prompt, c.Agent = st.Prompt, st.Agent
			if c.Intent == "" {
				c.Intent = st.Intent
			}
		}
		res = append(res, c)
	}
	return res, nil
}
