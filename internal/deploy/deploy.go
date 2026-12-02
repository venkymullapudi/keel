// Package deploy connects `keel ship` to real delivery systems. A driver moves
// traffic to a percentage and rolls back; checks decide whether a stage is
// healthy. Every option value may be a secret reference (vault://, op://, …).
package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/venkymullapudi/keel/internal/secrets"
	"github.com/venkymullapudi/keel/internal/ship"
	"github.com/venkymullapudi/keel/internal/xexec"
)

// Spec configures a driver or check: {"type": "istio", "with": {...}}.
type Spec struct {
	Type string            `json:"type"`
	With map[string]string `json:"with,omitempty"`
}

// Config is the ship section that concerns delivery.
type Config struct {
	Deploy, Health, Rollback string            // shell hooks (legacy / exec driver)
	Driver                   *Spec             // traffic driver
	Checks                   []Spec            // health checks
	Env                      map[string]string // extra env for hooks; values may be secret refs
	Dir                      string
}

// Driver moves traffic and rolls back.
type Driver interface {
	SetTraffic(ctx context.Context, percent, stage int) error
	Rollback(ctx context.Context) error
}

// Check reports health at the current percentage.
type Check interface {
	Check(ctx context.Context, percent int) error
}

// Info documents a driver or check for `keel doctor` and the README.
type Info struct {
	Type, Name string
	Required   []string
	Optional   []string
	Needs      string // CLI or API it talks to
}

// Drivers documents every built-in driver.
var Drivers = []Info{
	{"exec", "Shell commands", []string{"deploy"}, []string{"rollback"}, "sh"},
	{"istio", "Istio VirtualService weights", []string{"virtualservice"}, []string{"namespace", "route", "stable_index", "canary_index", "context"}, "kubectl"},
	{"argo-rollouts", "Argo Rollouts (promote / abort)", []string{"rollout"}, []string{"namespace", "image", "context"}, "kubectl + argo rollouts plugin"},
	{"cloudrun", "Google Cloud Run traffic split", []string{"service", "region"}, []string{"project", "revision"}, "gcloud"},
	{"lambda", "AWS Lambda alias routing", []string{"function", "alias", "version"}, []string{"region"}, "aws"},
	{"launchdarkly", "LaunchDarkly percentage rollout", []string{"token", "project", "flag", "environment", "on", "off"}, []string{"api"}, "LaunchDarkly API"},
	{"unleash", "Unleash gradual rollout", []string{"url", "token", "project", "feature", "environment", "strategy"}, nil, "Unleash Admin API"},
}

// Checks documents every built-in check.
var Checks = []Info{
	{"http", "HTTP endpoint", []string{"url"}, []string{"status", "contains", "bearer"}, "HTTP"},
	{"prometheus", "Prometheus query threshold", []string{"url", "query"}, []string{"max", "min", "bearer"}, "Prometheus API"},
	{"exec", "Shell command", []string{"command"}, nil, "sh"},
}

// HTTP is the client used by API drivers and checks (tests swap it).
var HTTP = &http.Client{Timeout: 30 * time.Second}

// Build assembles a ship.Target from config, resolving secrets up front so a
// missing credential fails before any traffic moves.
func Build(ctx context.Context, c Config, res *secrets.Resolver) (ship.Target, string, error) {
	env, err := res.ResolveMap(ctx, c.Env)
	if err != nil {
		return nil, "", fmt.Errorf("ship.env: %w", err)
	}
	var envList []string
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		envList = append(envList, k+"="+env[k])
	}
	hooks := ship.Hooks{Deploy: c.Deploy, Health: c.Health, Rollback: c.Rollback, Dir: c.Dir, Env: envList}

	var drv Driver
	desc := "exec"
	switch {
	case c.Driver != nil:
		opts, err := resolve(ctx, res, *c.Driver)
		if err != nil {
			return nil, "", err
		}
		if c.Driver.Type == "exec" {
			if opts["deploy"] != "" {
				hooks.Deploy = opts["deploy"]
			}
			if opts["rollback"] != "" {
				hooks.Rollback = opts["rollback"]
			}
			drv = hookDriver{hooks.Target()}
		} else if drv, err = newDriver(c.Driver.Type, opts); err != nil {
			return nil, "", err
		}
		desc = c.Driver.Type
	case c.Deploy != "":
		drv = hookDriver{hooks.Target()}
	default:
		return nil, "", fmt.Errorf("no deploy target: set ship.driver (%s) or ship.deploy in .keel/config.json", driverTypes())
	}

	var checks []Check
	if c.Health != "" {
		checks = append(checks, hookCheck{hooks.Target()})
	}
	for i, s := range c.Checks {
		opts, err := resolve(ctx, res, s)
		if err != nil {
			return nil, "", err
		}
		ck, err := newCheck(s.Type, opts, hooks)
		if err != nil {
			return nil, "", fmt.Errorf("ship.checks[%d]: %w", i, err)
		}
		checks = append(checks, ck)
		desc += " + " + s.Type
	}
	return &target{drv: drv, checks: checks, res: res}, desc, nil
}

