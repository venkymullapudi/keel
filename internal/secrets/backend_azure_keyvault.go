//go:build !keel_lean || keel_azure_keyvault

package secrets

import (
	"context"
	"errors"
	"strings"
)

func init() {
	addBackend("azure-keyvault", func(r *Resolver) {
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
			}, Ready: cliReady("az")})
	})
}
