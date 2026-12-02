//go:build !keel_lean || keel_1password

package secrets

import (
	"context"
)

func init() {
	addBackend("1password", func(r *Resolver) {
		r.Register(&Backend{Scheme: "op", Name: "1Password", Doc: "op://vault/item/field",
			Get: func(ctx context.Context, ref Ref) (string, error) {
				return run(ctx, "op", "read", "--no-newline", ref.Raw)
			}, Ready: cliReady("op")})
	})
}
