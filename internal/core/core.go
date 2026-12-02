// Package core ties the subsystems together into one view of the repository.
package core

import (
	"os"
	"strings"

	"github.com/venkymullapudi/keel/internal/advise"
	"github.com/venkymullapudi/keel/internal/ci"
	"github.com/venkymullapudi/keel/internal/config"
	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/hosts"
	"github.com/venkymullapudi/keel/internal/impact"
	"github.com/venkymullapudi/keel/internal/intent"
	"github.com/venkymullapudi/keel/internal/radar"
	"github.com/venkymullapudi/keel/internal/secrets"
	"github.com/venkymullapudi/keel/internal/ship"
)

// Workspace is an opened repo plus its Keel config.
type Workspace struct {
	Repo    *gitx.Repo
	Store   *intent.Store
	Config  *config.Config
	Secrets *secrets.Resolver
	Getenv  func(string) string
}

// Open opens the workspace containing dir.
func Open(dir string) (*Workspace, error) {
	r, err := gitx.Open(dir)
	if err != nil {
		return nil, err
	}
	c, err := config.Load(r.Dir)
	if err != nil {
		return nil, err
	}
	return &Workspace{Repo: r, Store: &intent.Store{Repo: r}, Config: c, Secrets: secrets.New(r.Dir), Getenv: os.Getenv}, nil
}

// Base resolves the integration branch.
func (w *Workspace) Base(flag string) string {
	switch {
	case flag != "":
		return flag
	case w.Config.Base != "":
		return w.Config.Base
	}
	if b := ci.BaseBranch(w.Getenv); b != "" {
		// prefer the remote-tracking ref: CI checkouts rarely have local branches
		remote := w.Config.Host.Remote
		if remote == "" {
			remote = "origin"
		}
		if w.Repo.Exists(remote + "/" + b) {
			return remote + "/" + b
		}
		return b
	}
	return w.Repo.DefaultBase()
}

// Changes returns your work relative to base (commits + working tree).
func (w *Workspace) Changes(base string) ([]gitx.FileChange, error) {
	if !w.Repo.HasCommits() {
		return nil, nil
	}
	mb, err := w.Repo.MergeBase(base, "HEAD")
	if err != nil {
		mb = base
	}
	return w.Repo.Diff(mb, "")
}

// Paths extracts paths, skipping Keel's own metadata.
func Paths(fs []gitx.FileChange) []string {
	var p []string
	for _, f := range fs {
		if !strings.HasPrefix(f.Path, ".keel/") {
			p = append(p, f.Path)
		}
	}
	return p
}

// Snapshot is everything Keel knows about the current change.
type Snapshot struct {
	Repo    string            `json:"repo"`
	Branch  string            `json:"branch"`
	Base    string            `json:"base"`
	Author  string            `json:"author"`
	Active  *intent.Intent    `json:"active"`
	Intents []*intent.Intent  `json:"intents"`
	Changes []gitx.FileChange `json:"changes"`
	Radar   *radar.Report     `json:"radar"`
	Tests   *impact.Selection `json:"tests"`
	TestCmd string            `json:"test_cmd"`
	Plan    ship.Plan         `json:"plan"`
	Advice  []advise.Advice   `json:"advice,omitempty"`
	Stack   Stack             `json:"stack"`
	Log     []intent.Commit   `json:"log"`
}

// Build computes a snapshot. withAdvice runs the (slower) history analysis.
func (w *Workspace) Build(baseFlag string, withAdvice bool) (*Snapshot, error) {
	base := w.Base(baseFlag)
	s := &Snapshot{Repo: w.Repo.Dir, Branch: w.Repo.Branch(), Base: base, Author: w.Repo.Identity()}
	var err error
	if s.Active, err = w.Store.Active(); err != nil {
		return nil, err
	}
	if s.Intents, err = w.Store.List(); err != nil {
		return nil, err
	}
	if s.Changes, err = w.Changes(base); err != nil {
		return nil, err
	}
	if s.Radar, err = radar.Scan(w.Repo, w.Store, base); err != nil {
		return nil, err
	}
	if s.Tests, err = impact.Select(w.Repo.Dir, Paths(s.Changes)); err != nil {
		return nil, err
	}
	s.TestCmd = impact.Command(w.Repo.Dir, s.Tests, w.Config.Test.Command, w.Config.Test.All)
	conflicts := 0
	for _, c := range s.Radar.Collisions {
		if c.Level == radar.Conflict {
			conflicts++
		}
	}
	risk := ship.Score(ship.Input{
		Files: s.Changes, Collisions: len(s.Radar.Collisions), Conflicts: conflicts,
		Intent: s.Active, Critical: w.Config.Ship.Critical, TestsSaved: s.Tests.Saved(),
	})
	s.Plan = ship.PlanFor(risk, 1)
	if withAdvice {
		if s.Advice, err = advise.Run(w.Repo, advise.Options{}); err != nil {
			return nil, err
		}
	}
	s.Log, _ = w.Store.Log("HEAD", 15)
	s.Stack = w.Stack()
	return s, nil
}

// Stack summarises the integrations in use (no network calls).
type Stack struct {
	Host    string   `json:"host,omitempty"`    // e.g. "github"
	CI      []string `json:"ci,omitempty"`      // e.g. ["GitHub Actions"]
	Driver  string   `json:"driver,omitempty"`  // e.g. "istio"
	Checks  []string `json:"checks,omitempty"`  // e.g. ["prometheus"]
	Secrets []string `json:"secrets,omitempty"` // backend names referenced by config
}

// Stack inspects config, remote and CI files.
func (w *Workspace) Stack() Stack {
	var st Stack
	remote := w.Config.Host.Remote
	if remote == "" {
		remote = "origin"
	}
	st.Host = w.Config.Host.Provider
	if st.Host == "" {
		if u, err := w.Repo.Run("remote", "get-url", remote); err == nil {
			if r, err := hosts.ParseRemote(u); err == nil {
				st.Host = r.Provider
			}
		}
	}
	for _, p := range ci.Detect(w.Repo.Dir) {
		st.CI = append(st.CI, p.Name)
	}
	sc := w.Config.Ship
	switch {
	case sc.Driver != nil:
		st.Driver = sc.Driver.Type
	case sc.Deploy != "":
		st.Driver = "exec"
	}
	for _, c := range sc.Checks {
		st.Checks = append(st.Checks, c.Type)
	}
	seen := map[string]bool{}
	add := func(v string) {
		if r, err := w.Secrets.Parse(v); err == nil && !seen[r.Scheme] {
			seen[r.Scheme] = true
			for _, b := range w.Secrets.Backends() {
				if b.Scheme == r.Scheme {
					st.Secrets = append(st.Secrets, b.Name)
				}
			}
		}
	}
	add(w.Config.Host.Token)
	for _, v := range sc.Env {
		add(v)
	}
	if sc.Driver != nil {
		for _, v := range sc.Driver.With {
			add(v)
		}
	}
	for _, c := range sc.Checks {
		for _, v := range c.With {
			add(v)
		}
	}
	return st
}
