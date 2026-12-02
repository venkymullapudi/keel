//go:build !keel_lean || keel_istio

package deploy

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/venkymullapudi/keel/internal/xexec"
)

func init() {
	registerDriver("istio", func(o map[string]string) Driver { return &istio{o} })
}

// istio rewrites the weights of two routes in a VirtualService.
type istio struct{ o map[string]string }

func (d *istio) set(ctx context.Context, pct int) error {
	route := atoiDefault(d.o["route"], 0)
	stable, canary := atoiDefault(d.o["stable_index"], 0), atoiDefault(d.o["canary_index"], 1)
	patch, _ := json.Marshal([]map[string]any{
		{"op": "replace", "path": fmt.Sprintf("/spec/http/%d/route/%d/weight", route, stable), "value": 100 - pct},
		{"op": "replace", "path": fmt.Sprintf("/spec/http/%d/route/%d/weight", route, canary), "value": pct},
	})
	_, err := xexec.Run(ctx, nil, "kubectl", kubectl(d.o, "patch", "virtualservice", d.o["virtualservice"], "--type=json", "-p", string(patch))...)
	return err
}
func (d *istio) SetTraffic(ctx context.Context, pct, _ int) error { return d.set(ctx, pct) }
func (d *istio) Rollback(ctx context.Context) error               { return d.set(ctx, 0) }
