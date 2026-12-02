//go:build !keel_lean || keel_lambda

package deploy

import (
	"context"
	"encoding/json"
	"github.com/venkymullapudi/keel/internal/xexec"
)

func init() {
	registerDriver("lambda", func(o map[string]string) Driver { return &lambda{o} })
}

// lambda shifts an alias's weighted routing to the new version.
type lambda struct{ o map[string]string }

func (d *lambda) run(ctx context.Context, extra ...string) error {
	args := []string{"lambda", "update-alias", "--function-name", d.o["function"], "--name", d.o["alias"]}
	if d.o["region"] != "" {
		args = append(args, "--region", d.o["region"])
	}
	_, err := xexec.Run(ctx, nil, "aws", append(args, extra...)...)
	return err
}

func (d *lambda) SetTraffic(ctx context.Context, pct, _ int) error {
	if pct >= 100 {
		return d.run(ctx, "--function-version", d.o["version"], "--routing-config", `{"AdditionalVersionWeights":{}}`)
	}
	rc, _ := json.Marshal(map[string]any{"AdditionalVersionWeights": map[string]float64{d.o["version"]: float64(pct) / 100}})
	return d.run(ctx, "--routing-config", string(rc))
}

func (d *lambda) Rollback(ctx context.Context) error {
	return d.run(ctx, "--routing-config", `{"AdditionalVersionWeights":{}}`)
}
