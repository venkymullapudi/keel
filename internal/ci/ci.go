// Package ci knows how Keel runs inside each CI system: how to detect it, how
// to find the branch a pull/merge request targets, and a config snippet that
// runs only affected tests and blocks conflicting work.
package ci

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/venkymullapudi/keel/internal/modules"
)

// Provider is one CI system.
type Provider struct {
	ID   string
	Name string
	// Env is set when running inside this CI (any one is enough).
	Env []string
	// BaseEnv holds the target branch of a PR/MR build, in order of preference.
	BaseEnv []string
	// File is where its config lives (relative to the repo root).
	File string
	// Template is a ready-to-use config running keel.
	Template string
}

const install = "go install github.com/venkymullapudi/keel/cmd/keel@latest"

// Providers lists the CI systems compiled into this build, in a fixed order.
var Providers []*Provider

var order = map[string]int{"github": 0, "gitlab": 1, "circleci": 2, "jenkins": 3, "buildkite": 4, "azure": 5, "bitbucket": 6, "drone": 7}

func register(p *Provider) {
	Providers = append(Providers, p)
	sort.SliceStable(Providers, func(i, j int) bool { return order[Providers[i].ID] < order[Providers[j].ID] })
	modules.Register("ci-" + p.ID)
}

// ByID finds a provider.
func ByID(id string) *Provider {
	for _, p := range Providers {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// IDs lists provider ids.
func IDs() []string {
	var v []string
	for _, p := range Providers {
		v = append(v, p.ID)
	}
	sort.Strings(v)
	return v
}

// Current returns the CI system Keel is running in, or nil.
func Current(getenv func(string) string) *Provider {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, p := range Providers {
		for _, e := range p.Env {
			if getenv(e) != "" {
				return p
			}
		}
	}
	return nil
}

// BaseBranch returns the PR/MR target branch from the CI environment.
// KEEL_BASE always wins.
func BaseBranch(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if b := getenv("KEEL_BASE"); b != "" {
		return b
	}
	p := Current(getenv)
	if p == nil {
		return ""
	}
	for _, e := range p.BaseEnv {
		if b := getenv(e); b != "" {
			return strings.TrimPrefix(b, "refs/heads/") // Azure uses full refs
		}
	}
	return ""
}

// Detect returns providers whose config files exist in root.
func Detect(root string) []*Provider {
	files := map[string][]string{
		"github":    {".github/workflows"},
		"gitlab":    {".gitlab-ci.yml"},
		"circleci":  {".circleci/config.yml"},
		"jenkins":   {"Jenkinsfile"},
		"buildkite": {".buildkite"},
		"azure":     {"azure-pipelines.yml", ".azure-pipelines"},
		"bitbucket": {"bitbucket-pipelines.yml"},
		"drone":     {".drone.yml", ".woodpecker.yml", ".woodpecker"},
	}
	var out []*Provider
	for _, p := range Providers {
		for _, f := range files[p.ID] {
			if _, err := os.Stat(filepath.Join(root, f)); err == nil {
				out = append(out, p)
				break
			}
		}
	}
	return out
}
