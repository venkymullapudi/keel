//go:build !keel_lean || keel_aws_secrets

package secrets

import (
	"context"
)

func init() {
	addBackend("aws-secrets", func(r *Resolver) {
		r.Register(&Backend{Scheme: "aws-sm", Name: "AWS Secrets Manager", Doc: "aws-sm://secret-id[#json.key]",
			Get: func(ctx context.Context, ref Ref) (string, error) {
				v, err := run(ctx, "aws", "secretsmanager", "get-secret-value", "--secret-id", ref.Path, "--query", "SecretString", "--output", "text")
				if err != nil {
					return "", err
				}
				return field(v, ref.Field)
			}, Ready: cliReady("aws")})
		r.Register(&Backend{Scheme: "aws-ssm", Name: "AWS SSM Parameter Store", Doc: "aws-ssm:///path/to/param",
			Get: func(ctx context.Context, ref Ref) (string, error) {
				return run(ctx, "aws", "ssm", "get-parameter", "--name", ref.Path, "--with-decryption", "--query", "Parameter.Value", "--output", "text")
			}, Ready: cliReady("aws")})
	})
}
