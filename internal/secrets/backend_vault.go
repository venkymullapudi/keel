//go:build !keel_lean || keel_vault

package secrets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

func init() {
	addBackend("vault", func(r *Resolver) {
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
	})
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