func driverTypes() string {
	var t []string
	for _, d := range Drivers {
		t = append(t, d.Type)
	}
	return strings.Join(t, ", ")
}

func resolve(ctx context.Context, res *secrets.Resolver, s Spec) (map[string]string, error) {
	out, err := res.ResolveMap(ctx, s.With)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Type, err)
	}
	return out, nil
}

func require(kind string, infos []Info, typ string, o map[string]string) error {
	for _, in := range infos {
		if in.Type != typ {
			continue
		}
		var missing []string
		for _, r := range in.Required {
			if o[r] == "" {
				missing = append(missing, r)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("%s %q needs with.%s", kind, typ, strings.Join(missing, ", with."))
		}
		return nil
	}
	var t []string
	for _, in := range infos {
		t = append(t, in.Type)
	}
	return fmt.Errorf("unknown %s %q (want one of %s)", kind, typ, strings.Join(t, ", "))
}

// target combines a driver with checks and redacts secrets from errors.
type target struct {
	drv    Driver
	checks []Check
	res    *secrets.Resolver
}

func (t *target) clean(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s", t.res.Redact(err.Error()))
}

func (t *target) Deploy(ctx context.Context, pct, stage int) error {
	return t.clean(t.drv.SetTraffic(ctx, pct, stage))
}

func (t *target) Health(ctx context.Context, pct, _ int) error {
	for _, c := range t.checks {
		if err := c.Check(ctx, pct); err != nil {
			return t.clean(err)
		}
	}
	return nil
}

func (t *target) Rollback(ctx context.Context) error { return t.clean(t.drv.Rollback(ctx)) }

type hookDriver struct{ t ship.Target }

func (h hookDriver) SetTraffic(ctx context.Context, pct, stage int) error {
	return h.t.Deploy(ctx, pct, stage)
}
func (h hookDriver) Rollback(ctx context.Context) error { return h.t.Rollback(ctx) }

type hookCheck struct{ t ship.Target }

func (h hookCheck) Check(ctx context.Context, pct int) error { return h.t.Health(ctx, pct, 0) }

// ---- drivers -----------------------------------------------------------------

func newDriver(typ string, o map[string]string) (Driver, error) {
	if err := require("driver", Drivers, typ, o); err != nil {
		return nil, err
	}
	switch typ {
	case "istio":
		return &istio{o}, nil
	case "argo-rollouts":
		return &argo{o: o}, nil
	case "cloudrun":
		return &cloudRun{o}, nil
	case "lambda":
		return &lambda{o}, nil
	case "launchdarkly":
		return &launchDarkly{o}, nil
	case "unleash":
		return &unleash{o}, nil
	}
	return nil, fmt.Errorf("unknown driver %q", typ)
}

func kubectl(o map[string]string, args ...string) []string {
	var a []string
	if o["context"] != "" {
		a = append(a, "--context", o["context"])
	}
	if o["namespace"] != "" {
		a = append(a, "-n", o["namespace"])
	}
	return append(a, args...)
}

func atoiDefault(s string, d int) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return d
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

func send(ctx context.Context, method, u string, body any, hdr map[string]string) error {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", "keel")
	res, err := HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("%s %s: %s: %s", method, redactURL(u), res.Status, strings.TrimSpace(string(raw)))
	}
	return nil
}

func redactURL(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return "request"
	}
	p.User, p.RawQuery = nil, ""
	return p.String()
}

// ---- checks ------------------------------------------------------------------

