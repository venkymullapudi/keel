// Package ai is the seam between Keel and its optional AI module. It has no
// dependency on any model SDK: the implementation (package llm) registers
// itself only in builds that include the "ai" module.
package ai

import (
	"context"
	"errors"
	"regexp"

	"github.com/venkymullapudi/keel/internal/modules"
)

// DefaultModel is used unless config names another.
const DefaultModel = "claude-opus-5-5"

// Config is the "ai" section of .keel/config.json.
type Config struct {
	Enabled       bool   `json:"enabled,omitempty"`
	APIKey        string `json:"api_key,omitempty"`        // literal or secret ref; empty = SDK default credentials
	Model         string `json:"model,omitempty"`          // default claude-opus-5-5
	Effort        string `json:"effort,omitempty"`         // low | medium | high | xhigh | max (default high)
	IncludeSource bool   `json:"include_source,omitempty"` // also send hotspot files and rollout diffs
	BaseURL       string `json:"base_url,omitempty"`       // e.g. an internal gateway
}

// Suggestion is one piece of AI advice.
type Suggestion struct {
	Kind   string `json:"kind"` // release | ci | cost | architecture
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Path   string `json:"path"`
	Impact string `json:"impact"` // high | medium | low
}

// Assistant is what Keel asks.
type Assistant interface {
	Advise(ctx context.Context, snapshot string) ([]Suggestion, error)
	Explain(ctx context.Context, report string) (string, error)
	Model() string
	IncludeSource() bool
}

// ErrDisabled is returned when AI is not turned on in config.
var ErrDisabled = errors.New(`AI is off (set "ai": {"enabled": true} in .keel/config.json)`)

var factory func(Config, string) (Assistant, error)

// Register installs the implementation (called from the llm module's init).
func Register(f func(Config, string) (Assistant, error)) {
	factory = f
	modules.Register("ai")
}

// New returns an assistant, or ErrDisabled / a missing-module error.
func New(cfg Config, apiKey string) (Assistant, error) {
	if !cfg.Enabled {
		return nil, ErrDisabled
	}
	if factory == nil {
		return nil, errors.New(modules.Missing("ai"))
	}
	return factory(cfg, apiKey)
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
	regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
	regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}\b`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}\b`),
	regexp.MustCompile(`https://hooks\.slack\.com/services/\S+`),
	regexp.MustCompile(`https://discord(app)?\.com/api/webhooks/\S+`),
}

var keyValue = regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api[_-]?key)(\s*[:=]\s*)["']?[^\s"'$]{6,}["']?`)

// Redact removes things that look like credentials before text leaves the
// machine. It is a safety net, not a guarantee.
func Redact(s string) string {
	for _, re := range secretPatterns {
		s = re.ReplaceAllString(s, "[redacted]")
	}
	return keyValue.ReplaceAllString(s, "${1}${2}[redacted]")
}
