// Package secrets resolves secret references such as
//
//	vault://secret/data/keel#github_token
//	op://Engineering/GitHub/token
//	aws-sm://prod/keel#token
//
// wherever Keel reads a credential. Plain strings pass through unchanged, so
// every config value can be either a literal or a reference.
//
// Backends talk to the tools you already use and are already logged in to:
// the Vault HTTP API, or the op / aws / gcloud / az / doppler / bws / kubectl
// CLIs. Keel never writes resolved values to disk or logs.
package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/venkymullapudi/keel/internal/modules"
	"github.com/venkymullapudi/keel/internal/xexec"
)

// Ref is a parsed secret reference: scheme://path#field.
type Ref struct {
	Scheme string
	Path   string
	Field  string
	Raw    string
}

func (r Ref) String() string { return r.Raw }

// Backend fetches secrets for one scheme.
type Backend struct {
	Scheme string
	Name   string // human name, e.g. "HashiCorp Vault"
	Doc    string // reference syntax
	Get    func(ctx context.Context, r Ref) (string, error)
	// Ready reports what is missing to use the backend ("" when usable).
	Ready func() string
}

// Resolver resolves references using registered backends, caching per run.
type Resolver struct {
	Getenv   func(string) string
	HTTP     *http.Client
	Dir      string // base for relative file:// paths
	backends map[string]*Backend

	mu    sync.Mutex
	cache map[string]string
}

// ErrNotRef is returned by Parse for plain values.
var ErrNotRef = errors.New("not a secret reference")

// Parse splits a reference. Values without a known scheme are not references.
func (r *Resolver) Parse(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	i := strings.Index(s, "://")
	if i <= 0 {
		return Ref{}, ErrNotRef
	}
	scheme := s[:i]
	if _, ok := r.backends[scheme]; !ok {
		if m, known := schemeModule[scheme]; known {
			return Ref{}, fmt.Errorf("%s: %s", s, modules.Missing(m))
		}
		return Ref{}, ErrNotRef
	}
	rest := s[i+3:]
	ref := Ref{Scheme: scheme, Raw: s}
	if scheme == "op" { // 1Password refs are passed whole to `op read`
		ref.Path = rest
		if rest == "" {
			return Ref{}, fmt.Errorf("%s: empty path", s)
		}
		return ref, nil
	}
	if j := strings.LastIndex(rest, "#"); j >= 0 {
		rest, ref.Field = rest[:j], rest[j+1:]
	}
	ref.Path = rest
	if ref.Path == "" {
		return Ref{}, fmt.Errorf("%s: empty path", s)
	}
	// paths become CLI arguments; never let one be read as a flag
	for _, seg := range strings.Split(ref.Path, "/") {
		if strings.HasPrefix(seg, "-") {
			return Ref{}, fmt.Errorf("%s: path segments may not start with '-'", s)
		}
	}
	return ref, nil
}

// IsRef reports whether s is a secret reference.
func (r *Resolver) IsRef(s string) bool {
	_, err := r.Parse(s)
	return err == nil
}

// Resolve returns the secret for a reference, or s itself when it is a plain
// value.
func (r *Resolver) Resolve(ctx context.Context, s string) (string, error) {
	ref, err := r.Parse(s)
	if errors.Is(err, ErrNotRef) {
		return s, nil
	}
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	if v, ok := r.cache[ref.Raw]; ok {
		r.mu.Unlock()
		return v, nil
	}
	r.mu.Unlock()
	b := r.backends[ref.Scheme]
	v, err := b.Get(ctx, ref)
	if err != nil {
		return "", fmt.Errorf("%s (%s): %w", ref.Raw, b.Name, err)
	}
	r.mu.Lock()
	r.cache[ref.Raw] = v
	r.mu.Unlock()
	return v, nil
}

// ResolveMap resolves every value in m.
func (r *Resolver) ResolveMap(ctx context.Context, m map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(m))
	for k, v := range m {
		rv, err := r.Resolve(ctx, v)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = rv
	}
	return out, nil
}

// Redact replaces every secret resolved so far with "••••".
func (r *Resolver) Redact(s string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, v := range r.cache {
		if len(v) >= 4 {
			s = strings.ReplaceAll(s, v, "••••")
		}
	}
	return s
}

// Backends lists registered backends sorted by scheme.
func (r *Resolver) Backends() []*Backend {
	var out []*Backend
	for _, b := range r.backends {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Scheme < out[j].Scheme })
	return out
}

// Register adds or replaces a backend.
func (r *Resolver) Register(b *Backend) { r.backends[b.Scheme] = b }

// New returns a resolver with the env:// and file:// backends plus every
// optional backend compiled into this build.
func New(dir string) *Resolver {
	r := &Resolver{Getenv: os.Getenv, HTTP: &http.Client{Timeout: 30 * time.Second}, Dir: dir,
		backends: map[string]*Backend{}, cache: map[string]string{}}
	r.Register(&Backend{Scheme: "env", Name: "environment", Doc: "env://VAR",
		Get: func(_ context.Context, ref Ref) (string, error) {
			v := r.Getenv(ref.Path)
			if v == "" {
				return "", fmt.Errorf("$%s is not set", ref.Path)
			}
			return field(v, ref.Field)
		},
		Ready: func() string { return "" }})
	r.Register(&Backend{Scheme: "file", Name: "file", Doc: "file://path[#json.field]",
		Get: func(_ context.Context, ref Ref) (string, error) {
			p := ref.Path
			if strings.HasPrefix(p, "~/") {
				h, _ := os.UserHomeDir()
				p = filepath.Join(h, p[2:])
			} else if !filepath.IsAbs(p) {
				p = filepath.Join(r.Dir, p)
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return "", err
			}
			return field(strings.TrimRight(string(b), "\r\n"), ref.Field)
		},
		Ready: func() string { return "" }})
	for _, add := range optional {
		add(r)
	}
	return r
}

// optional backends register here from their module files.
var optional []func(*Resolver)

// schemeModule maps every known scheme to the module that provides it, so a
// reference to a backend that isn't compiled in fails loudly instead of being
// used as a literal value.
var schemeModule = map[string]string{"vault": "vault", "op": "1password", "aws-sm": "aws-secrets", "aws-ssm": "aws-secrets", "gcp-sm": "gcp-secrets", "azure-kv": "azure-keyvault", "doppler": "doppler", "bws": "bitwarden", "k8s": "k8s-secrets"}

func addBackend(module string, f func(*Resolver)) {
	optional = append(optional, f)
	modules.Register(module)
}

func cliReady(name string) func() string {
	return func() string {
		if xexec.Has(name) {
			return ""
		}
		return "`" + name + "` CLI not on PATH"
	}
}

func run(ctx context.Context, name string, args ...string) (string, error) {
	return xexec.Run(ctx, nil, name, args...)
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// field extracts a dotted key from a JSON value; an empty key returns v.
func field(v, key string) (string, error) {
	if key == "" {
		return v, nil
	}
	var doc any
	if err := json.Unmarshal([]byte(v), &doc); err != nil {
		return "", fmt.Errorf("value is not JSON, cannot read #%s", key)
	}
	for _, k := range strings.Split(key, ".") {
		m, ok := doc.(map[string]any)
		if !ok {
			return "", fmt.Errorf("#%s not found", key)
		}
		if doc, ok = m[k]; !ok {
			return "", fmt.Errorf("#%s not found", key)
		}
	}
	switch x := doc.(type) {
	case string:
		return x, nil
	case nil:
		return "", fmt.Errorf("#%s is null", key)
	default:
		b, _ := json.Marshal(x)
		return string(b), nil
	}
}