func newCheck(typ string, o map[string]string, hooks ship.Hooks) (Check, error) {
	if err := require("check", Checks, typ, o); err != nil {
		return nil, err
	}
	switch typ {
	case "http":
		return &httpCheck{o}, nil
	case "prometheus":
		if o["max"] == "" && o["min"] == "" {
			return nil, fmt.Errorf("prometheus check needs with.max or with.min")
		}
		for _, k := range []string{"max", "min"} {
			if o[k] != "" {
				if _, err := strconv.ParseFloat(o[k], 64); err != nil {
					return nil, fmt.Errorf("prometheus with.%s=%q is not a number", k, o[k])
				}
			}
		}
		return &promCheck{o}, nil
	case "exec":
		h := hooks
		h.Health = o["command"]
		return hookCheck{h.Target()}, nil
	}
	return nil, fmt.Errorf("unknown check %q", typ)
}

type httpCheck struct{ o map[string]string }

func (c *httpCheck) Check(ctx context.Context, _ int) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.o["url"], nil)
	if err != nil {
		return err
	}
	if c.o["bearer"] != "" {
		req.Header.Set("Authorization", "Bearer "+c.o["bearer"])
	}
	res, err := HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("GET %s: %w", redactURL(c.o["url"]), err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if want := c.o["status"]; want != "" {
		if strconv.Itoa(res.StatusCode) != want {
			return fmt.Errorf("GET %s: status %d, want %s", redactURL(c.o["url"]), res.StatusCode, want)
		}
	} else if res.StatusCode >= 400 {
		return fmt.Errorf("GET %s: status %d", redactURL(c.o["url"]), res.StatusCode)
	}
	if s := c.o["contains"]; s != "" && !strings.Contains(string(body), s) {
		return fmt.Errorf("GET %s: body does not contain %q", redactURL(c.o["url"]), s)
	}
	return nil
}

type promCheck struct{ o map[string]string }

// Check runs an instant query. {{percent}} in the query is replaced with the
// current stage's percentage. A query with no data counts as 0.
func (c *promCheck) Check(ctx context.Context, pct int) error {
	q := strings.ReplaceAll(c.o["query"], "{{percent}}", strconv.Itoa(pct))
	u := strings.TrimRight(c.o["url"], "/") + "/api/v1/query?query=" + url.QueryEscape(q)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	if c.o["bearer"] != "" {
		req.Header.Set("Authorization", "Bearer "+c.o["bearer"])
	}
	res, err := HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("prometheus: %w", err)
	}
	defer res.Body.Close()
	var doc struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			ResultType string          `json:"resultType"`
			Result     json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&doc); err != nil {
		return fmt.Errorf("prometheus: bad response (%s)", res.Status)
	}
	if doc.Status != "success" {
		return fmt.Errorf("prometheus: %s", doc.Error)
	}
	var pair []any // [unix_time, "value"]
	switch doc.Data.ResultType {
	case "scalar":
		_ = json.Unmarshal(doc.Data.Result, &pair)
	case "vector":
		var vec []struct {
			Value []any `json:"value"`
		}
		_ = json.Unmarshal(doc.Data.Result, &vec)
		if len(vec) > 1 {
			return fmt.Errorf("prometheus: query returned %d series; aggregate it to one (e.g. sum(...))", len(vec))
		}
		if len(vec) == 1 {
			pair = vec[0].Value
		}
	default:
		return fmt.Errorf("prometheus: unsupported result type %q", doc.Data.ResultType)
	}
	val := 0.0 // no data (e.g. no errors yet) counts as 0
	if len(pair) == 2 {
		str, _ := pair[1].(string)
		if val, err = strconv.ParseFloat(str, 64); err != nil {
			return fmt.Errorf("prometheus: value %q is not a number", str)
		}
	}
	if m := c.o["max"]; m != "" {
		if lim, _ := strconv.ParseFloat(m, 64); val > lim {
			return fmt.Errorf("prometheus: %s = %g, above max %s", q, val, m)
		}
	}
	if m := c.o["min"]; m != "" {
		if lim, _ := strconv.ParseFloat(m, 64); val < lim {
			return fmt.Errorf("prometheus: %s = %g, below min %s", q, val, m)
		}
	}
	return nil
}
