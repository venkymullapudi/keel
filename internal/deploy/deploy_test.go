//go:build !keel_lean

package deploy_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/venkymullapudi/keel/internal/deploy"
	"github.com/venkymullapudi/keel/internal/secrets"
	"github.com/venkymullapudi/keel/internal/ship"
	"github.com/venkymullapudi/keel/internal/testutil"
)

var ctx = context.Background()

func res(t *testing.T, env map[string]string) *secrets.Resolver {
	r := secrets.New(t.TempDir())
	r.Getenv = func(k string) string { return env[k] }
	return r
}

func plan(tier string) ship.Plan { return ship.PlanFor(ship.Risk{Tier: tier}, 0) }

func run(t *testing.T, tgt ship.Target, tier string) error {
	return ship.Execute(ctx, plan(tier), tgt, func(ship.Stage) bool { return true }, time.Millisecond, func(ship.Event) {})
}

func build(t *testing.T, c deploy.Config, r *secrets.Resolver) ship.Target {
	t.Helper()
	tgt, _, err := deploy.Build(ctx, c, r)
	if err != nil {
		t.Fatal(err)
	}
	return tgt
}

func TestKubectlDrivers(t *testing.T) {
	log := testutil.FakeCLI(t, "kubectl", "true")
	tgt := build(t, deploy.Config{Driver: &deploy.Spec{Type: "istio", With: map[string]string{"virtualservice": "shop", "namespace": "prod", "context": "eu"}}}, res(t, nil))
	if err := run(t, tgt, "low"); err != nil {
		t.Fatal(err)
	}
	calls := testutil.ReadLog(t, log)
	if len(calls) != 2 || !strings.Contains(calls[0], `--context eu -n prod patch virtualservice shop --type=json`) ||
		!strings.Contains(calls[0], `"value":75`) || !strings.Contains(calls[0], `"value":25`) || !strings.Contains(calls[1], `"value":100`) {
		t.Fatalf("istio calls %v", calls)
	}

	os.Remove(log)
	tgt = build(t, deploy.Config{Driver: &deploy.Spec{Type: "argo-rollouts", With: map[string]string{"rollout": "shop", "namespace": "prod", "image": "app=shop:v2"}}}, res(t, nil))
	if err := run(t, tgt, "medium"); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(testutil.ReadLog(t, log), "\n")
	want := "-n prod argo rollouts set image shop app=shop:v2\n-n prod argo rollouts promote shop\n-n prod argo rollouts promote shop\n-n prod argo rollouts promote shop --full"
	if got != want {
		t.Fatalf("argo calls:\n%s", got)
	}
}

func TestCloudRunAndLambda(t *testing.T) {
	gc := testutil.FakeCLI(t, "gcloud", "true")
	aws := testutil.FakeCLI(t, "aws", "true")
	tgt := build(t, deploy.Config{Driver: &deploy.Spec{Type: "cloudrun", With: map[string]string{"service": "shop", "region": "europe-west1", "project": "p1"}}}, res(t, nil))
	if err := run(t, tgt, "low"); err != nil {
		t.Fatal(err)
	}
	calls := testutil.ReadLog(t, gc)
	if !strings.HasSuffix(calls[0], "--project p1 --to-revisions LATEST=25") || !strings.HasSuffix(calls[1], "--to-latest") {
		t.Fatalf("cloudrun %v", calls)
	}
	tgt = build(t, deploy.Config{Driver: &deploy.Spec{Type: "lambda", With: map[string]string{"function": "api", "alias": "live", "version": "7"}}}, res(t, nil))
	if err := run(t, tgt, "low"); err != nil {
		t.Fatal(err)
	}
	calls = testutil.ReadLog(t, aws)
	if !strings.Contains(calls[0], `--routing-config {"AdditionalVersionWeights":{"7":0.25}}`) ||
		!strings.Contains(calls[1], `--function-version 7 --routing-config {"AdditionalVersionWeights":{}}`) {
		t.Fatalf("lambda %v", calls)
	}
}

