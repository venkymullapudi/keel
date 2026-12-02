//go:build !keel_lean

package secrets_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/secrets"
	"github.com/venkymullapudi/keel/internal/testutil"
)

var ctx = context.Background()

func resolver(t *testing.T, env map[string]string) *secrets.Resolver {
	r := secrets.New(t.TempDir())
	r.Getenv = func(k string) string { return env[k] }
	return r
}

func TestPlainValuesPassThrough(t *testing.T) {
	r := resolver(t, nil)
	for _, v := range []string{"hunter2", "https://example.com/x", "", "unknown://x"} {
		got, err := r.Resolve(ctx, v)
		if err != nil || got != v {
			t.Errorf("Resolve(%q) = %q, %v", v, got, err)
		}
	}
}

func TestEnvAndFile(t *testing.T) {
	r := resolver(t, map[string]string{"TOKEN": "abc123", "JSON": `{"a":{"b":"deep"}}`})
	if v, _ := r.Resolve(ctx, "env://TOKEN"); v != "abc123" {
		t.Fatal(v)
	}
	if v, _ := r.Resolve(ctx, "env://JSON#a.b"); v != "deep" {
		t.Fatal(v)
	}
	if _, err := r.Resolve(ctx, "env://MISSING"); err == nil || !strings.Contains(err.Error(), "MISSING is not set") {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(r.Dir, "creds.json"), []byte(`{"token":"from-file"}`+"\n"), 0o600)
	if v, err := r.Resolve(ctx, "file://creds.json#token"); v != "from-file" {
		t.Fatal(v, err)
	}
}

func TestVaultKV2andKV1(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Vault-Token") != "s.root" || req.Header.Get("X-Vault-Namespace") != "team" {
			http.Error(w, "denied", 403)
			return
		}
		switch req.URL.Path {
		case "/v1/secret/data/keel":
			w.Write([]byte(`{"data":{"data":{"github":"ghp_v2","other":"x"},"metadata":{"version":3}}}`))
		case "/v1/kv/keel":
			w.Write([]byte(`{"data":{"token":"v1-token"}}`))
		default:
			http.NotFound(w, req)
		}
	}))
	defer srv.Close()
	r := resolver(t, map[string]string{"VAULT_ADDR": srv.URL + "/", "VAULT_TOKEN": "s.root", "VAULT_NAMESPACE": "team"})
	r.HTTP = srv.Client()
	if v, err := r.Resolve(ctx, "vault://secret/data/keel#github"); v != "ghp_v2" {
		t.Fatal(v, err)
	}
	if v, err := r.Resolve(ctx, "vault://kv/keel"); v != "v1-token" { // single key: no #field needed
		t.Fatal(v, err)
	}
	if _, err := r.Resolve(ctx, "vault://secret/data/keel"); err == nil || !strings.Contains(err.Error(), "add #key") {
		t.Fatal(err)
	}
	if _, err := r.Resolve(ctx, "vault://nope"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatal(err)
	}
	bad := resolver(t, map[string]string{"VAULT_ADDR": srv.URL, "VAULT_TOKEN": "wrong"})
	bad.HTTP = srv.Client()
	if _, err := bad.Resolve(ctx, "vault://kv/keel"); err == nil || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("error must not leak token: %v", err)
	}
}

func TestCLIBackends(t *testing.T) {
	opLog := testutil.FakeCLI(t, "op", `echo "op-secret"`)
	awsLog := testutil.FakeCLI(t, "aws", `case "$1" in secretsmanager) echo '{"token":"aws-tok"}';; ssm) echo "ssm-val";; esac`)
	gcLog := testutil.FakeCLI(t, "gcloud", `echo "gcp-val"`)
	azLog := testutil.FakeCLI(t, "az", `echo "az-val"`)
	dpLog := testutil.FakeCLI(t, "doppler", `echo "dp-val"`)
	testutil.FakeCLI(t, "bws", `echo '{"id":"1","value":"bw-val"}'`)
	k8sLog := testutil.FakeCLI(t, "kubectl", `printf 'azhzLXZhbA=='`) // base64("k8s-val")
	r := resolver(t, nil)
	cases := map[string]string{
		"op://Eng/GitHub/token":         "op-secret",
		"aws-sm://prod/keel#token":      "aws-tok",
		"aws-ssm:///keel/token":         "ssm-val",
		"gcp-sm://my-proj/keel-token":   "gcp-val",
		"azure-kv://kv-prod/keel-token": "az-val",
		"doppler://shop/prd/DEPLOY_KEY": "dp-val",
		"bws://3fa85f64-5717-4562":      "bw-val",
		"k8s://prod/keel-secrets#token": "k8s-val",
	}
	for ref, want := range cases {
		got, err := r.Resolve(ctx, ref)
		if err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", ref, got, err, want)
		}
	}
	must := func(log, want string) {
		t.Helper()
		got := strings.Join(testutil.ReadLog(t, log), " | ")
		if !strings.Contains(got, want) {
			t.Errorf("args %q missing %q", got, want)
		}
	}
	must(opLog, "read --no-newline op://Eng/GitHub/token")
	must(awsLog, "secretsmanager get-secret-value --secret-id prod/keel --query SecretString --output text")
	must(awsLog, "ssm get-parameter --name /keel/token --with-decryption")
	must(gcLog, "secrets versions access latest --secret keel-token --project my-proj")
	must(azLog, "keyvault secret show --vault-name kv-prod --name keel-token")
	must(dpLog, "secrets get DEPLOY_KEY --plain --project shop --config prd")
	must(k8sLog, "get secret keel-secrets -n prod -o jsonpath={.data.token}")
}

func TestCachingAndRedaction(t *testing.T) {
	log := testutil.FakeCLI(t, "op", `echo "super-secret-value"`)
	r := resolver(t, nil)
	for i := 0; i < 3; i++ {
		if _, err := r.Resolve(ctx, "op://a/b/c"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(testutil.ReadLog(t, log)); n != 1 {
		t.Fatalf("op called %d times, want 1 (cache)", n)
	}
	if got := r.Redact("deploy failed: token super-secret-value rejected"); strings.Contains(got, "super-secret") {
		t.Fatalf("not redacted: %s", got)
	}
}

func TestMissingCLI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r := resolver(t, nil)
	_, err := r.Resolve(ctx, "op://a/b/c")
	if err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatal(err)
	}
	for _, b := range r.Backends() {
		if b.Scheme == "op" && b.Ready() == "" {
			t.Fatal("op should report not ready")
		}
	}
}

func TestFlagInjectionRejected(t *testing.T) {
	testutil.FakeCLI(t, "aws", `echo leaked`)
	r := resolver(t, nil)
	for _, ref := range []string{"aws-sm://--endpoint-url=http://evil", "gcp-sm://p/-x", "azure-kv://-v/name"} {
		if _, err := r.Resolve(ctx, ref); err == nil || !strings.Contains(err.Error(), "may not start with '-'") {
			t.Errorf("%s: %v", ref, err)
		}
	}
}
