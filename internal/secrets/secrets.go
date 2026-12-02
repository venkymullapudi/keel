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
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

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

// New returns a resolver with every built-in backend.
func New(dir string) *Resolver {
	r := &Resolver{Getenv: os.Getenv, HTTP: &http.Client{Timeout: 30 * time.Second}, Dir: dir,
		backends: map[string]*Backend{}, cache: map[string]string{}}
	cli := func(name string) func() string {
		return func() string {
			if xexec.Has(name) {
				return ""
			}
			return "`" + name + "` CLI not on PATH"
		}
	}
	run := func(ctx context.Context, name string, args ...string) (string, error) {
		return xexec.Run(ctx, nil, name, args...)
	}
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
	r.Register(&Backend{Scheme: "vault", Name: "HashiCorp Vault", Doc: "vault://secret/data/app#key (API path; KV v1 and v2)",
		Get: r.vault,
		Ready: func() string {
			if r.Getenv("VAULT_ADDR") == "" {
				return "$VAULT_ADDR not set"
			}
			if r.vaultToken() == "" {
				return "no $VAULT_TOKEN or ~/.vault-token (run `vault login`)"
			}
			return ""
		}})
	r.Register(&Backend{Scheme: "op", Name: "1Password", Doc: "op://vault/item/field",
		Get: func(ctx context.Context, ref Ref) (string, error) {
			return run(ctx, "op", "read", "--no-newline", ref.Raw)
		}, Ready: cli("op")})
	r.Register(&Backend{Scheme: "aws-sm", Name: "AWS Secrets Manager", Doc: "aws-sm://secret-id[#json.key]",
		Get: func(ctx context.Context, ref Ref) (string, error) {
			v, err := run(ctx, "aws", "secretsmanager", "get-secret-value", "--secret-id", ref.Path, "--query", "SecretString", "--output", "text")
			if err != nil {
				return "", err
			}
			return field(v, ref.Field)
		}, Ready: cli("aws")})
	r.Register(&Backend{Scheme: "aws-ssm", Name: "AWS SSM Parameter Store", Doc: "aws-ssm:///path/to/param",
		Get: func(ctx context.Context, ref Ref) (string, error) {
			return run(ctx, "aws", "ssm", "get-parameter", "--name", ref.Path, "--with-decryption", "--query", "Parameter.Value", "--output", "text")
		}, Ready: cli("aws")})
	r.Register(&Backend{Scheme: "gcp-sm", Name: "Google Secret Manager", Doc: "gcp-sm://project/secret[/version][#json.key]",
		Get: func(ctx context.Context, ref Ref) (string, error) {
			p := strings.Split(ref.Path, "/")
			if len(p) < 2 {
				return "", errors.New("want gcp-sm://project/secret[/version]")
			}
			ver := "latest"
			if len(p) > 2 {
				ver = p[2]
			}
			v, err := run(ctx, "gcloud", "secrets", "versions", "access", ver, "--secret", p[1], "--project", p[0])
			if err != nil {
				return "", err
			}
			return field(v, ref.Field)
		}, Ready: cli("gcloud")})
	r.Register(&Backend{Scheme: "azure-kv", Name: "Azure Key Vault", Doc: "azure-kv://vault-name/secret-name",
		Get: func(ctx context.Context, ref Ref) (string, error) {
			vault, name, ok := strings.Cut(ref.Path, "/")
			if !ok {
				return "", errors.New("want azure-kv://vault-name/secret-name")
			}
			v, err := run(ctx, "az", "keyvault", "secret", "show", "--vault-name", vault, "--name", name, "--query", "value", "-o", "tsv")
			if err != nil {
				return "", err
			}
			return field(v, ref.Field)
		}, Ready: cli("az")})
	r.Register(&Backend{Scheme: "doppler", Name: "Doppler", Doc: "doppler://project/config/NAME",
		Get: func(ctx context.Context, ref Ref) (string, error) {
			p := strings.Split(ref.Path, "/")
			if len(p) != 3 {
				return "", errors.New("want doppler://project/config/NAME")
			}
			return run(ctx, "doppler", "secrets", "get", p[2], "--plain", "--project", p[0], "--config", p[1])
		}, Ready: cli("doppler")})
	r.Register(&Backend{Scheme: "bws", Name: "Bitwarden Secrets Manager", Doc: "bws://secret-uuid",
		Get: func(ctx context.Context, ref Ref) (string, error) {
			v, err := run(ctx, "bws", "secret", "get", ref.Path, "--output", "json")
			if err != nil {
				return "", err
			}
			return field(v, orDefault(ref.Field, "value"))
		}, Ready: cli("bws")})
	r.Register(&Backend{Scheme: "k8s", Name: "Kubernetes Secret", Doc: "k8s://namespace/secret#key",
		Get: func(ctx context.Context, ref Ref) (string, error) {
			ns, name, ok := strings.Cut(ref.Path, "/")
			if !ok || ref.Field == "" {
				return "", errors.New("want k8s://namespace/secret#key")
			}
			v, err := run(ctx, "kubectl", "get", "secret", name, "-n", ns, "-o", "jsonpath={.data."+strings.ReplaceAll(ref.Field, ".", `\.`)+"}")
			if err != nil {
				return "", err
			}
			if v == "" {
				return "", fmt.Errorf("key %q not found", ref.Field)
			}
			b, err := base64.StdEncoding.DecodeString(v)
			return string(b), err
		}, Ready: cli("kubectl")})
	return r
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

func (r *Resolver) vaultToken() string {
	if t := r.Getenv("VAULT_TOKEN"); t != "" {
		return t
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(filepath.Join(h, ".vault-token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (r *Resolver) vault(ctx context.Context, ref Ref) (string, error) {
	addr := strings.TrimRight(r.Getenv("VAULT_ADDR"), "/")
	if addr == "" {
		return "", errors.New("$VAULT_ADDR is not set")
	}
	tok := r.vaultToken()
	if tok == "" {
		return "", errors.New("no Vault token: set $VAULT_TOKEN or run `vault login`")
	}
	u := addr + "/v1/" + strings.TrimLeft(ref.Path, "/")
	if _, err := url.Parse(u); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-Vault-Token", tok)
	if ns := r.Getenv("VAULT_NAMESPACE"); ns != "" {
		req.Header.Set("X-Vault-Namespace", ns)
	}
	res, err := r.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("vault returned %s", res.Status)
	}
	var doc struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", errors.New("unexpected vault response")
	}
	data := doc.Data
	if inner, ok := data["data"].(map[string]any); ok { // KV v2
		if _, meta := data["metadata"]; meta {
			data = inner
		}
	}
	if ref.Field == "" {
		if len(data) == 1 {
			for _, v := range data {
				if s, ok := v.(string); ok {
					return s, nil
				}
			}
		}
		return "", errors.New("secret has several keys; add #key")
	}
	b, _ := json.Marshal(data)
	return field(string(b), ref.Field)
}