type recorder struct {
	mu   sync.Mutex
	reqs []string
}

func (rc *recorder) server(t *testing.T, h func(w http.ResponseWriter, r *http.Request, body string)) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rc.mu.Lock()
		rc.reqs = append(rc.reqs, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b))
		rc.mu.Unlock()
		if h != nil {
			h(w, r, string(b))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFeatureFlagDriversWithSecrets(t *testing.T) {
	var rc recorder
	srv := rc.server(t, nil)
	r := res(t, map[string]string{"LD_TOKEN": "api-ld-secret", "UNLEASH": "unleash-secret"})
	tgt := build(t, deploy.Config{Driver: &deploy.Spec{Type: "launchdarkly", With: map[string]string{
		"api": srv.URL, "token": "env://LD_TOKEN", "project": "shop", "flag": "new-checkout", "environment": "production", "on": "var-on", "off": "var-off"}}}, r)
	if err := run(t, tgt, "low"); err != nil {
		t.Fatal(err)
	}
	if len(rc.reqs) != 2 || !strings.HasPrefix(rc.reqs[0], "PATCH /api/v2/flags/shop/new-checkout api-ld-secret ") {
		t.Fatalf("ld %v", rc.reqs)
	}
	var body struct {
		Instructions []struct {
			RolloutWeights map[string]int `json:"rolloutWeights"`
		} `json:"instructions"`
	}
	json.Unmarshal([]byte(rc.reqs[0][strings.Index(rc.reqs[0], "{"):]), &body)
	if w := body.Instructions[0].RolloutWeights; w["var-on"] != 25000 || w["var-off"] != 75000 {
		t.Fatalf("weights %v", w)
	}

	rc.reqs = nil
	tgt = build(t, deploy.Config{Driver: &deploy.Spec{Type: "unleash", With: map[string]string{
		"url": srv.URL, "token": "env://UNLEASH", "project": "default", "feature": "checkout", "environment": "prod", "strategy": "abc"}}}, r)
	if err := run(t, tgt, "low"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(rc.reqs[0], "PUT /api/admin/projects/default/features/checkout/environments/prod/strategies/abc unleash-secret ") ||
		!strings.Contains(rc.reqs[0], `"rollout":"25"`) {
		t.Fatalf("unleash %v", rc.reqs)
	}
}

func TestPrometheusCheckRollsBack(t *testing.T) {
	var rc recorder
	errRate := "0.001"
	prom := rc.server(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		if r.URL.Query().Get("query") == "" {
			http.Error(w, "no query", 400)
			return
		}
		if strings.Contains(r.URL.Query().Get("query"), "50") { // breaks once we reach 50%
			errRate = "0.2"
		}
		w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"` + errRate + `"]}]}}`))
	})
	dir := t.TempDir()
	logf := filepath.Join(dir, "deploy.log")
	tgt := build(t, deploy.Config{
		Dir:      dir,
		Deploy:   "echo deploy $KEEL_PERCENT $DEPLOY_TOKEN >> " + logf,
		Rollback: "echo rollback >> " + logf,
		Env:      map[string]string{"DEPLOY_TOKEN": "env://TOK"},
		Checks:   []deploy.Spec{{Type: "prometheus", With: map[string]string{"url": prom.URL, "query": `sum(rate(errors{canary="{{percent}}"}[1m]))`, "max": "0.05"}}},
	}, res(t, map[string]string{"TOK": "t0k3n"}))
	err := run(t, tgt, "medium")
	if err == nil || !strings.Contains(err.Error(), "above max 0.05") {
		t.Fatalf("err = %v", err)
	}
	b, _ := os.ReadFile(logf)
	if got := strings.TrimSpace(string(b)); got != "deploy 5 t0k3n\ndeploy 25 t0k3n\ndeploy 50 t0k3n\nrollback" {
		t.Fatalf("log:\n%s", got)
	}
}

func TestPrometheusEdgeCases(t *testing.T) {
	reply := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(reply)) }))
	defer srv.Close()
	check := func(min, max string) error {
		with := map[string]string{"url": srv.URL, "query": "up"}
		if min != "" {
			with["min"] = min
		}
		if max != "" {
			with["max"] = max
		}
		tgt := build(t, deploy.Config{Deploy: "true", Checks: []deploy.Spec{{Type: "prometheus", With: with}}}, res(t, nil))
		return tgt.Health(ctx, 5, 1)
	}
	reply = `{"status":"success","data":{"resultType":"vector","result":[]}}`
	if err := check("", "0.1"); err != nil {
		t.Fatalf("no data should be healthy: %v", err)
	}
	reply = `{"status":"success","data":{"resultType":"scalar","result":[1700000000,"0.97"]}}`
	if err := check("0.99", ""); err == nil || !strings.Contains(err.Error(), "below min") {
		t.Fatalf("scalar min: %v", err)
	}
	reply = `{"status":"success","data":{"resultType":"vector","result":[{"value":[1,"1"]},{"value":[1,"2"]}]}}`
	if err := check("", "5"); err == nil || !strings.Contains(err.Error(), "aggregate") {
		t.Fatalf("multi-series: %v", err)
	}
	reply = `{"status":"error","error":"parse error"}`
	if err := check("", "5"); err == nil || !strings.Contains(err.Error(), "parse error") {
		t.Fatalf("error status: %v", err)
	}
}

func TestHTTPCheck(t *testing.T) {
	healthy := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hc-token" {
			w.WriteHeader(401)
			return
		}
		if !healthy {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	tgt := build(t, deploy.Config{Deploy: "true", Checks: []deploy.Spec{{Type: "http", With: map[string]string{"url": srv.URL, "bearer": "env://HC", "contains": `"ok"`}}}},
		res(t, map[string]string{"HC": "hc-token"}))
	if err := tgt.Health(ctx, 5, 1); err != nil {
		t.Fatal(err)
	}
	healthy = false
	if err := tgt.Health(ctx, 5, 1); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatal(err)
	}
}

func TestConfigErrors(t *testing.T) {
	r := res(t, nil)
	cases := []struct {
		c    deploy.Config
		want string
	}{
		{deploy.Config{}, "no deploy target"},
		{deploy.Config{Driver: &deploy.Spec{Type: "nomad"}}, `unknown driver "nomad"`},
		{deploy.Config{Driver: &deploy.Spec{Type: "lambda", With: map[string]string{"function": "f"}}}, "with.alias, with.version"},
		{deploy.Config{Deploy: "true", Checks: []deploy.Spec{{Type: "prometheus", With: map[string]string{"url": "u", "query": "q"}}}}, "max or with.min"},
		{deploy.Config{Deploy: "true", Checks: []deploy.Spec{{Type: "prometheus", With: map[string]string{"url": "u", "query": "q", "max": "lots"}}}}, "not a number"},
		{deploy.Config{Deploy: "true", Env: map[string]string{"K": "env://NOPE"}}, "NOPE is not set"},
	}
	for _, c := range cases {
		if _, _, err := deploy.Build(ctx, c.c, r); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("want %q, got %v", c.want, err)
		}
	}
}

func TestSecretsRedactedFromErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte("bad token " + r.Header.Get("Authorization")))
	}))
	defer srv.Close()
	tgt := build(t, deploy.Config{Driver: &deploy.Spec{Type: "unleash", With: map[string]string{
		"url": srv.URL, "token": "env://T", "project": "p", "feature": "f", "environment": "e", "strategy": "s"}}},
		res(t, map[string]string{"T": "very-secret-token"}))
	err := tgt.Deploy(ctx, 5, 1)
	if err == nil || strings.Contains(err.Error(), "very-secret-token") {
		t.Fatalf("secret leaked or no error: %v", err)
	}
}
