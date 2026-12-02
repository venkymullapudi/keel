// Package config loads .keel/config.json.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/venkymullapudi/keel/internal/ai"
	"github.com/venkymullapudi/keel/internal/deploy"
	"github.com/venkymullapudi/keel/internal/notify"
)

// Path is the repo-relative config file.
const Path = ".keel/config.json"

// Config is the per-repo Keel configuration. Every field is optional.
type Config struct {
	Base string `json:"base,omitempty"` // integration branch, default: auto

	Test struct {
		// Command runs the selected tests; "{files}" is replaced by the
		// space-separated selection (Go: packages, others: test files).
		Command string `json:"command,omitempty"`
		// All runs the whole suite when selection is not possible.
		All string `json:"all,omitempty"`
	} `json:"test"`

	// Host is where pull/merge requests are opened. Detected from the
	// remote URL; set provider/api for self-hosted instances.
	Host struct {
		Provider string `json:"provider,omitempty"` // github | gitlab | bitbucket | azure | gitea
		API      string `json:"api,omitempty"`      // API base URL override
		Token    string `json:"token,omitempty"`    // literal or secret ref (op://, vault://, env://, …)
		Remote   string `json:"remote,omitempty"`   // git remote name, default origin
	} `json:"host"`

	// AI is the optional Claude integration (off unless enabled).
	AI ai.Config `json:"ai"`

	// Advise controls automatic advice.
	Advise struct {
		Auto     *bool  `json:"auto,omitempty"`     // default true: run in the background after commits
		Interval string `json:"interval,omitempty"` // minimum time between automatic runs, default 24h
	} `json:"advise"`

	// Notify lists chat destinations for advice, rollouts and conflicts.
	Notify []notify.Target `json:"notify,omitempty"`

	Ship struct {
		Deploy   string            `json:"deploy,omitempty"`   // run per stage, env KEEL_PERCENT
		Health   string            `json:"health,omitempty"`   // non-zero exit = unhealthy
		Rollback string            `json:"rollback,omitempty"` // run when health fails
		Driver   *deploy.Spec      `json:"driver,omitempty"`   // istio, argo-rollouts, cloudrun, lambda, launchdarkly, unleash, exec
		Checks   []deploy.Spec     `json:"checks,omitempty"`   // http, prometheus, exec
		Env      map[string]string `json:"env,omitempty"`      // extra env for hooks; values may be secret refs
		Critical []string          `json:"critical,omitempty"` // extra high-risk path patterns
	} `json:"ship"`
}

// Load reads the config at root; a missing file yields defaults.
func Load(root string) (*Config, error) {
	c := &Config{}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(Path)))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	return c, json.Unmarshal(b, c)
}

// Save writes the config.
func Save(root string, c *Config) error {
	p := filepath.Join(root, filepath.FromSlash(Path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(p, append(b, '\n'), 0o644)
}
