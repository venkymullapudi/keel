//go:build !keel_lean || keel_cloudrun

package deploy

import (
	"context"
	"fmt"
	"github.com/venkymullapudi/keel/internal/xexec"
)

func init() {
	registerDriver("cloudrun", func(o map[string]string) Driver { return &cloudRun{o} })
}

// cloudRun splits traffic between the new revision and the rest.
type cloudRun struct{ o map[string]string }

func (d *cloudRun) set(ctx context.Context, pct int) error {
	rev := d.o["revision"]
	if rev == "" {
		rev = "LATEST"
	}
	args := []string{"run", "services", "update-traffic", d.o["service"], "--region", d.o["region"], "--quiet"}
	if d.o["project"] != "" {
		args = append(args, "--project", d.o["project"])
	}
	if pct >= 100 && rev == "LATEST" {
		args = append(args, "--to-latest")
	} else {
		args = append(args, "--to-revisions", fmt.Sprintf("%s=%d", rev, pct))
	}
	_, err := xexec.Run(ctx, nil, "gcloud", args...)
	return err
}
func (d *cloudRun) SetTraffic(ctx context.Context, pct, _ int) error { return d.set(ctx, pct) }
func (d *cloudRun) Rollback(ctx context.Context) error               { return d.set(ctx, 0) }
