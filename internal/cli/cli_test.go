package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/cli"
	"github.com/venkymullapudi/keel/internal/testutil"
)

func run(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	app := &cli.App{Dir: dir, Out: &out, Err: &errb, In: strings.NewReader("")}
	err := app.Run(args)
	return out.String() + errb.String(), err
}

func must(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := run(t, dir, args...)
	if err != nil {
		t.Fatalf("keel %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func TestEndToEnd(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	tr := testutil.New(t)
	tr.Write("go.mod", "module example.com/e2e\n\ngo 1.22\n")
	tr.Write("auth/auth.go", "package auth\n\nfunc Login() bool {\n\treturn true\n}\n")
	tr.Write("auth/auth_test.go", "package auth\n\nimport \"testing\"\n\nfunc TestLogin(t *testing.T) { Login() }\n")
	tr.Write("web/web.go", "package web\n")
	tr.Write("web/web_test.go", "package web\n\nimport \"testing\"\n\nfunc TestW(t *testing.T) {}\n")
	tr.Commit("init")
	must(t, tr.Dir, "init", "--no-hooks")

	// teammate's agent claims auth/
	tr.Git("checkout", "-q", "-b", "alice/limits")
	must(t, tr.Dir, "start", "Rate limit login", "-p", "add rate limiting", "--agent", "claude-code", "--scope", "auth/")
	tr.Write("auth/auth.go", "package auth\n\nfunc Login() bool {\n\treturn limited()\n}\n\nfunc limited() bool { return true }\n")
	must(t, tr.Dir, "commit", "-a", "-m", "limit")
	must(t, tr.Dir, "done")
	tr.Commit("done")

	// me
	tr.Git("checkout", "-q", "main")
	tr.Git("checkout", "-q", "-b", "me/sso")
	out := must(t, tr.Dir, "start", "Add SSO", "-p", "support SSO in Login", "--agent", "cursor")
	if !strings.Contains(out, "Add SSO") {
		t.Fatalf("start output: %s", out)
	}
	tr.Write("auth/auth.go", "package auth\n\nfunc Login() bool {\n\treturn sso()\n}\n\nfunc sso() bool { return true }\n")

	out = must(t, tr.Dir, "radar")
	if !strings.Contains(out, "conflict") || !strings.Contains(out, "auth/auth.go") {
		t.Fatalf("radar should flag conflict:\n%s", out)
	}
	if _, err := run(t, tr.Dir, "radar", "--strict"); err == nil {
		t.Fatal("radar --strict should fail on conflict")
	}

	out = must(t, tr.Dir, "test", "--json")
	var sel struct {
		Selection struct{ Selected []string } `json:"selection"`
		Command   string                      `json:"command"`
	}
	if err := json.Unmarshal([]byte(out), &sel); err != nil {
		t.Fatal(err, out)
	}
	if strings.Join(sel.Selection.Selected, ",") != "example.com/e2e/auth" {
		t.Fatalf("selection %+v", sel)
	}
	out = must(t, tr.Dir, "test")
	if !strings.Contains(out, "1/2 passed") {
		t.Fatalf("test run:\n%s", out)
	}

	out = must(t, tr.Dir, "commit", "-a", "-m", "sso", "-p", "use the google provider")
	if !strings.Contains(out, "Add SSO") {
		t.Fatalf("commit output: %s", out)
	}
	msg := tr.Git("log", "-1", "--format=%B")
	if !strings.Contains(msg, "Keel-Intent: k-") {
		t.Fatalf("trailer missing: %s", msg)
	}

	out = must(t, tr.Dir, "why", "auth/auth.go:4")
	for _, want := range []string{"Add SSO", "support SSO in Login", "use the google provider", "cursor"} {
		if !strings.Contains(out, want) {
			t.Errorf("why missing %q:\n%s", want, out)
		}
	}
	out = must(t, tr.Dir, "log")
	if !strings.Contains(out, "◆ Add SSO") {
		t.Fatalf("log:\n%s", out)
	}
	out = must(t, tr.Dir, "intents", "--all")
	if !strings.Contains(out, "Rate limit login") || !strings.Contains(out, "Add SSO") {
		t.Fatalf("intents:\n%s", out)
	}
	out = must(t, tr.Dir, "pr")
	for _, want := range []string{"## Add SSO", "> support SSO in Login", "use the google provider", "conflict", "auth/auth.go", "### Rollout"} {
		if !strings.Contains(out, want) {
			t.Errorf("pr missing %q:\n%s", want, out)
		}
	}
	out = must(t, tr.Dir, "status")
	for _, want := range []string{"Intent", "Radar", "Tests", "Ship", "risk"} {
		if !strings.Contains(out, want) {
			t.Errorf("status missing %q", want)
		}
	}

	// ship with real hooks
	tr.Write(".keel/config.json", `{"ship":{"deploy":"echo $KEEL_PERCENT >> deploy.log","health":"true"}}`)
	out = must(t, tr.Dir, "ship", "--exec", "--yes", "--bake-scale", "0.0001")
	if !strings.Contains(out, "fully rolled out") {
		t.Fatalf("ship:\n%s", out)
	}
	b, _ := os.ReadFile(tr.Dir + "/deploy.log")
	if !strings.HasSuffix(strings.TrimSpace(string(b)), "100") {
		t.Fatalf("deploy log: %s", b)
	}
}

func TestHooksRecordIntentOnPlainCommit(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	tr := testutil.New(t)
	tr.Write("a.txt", "a\n")
	tr.Commit("init")
	must(t, tr.Dir, "start", "Hooked work", "-p", "do the thing")

	msgFile := tr.Dir + "/.git/COMMIT_EDITMSG"
	os.WriteFile(msgFile, []byte("plain commit\n"), 0o644)
	must(t, tr.Dir, "hook", "prepare-commit-msg", msgFile, "message")
	b, _ := os.ReadFile(msgFile)
	if !strings.Contains(string(b), "Keel-Intent: k-") {
		t.Fatalf("hook didn't add trailer: %s", b)
	}
	// idempotent
	must(t, tr.Dir, "hook", "prepare-commit-msg", msgFile, "message")
	b2, _ := os.ReadFile(msgFile)
	if strings.Count(string(b2), "Keel-Intent") != 1 {
		t.Fatalf("trailer duplicated: %s", b2)
	}
}

func TestUnknownCommand(t *testing.T) {
	if _, err := run(t, t.TempDir(), "frobnicate"); err == nil {
		t.Fatal("want error")
	}
	out := must(t, t.TempDir(), "help")
	if !strings.Contains(out, "intent control") {
		t.Fatal(out)
	}
}

func TestPrePushHookBlocksConflicts(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	tr := testutil.New(t)
	tr.Write("f.txt", testutil.Lines(10))
	tr.Commit("init")
	must(t, tr.Dir, "init", "--pre-push")
	hook, err := os.ReadFile(tr.Dir + "/.git/hooks/pre-push")
	if err != nil || !strings.Contains(string(hook), "radar --strict") {
		t.Fatalf("pre-push hook not installed: %s %v", hook, err)
	}
	if _, err := os.Stat(tr.Dir + "/.git/hooks/post-commit"); err != nil {
		t.Fatal("post-commit hook missing")
	}
}
