//go:build !keel_lean

package cli_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/testutil"
)

func integrationRepo(t *testing.T) *testutil.Repo {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	for _, e := range []string{"GITHUB_ACTIONS", "GITLAB_CI", "CIRCLECI", "JENKINS_URL", "BUILDKITE", "TF_BUILD", "BITBUCKET_BUILD_NUMBER", "DRONE", "CI_SYSTEM_NAME", "KEEL_BASE", "GITHUB_TOKEN", "GH_TOKEN"} {
		t.Setenv(e, "")
	}
	tr := testutil.New(t)
	tr.Write("a.txt", "a\n")
	tr.Commit("init")
	tr.Git("remote", "add", "origin", "git@github.com:acme/shop.git")
	return tr
}

func TestPROpenOnGitHub(t *testing.T) {
	tr := integrationRepo(t)
	var got struct {
		path, auth string
		body       map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path, got.auth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got.body)
		w.WriteHeader(201)
		w.Write([]byte(`{"html_url":"https://github.com/acme/shop/pull/12"}`))
	}))
	defer srv.Close()
	t.Setenv("KEEL_TEST_GH", "ghp_secret_value")
	tr.Write(".keel/config.json", `{"host":{"api":"`+srv.URL+`","token":"env://KEEL_TEST_GH"}}`)

	tr.Git("checkout", "-q", "-b", "me/sso")
	must(t, tr.Dir, "start", "Add SSO", "-p", "support SSO", "--agent", "cursor")
	tr.Write("a.txt", "sso\n")
	must(t, tr.Dir, "commit", "-a", "-m", "sso")

	if out, err := run(t, tr.Dir, "pr", "--open"); err == nil || !strings.Contains(out+err.Error(), "push it first") {
		t.Fatalf("unpushed branch should be refused: %v %s", err, out)
	}
	tr.Git("update-ref", "refs/remotes/origin/me/sso", "HEAD") // as if pushed
	out := must(t, tr.Dir, "pr", "--open", "--draft")
	if !strings.Contains(out, "https://github.com/acme/shop/pull/12") {
		t.Fatalf("out: %s", out)
	}
	if got.path != "/repos/acme/shop/pulls" || got.auth != "Bearer ghp_secret_value" {
		t.Fatalf("request %+v", got)
	}
	if got.body["title"] != "Add SSO" || got.body["head"] != "me/sso" || got.body["base"] != "main" || got.body["draft"] != true {
		t.Fatalf("body %v", got.body)
	}
	if !strings.Contains(got.body["body"].(string), "> support SSO") {
		t.Fatalf("PR body lacks intent: %v", got.body["body"])
	}
}

func TestCIInitAndBaseDetection(t *testing.T) {
	tr := integrationRepo(t)
	// no CI config yet: inferred from the GitHub remote
	if out := must(t, tr.Dir, "ci", "show"); !strings.Contains(out, "venkymullapudi/keel@main") {
		t.Fatalf("show: %s", out)
	}
	out := must(t, tr.Dir, "ci", "init", "gitlab")
	if !strings.Contains(out, "wrote .gitlab-ci.yml") {
		t.Fatal(out)
	}
	b, _ := os.ReadFile(filepath.Join(tr.Dir, ".gitlab-ci.yml"))
	if !strings.Contains(string(b), "keel test --ci") {
		t.Fatal(string(b))
	}
	os.WriteFile(filepath.Join(tr.Dir, ".gitlab-ci.yml"), []byte("mine\n"), 0o644)
	out = must(t, tr.Dir, "ci", "init", "gitlab")
	b, _ = os.ReadFile(filepath.Join(tr.Dir, ".gitlab-ci.yml"))
	if string(b) != "mine\n" || !strings.Contains(out, "already exists") {
		t.Fatalf("clobbered existing CI config: %q", b)
	}
	// an existing CI config is picked when no provider is named
	if out = must(t, tr.Dir, "ci", "show"); out != "mine\n" && !strings.Contains(out, "CI_MERGE_REQUEST") {
		t.Fatalf("show: %s", out)
	}
	if _, err := run(t, tr.Dir, "ci", "init", "teamcity"); err == nil {
		t.Fatal("unknown CI should error")
	}

	// inside GitHub Actions, the PR's base branch is used automatically
	tr.Git("branch", "release")
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_BASE_REF", "release")
	out = must(t, tr.Dir, "status", "--json")
	var s struct{ Base string }
	json.Unmarshal([]byte(out), &s)
	if s.Base != "release" {
		t.Fatalf("base = %q", s.Base)
	}
}

func TestSecretCommand(t *testing.T) {
	tr := integrationRepo(t)
	t.Setenv("KEEL_TEST_SECRET", "correct-horse-battery")
	out := must(t, tr.Dir, "secret", "get", "env://KEEL_TEST_SECRET")
	if strings.Contains(out, "correct-horse") || !strings.Contains(out, "co••••••ry") {
		t.Fatalf("not masked: %s", out)
	}
	if out := must(t, tr.Dir, "secret", "get", "env://KEEL_TEST_SECRET", "--reveal"); strings.TrimSpace(out) != "correct-horse-battery" {
		t.Fatal(out)
	}
	if _, err := run(t, tr.Dir, "secret", "get", "plain-text"); err == nil {
		t.Fatal("plain value should be rejected")
	}
	out = must(t, tr.Dir, "secret", "list")
	for _, want := range []string{"HashiCorp Vault", "1Password", "AWS Secrets Manager", "Google Secret Manager", "Azure Key Vault", "Doppler", "Bitwarden", "Kubernetes"} {
		if !strings.Contains(out, want) {
			t.Errorf("secret list missing %s", want)
		}
	}
}

func TestShipWithDriverAndSecretEnv(t *testing.T) {
	tr := integrationRepo(t)
	t.Setenv("KEEL_DEPLOY_KEY", "dk-123")
	tr.Write(".keel/config.json", `{"ship":{
	  "driver":{"type":"exec","with":{"deploy":"echo $KEEL_PERCENT $DEPLOY_KEY >> deploy.log","rollback":"echo rb >> deploy.log"}},
	  "checks":[{"type":"exec","with":{"command":"test -f deploy.log"}}],
	  "env":{"DEPLOY_KEY":"env://KEEL_DEPLOY_KEY"}}}`)
	tr.Write("a.txt", "change\n")
	out := must(t, tr.Dir, "ship", "--exec", "--yes", "--bake-scale", "0.0001")
	if !strings.Contains(out, "via exec + exec") || !strings.Contains(out, "fully rolled out") {
		t.Fatalf("ship: %s", out)
	}
	b, _ := os.ReadFile(filepath.Join(tr.Dir, "deploy.log"))
	if !strings.HasSuffix(strings.TrimSpace(string(b)), "100 dk-123") {
		t.Fatalf("log: %s", b)
	}
}

func TestDoctor(t *testing.T) {
	tr := integrationRepo(t)
	tr.Write(".keel/config.json", `{"host":{"token":"op://Eng/GitHub/token"},"ship":{"driver":{"type":"istio","with":{"virtualservice":"shop"}}}}`)
	t.Setenv("PATH", "/usr/bin:/bin") // no op CLI
	out, _ := run(t, tr.Dir, "doctor")
	for _, want := range []string{"github · github.com/acme/shop", "driver     istio", "1Password"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor missing %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "host.token") && !strings.Contains(out, "op") {
		t.Errorf("doctor should flag the unresolvable token:\n%s", out)
	}
}
