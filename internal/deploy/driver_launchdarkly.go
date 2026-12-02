//go:build !keel_lean || keel_launchdarkly

package deploy

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func init() {
	registerDriver("launchdarkly", func(o map[string]string) Driver { return &launchDarkly{o} })
}

// launchDarkly sets a flag's fallthrough to a percentage rollout.
type launchDarkly struct{ o map[string]string }

func (d *launchDarkly) set(ctx context.Context, pct int) error {
	api := strings.TrimRight(d.o["api"], "/")
	if api == "" {
		api = "https://app.launchdarkly.com"
	}
	body := map[string]any{
		"environmentKey": d.o["environment"],
		"comment":        fmt.Sprintf("keel: rollout to %d%%", pct),
		"instructions": []map[string]any{{
			"kind":           "updateFallthroughVariationOrRollout",
			"rolloutWeights": map[string]int{d.o["on"]: pct * 1000, d.o["off"]: (100 - pct) * 1000},
		}},
	}
	u := fmt.Sprintf("%s/api/v2/flags/%s/%s", api, url.PathEscape(d.o["project"]), url.PathEscape(d.o["flag"]))
	return send(ctx, http.MethodPatch, u, body, map[string]string{
		"Authorization": d.o["token"],
		"Content-Type":  "application/json; domain-model=launchdarkly.semanticpatch",
	})
}
func (d *launchDarkly) SetTraffic(ctx context.Context, pct, _ int) error { return d.set(ctx, pct) }
func (d *launchDarkly) Rollback(ctx context.Context) error               { return d.set(ctx, 0) }
