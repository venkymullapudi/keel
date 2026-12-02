//go:build !keel_lean || keel_unleash

package deploy

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func init() {
	registerDriver("unleash", func(o map[string]string) Driver { return &unleash{o} })
}

// unleash updates a flexibleRollout strategy's percentage.
type unleash struct{ o map[string]string }

func (d *unleash) set(ctx context.Context, pct int) error {
	u := fmt.Sprintf("%s/api/admin/projects/%s/features/%s/environments/%s/strategies/%s",
		strings.TrimRight(d.o["url"], "/"), url.PathEscape(d.o["project"]), url.PathEscape(d.o["feature"]),
		url.PathEscape(d.o["environment"]), url.PathEscape(d.o["strategy"]))
	body := map[string]any{"name": "flexibleRollout", "parameters": map[string]string{
		"rollout": strconv.Itoa(pct), "stickiness": "default", "groupId": d.o["feature"]}}
	return send(ctx, http.MethodPut, u, body, map[string]string{"Authorization": d.o["token"], "Content-Type": "application/json"})
}
func (d *unleash) SetTraffic(ctx context.Context, pct, _ int) error { return d.set(ctx, pct) }
func (d *unleash) Rollback(ctx context.Context) error               { return d.set(ctx, 0) }
