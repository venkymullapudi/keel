package setup_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/setup"
	"github.com/venkymullapudi/keel/internal/testutil"
)

func TestDetect(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	tr := testutil.New(t)
	tr.Git("remote", "add", "origin", "git@gitlab.com:acme/shop.git")
	tr.Write(".gitlab-ci.yml", "x")
	tr.Write("Jenkinsfile", "x")
	tr.Write(".keel/config.json", `{"ai":{"enabled":true},"ship":{"driver":{"type":"istio"}},"host":{"token":"vault://a/b#c"},"notify":[{"type":"teams","url":"env://X"}]}`)
	got := setup.Detect(tr.Dir)
	for _, id := range []string{"gitlab", "ci-gitlab", "ci-jenkins", "istio", "vault", "teams", "ai"} {
		if !got[id] {
			t.Errorf("did not detect %s (got %v)", id, got)
		}
	}
	if got["github"] || got["slack"] {
		t.Errorf("false positives: %v", got)
	}
}

func TestQuestionnaire(t *testing.T) {
	// host: keep detected; ci: pick 1 and 2; deploy: none; check: 1; secrets: 2 (1Password); chat: 1,3; ai: yes
	in := strings.NewReader("\n1,2\n0\n1\n2\n1 3\ny\n")
	var out bytes.Buffer
	ids, err := setup.Ask(in, &out, map[string]bool{"gitlab": true, "istio": true})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids, ","); got != "gitlab,ci-github,ci-gitlab,prometheus,1password,slack,discord,ai" {
		t.Fatalf("got %s", got)
	}
	if !strings.Contains(out.String(), "[x] 2. GitLab") || !strings.Contains(out.String(), "Where do you keep secrets?") {
		t.Fatalf("prompt text:\n%s", out.String())
	}
	if _, err := setup.Ask(strings.NewReader("9\n"), &out, nil); err == nil {
		t.Fatal("out-of-range answer accepted")
	}
}

func TestRunBuildsTailoredBinaryAndConfig(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	tr := testutil.New(t)
	os.MkdirAll(filepath.Join(tr.Dir, ".keel"), 0o755)
	os.WriteFile(filepath.Join(tr.Dir, ".keel/config.json"), []byte(`{"base":"main","notify":[{"type":"slack","url":"vault://x/y#z"}]}`), 0o644)
	var gotArgs []string
	var out bytes.Buffer
	err := setup.Run(setup.Options{
		Dir: tr.Dir, Modules: []string{"slack", "github", "ai", "teams"}, Config: true, Out: &out,
		Run: func(name string, args, env []string) error { gotArgs = args; return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := strings.Join(gotArgs, " ")
	if cmd != "install -tags keel_lean,keel_ai,keel_github,keel_slack,keel_teams -ldflags=-s -w github.com/venkymullapudi/keel/cmd/keel@latest" {
		t.Fatalf("build command: %s", cmd)
	}
	var cfg map[string]any
	b, _ := os.ReadFile(filepath.Join(tr.Dir, ".keel/config.json"))
	json.Unmarshal(b, &cfg)
	if cfg["base"] != "main" {
		t.Error("existing config lost")
	}
	targets := cfg["notify"].([]any)
	if len(targets) != 2 || targets[0].(map[string]any)["url"] != "vault://x/y#z" || targets[1].(map[string]any)["url"] != "env://KEEL_TEAMS_WEBHOOK" {
		t.Errorf("notify %v", targets)
	}
	if cfg["ai"].(map[string]any)["api_key"] != "env://ANTHROPIC_API_KEY" {
		t.Errorf("ai %v", cfg["ai"])
	}
	if strings.Contains(string(b), "https://hooks") {
		t.Error("a webhook URL was written into the repo")
	}
	if !strings.Contains(out.String(), "chat     Slack, Microsoft Teams") {
		t.Errorf("summary:\n%s", out.String())
	}
	if err := setup.Run(setup.Options{Modules: []string{"nope"}, Out: &out}); err == nil {
		t.Error("unknown module accepted")
	}
	out.Reset()
	setup.Run(setup.Options{All: true, PrintCmd: true, Out: &out})
	if !strings.Contains(out.String(), "go install '-ldflags=-s -w' github.com/venkymullapudi/keel/cmd/keel@latest") || strings.Contains(out.String(), "-tags") {
		t.Errorf("full build command:\n%s", out.String())
	}
}
