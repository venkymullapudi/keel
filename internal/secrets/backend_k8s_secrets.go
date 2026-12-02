//go:build !keel_lean || keel_k8s_secrets

package secrets

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

func init() {
	addBackend("k8s-secrets", func(r *Resolver) {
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
			}, Ready: cliReady("kubectl")})
	})
}
