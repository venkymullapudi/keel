//go:build !keel_lean || keel_argo_rollouts

package deploy

import (
	"context"
	"github.com/venkymullapudi/keel/internal/xexec"
)

func init() {
	registerDriver("argo-rollouts", func(o map[string]string) Driver { return &argo{o: o} })
}

// argo starts (optionally) and promotes an Argo Rollout step by step. Keel's
// stages should mirror the pauses in the Rollout's canary steps.
type argo struct{ o map[string]string }

func (d *argo) SetTraffic(ctx context.Context, pct, stage int) error {
	var args []string
	switch {
	case stage == 1 && d.o["image"] != "":
		args = []string{"set", "image", d.o["rollout"], d.o["image"]}
	case stage == 1:
		return nil // rollout already started by your pipeline
	case pct >= 100:
		args = []string{"promote", d.o["rollout"], "--full"}
	default:
		args = []string{"promote", d.o["rollout"]}
	}
	_, err := xexec.Run(ctx, nil, "kubectl", kubectl(d.o, append([]string{"argo", "rollouts"}, args...)...)...)
	return err
}

func (d *argo) Rollback(ctx context.Context) error {
	_, err := xexec.Run(ctx, nil, "kubectl", kubectl(d.o, "argo", "rollouts", "abort", d.o["rollout"])...)
	return err
}
