//go:build !keel_lean || keel_gcp_secrets

package secrets

import (
	"context"
	"errors"
	"strings"
)

func init() {
	addBackend("gcp-secrets", func(r *Resolver) {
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
			}, Ready: cliReady("gcloud")})
	})
}
