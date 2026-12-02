//go:build !keel_lean || keel_bitwarden

package secrets

import (
	"context"
)

func init() {
	addBackend("bitwarden", func(r *Resolver) {
		r.Register(&Backend{Scheme: "bws", Name: "Bitwarden Secrets Manager", Doc: "bws://secret-uuid",
			Get: func(ctx context.Context, ref Ref) (string, error) {
				v, err := run(ctx, "bws", "secret", "get", ref.Path, "--output", "json")
				if err != nil {
					return "", err
				}
				return field(v, orDefault(ref.Field, "value"))
			}, Ready: cliReady("bws")})
	})
}
