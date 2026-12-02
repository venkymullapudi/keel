//go:build !keel_lean || keel_doppler

package secrets

import (
	"context"
	"errors"
	"strings"
)

func init() {
	addBackend("doppler", func(r *Resolver) {
		r.Register(&Backend{Scheme: "doppler", Name: "Doppler", Doc: "doppler://project/config/NAME",
			Get: func(ctx context.Context, ref Ref) (string, error) {
				p := strings.Split(ref.Path, "/")
				if len(p) != 3 {
					return "", errors.New("want doppler://project/config/NAME")
				}
				return run(ctx, "doppler", "secrets", "get", p[2], "--plain", "--project", p[0], "--config", p[1])
			}, Ready: cliReady("doppler")})
	})
}
