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

	"github.com/venkymullapudi/keel/internal/modules"
	"github.com/venkymullapudi/keel/internal/secrets"
	"github.com/venkymullapudi/keel/internal/ship"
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

var (
	driverCtors = map[string]func(map[string]string) Driver{}
	checkCtors  = map[string]func(map[string]string, ship.Hooks) (Check, error){}
	moduleOf    = map[string]string{"istio": "istio", "argo-rollouts": "argo-rollouts", "cloudrun": "cloudrun", "lambda": "lambda",
		"launchdarkly": "launchdarkly", "unleash": "unleash", "prometheus": "prometheus"}
)

func registerDriver(typ string, f func(map[string]string) Driver) {
	driverCtors[typ] = f
	modules.Register(moduleOf[typ])
}

func registerCheck(typ string, f func(map[string]string, ship.Hooks) (Check, error)) {
	checkCtors[typ] = f
	modules.Register(moduleOf[typ])
}

func newDriver(typ string, o map[string]string) (Driver, error) {
	if err := require("driver", Drivers, typ, o); err != nil {
		return nil, err
	}
	f, ok := driverCtors[typ]
	if !ok {
		return nil, fmt.Errorf("driver %q: %s", typ, modules.Missing(moduleOf[typ]))
	}
	return f(o), nil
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
	case "exec":
		h := hooks
		h.Health = o["command"]
		return hookCheck{h.Target()}, nil
	}
	f, ok := checkCtors[typ]
	if !ok {
		return nil, fmt.Errorf("check %q: %s", typ, modules.Missing(moduleOf[typ]))
	}
	return f(o, hooks)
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
