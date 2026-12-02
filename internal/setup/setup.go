// Package setup is the install questionnaire: it asks which tools a team
// uses, then builds a keel binary containing only those integrations and
// writes a starter config.
package setup

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/venkymullapudi/keel/internal/hosts"
	"github.com/venkymullapudi/keel/internal/modules"
)

// Module path used for go install.
const Module = "github.com/venkymullapudi/keel/cmd/keel"

// Options control a run.
type Options struct {
	Dir      string   // repository to inspect and configure ("" = none)
	Modules  []string // preset answers (non-interactive); nil = ask
	All      bool     // full build
	Yes      bool     // accept detected defaults without asking
	PrintCmd bool     // print the build command instead of running it
	Version  string   // module version to install, default "latest"
	Source   string   // build from this local checkout instead of the module proxy
	Config   bool     // write starter config into Dir
	In       io.Reader
	Out      io.Writer
	Run      func(name string, args []string, env []string) error // runs go install (tests replace it)
}

// Detect suggests modules from what's already in the repository.
func Detect(dir string) map[string]bool {
	want := map[string]bool{}
	if dir == "" {
		return want
	}
	if out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output(); err == nil {
		if r, err := hosts.ParseRemote(strings.TrimSpace(string(out))); err == nil {
			if id := map[string]string{hosts.GitHub: "github", hosts.GitLab: "gitlab", hosts.Bitbucket: "bitbucket", hosts.Azure: "azure-devops", hosts.Gitea: "gitea"}[r.Provider]; id != "" {
				want[id] = true
			}
		}
	}
	exists := func(p string) bool { _, err := os.Stat(filepath.Join(dir, p)); return err == nil }
	for p, id := range map[string]string{
		".github/workflows": "ci-github", ".gitlab-ci.yml": "ci-gitlab", ".circleci/config.yml": "ci-circleci",
		"Jenkinsfile": "ci-jenkins", ".buildkite": "ci-buildkite", "azure-pipelines.yml": "ci-azure",
		"bitbucket-pipelines.yml": "ci-bitbucket", ".drone.yml": "ci-drone", ".woodpecker.yml": "ci-drone",
	} {
		if exists(p) {
			want[id] = true
		}
	}
	// modules an existing config already relies on
	if b, err := os.ReadFile(filepath.Join(dir, ".keel", "config.json")); err == nil {
		s := string(b)
		for needle, id := range map[string]string{
			`"istio"`: "istio", `"argo-rollouts"`: "argo-rollouts", `"cloudrun"`: "cloudrun", `"lambda"`: "lambda",
			`"launchdarkly"`: "launchdarkly", `"unleash"`: "unleash", `"prometheus"`: "prometheus",
			"vault://": "vault", "op://": "1password", "aws-sm://": "aws-secrets", "aws-ssm://": "aws-secrets",
			"gcp-sm://": "gcp-secrets", "azure-kv://": "azure-keyvault", "doppler://": "doppler", "bws://": "bitwarden",
			"k8s://": "k8s-secrets", `"slack"`: "slack", `"teams"`: "teams", `"discord"`: "discord",
			`"google-chat"`: "google-chat", `"mattermost"`: "mattermost",
		} {
			if strings.Contains(s, needle) {
				want[id] = true
			}
		}
		var c struct {
			AI struct{ Enabled bool } `json:"ai"`
		}
		if json.Unmarshal(b, &c) == nil && c.AI.Enabled {
			want["ai"] = true
		}
	}
	return want
}

// Ask runs the questionnaire and returns the chosen module ids.
func Ask(in io.Reader, out io.Writer, preset map[string]bool) ([]string, error) {
	rd := bufio.NewReader(in)
	p := func(f string, v ...any) { fmt.Fprintf(out, f, v...) }
	p("\nKeel builds a binary with only the integrations you use.\n")
	p("For each question, type the numbers you want (e.g. 1,3), Enter to keep the [x] picks, or 0 for none.\n")
	chosen := map[string]bool{}
	for _, g := range modules.Groups {
		var opts []modules.Module
		for _, m := range modules.Catalog {
			if m.Group == g.ID {
				opts = append(opts, m)
			}
		}
		p("\n%s\n", g.Question)
		if g.ID == "ai" {
			def := "y/N"
			if preset["ai"] {
				def = "Y/n"
			}
			p("  %s — %s [%s] ", opts[0].Name, opts[0].Note, def)
			line, err := rd.ReadString('\n')
			if err != nil && line == "" && !errors.Is(err, io.EOF) {
				return nil, err
			}
			line = strings.ToLower(strings.TrimSpace(line))
			if line == "y" || line == "yes" || (line == "" && preset["ai"]) {
				chosen["ai"] = true
			}
			continue
		}
		for i, m := range opts {
			mark := " "
			if preset[m.ID] {
				mark = "x"
			}
			p("  [%s] %d. %-28s %s\n", mark, i+1, m.Name, m.Note)
		}
		p("  > ")
		line, err := rd.ReadString('\n')
		if err != nil && line == "" && !errors.Is(err, io.EOF) {
			return nil, err
		}
		line = strings.TrimSpace(line)
		switch line {
		case "":
			for _, m := range opts {
				if preset[m.ID] {
					chosen[m.ID] = true
				}
			}
		case "0", "none", "n":
		default:
			for _, f := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' }) {
				n, err := strconv.Atoi(f)
				if err != nil || n < 1 || n > len(opts) {
					return nil, fmt.Errorf("%q is not one of 1-%d", f, len(opts))
				}
				chosen[opts[n-1].ID] = true
			}
		}
	}
	var ids []string
	for _, m := range modules.Catalog {
		if chosen[m.ID] {
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}

// Command returns the go install invocation for a module set.
func Command(ids []string, all bool, version, source string) (args []string, dir string) {
	if version == "" {
		version = "latest"
	}
	args = []string{"install"}
	if !all {
		args = append(args, "-tags", modules.Tags(ids))
	}
	args = append(args, "-ldflags=-s -w")
	if source != "" {
		return append(args, "./cmd/keel"), source
	}
	return append(args, Module+"@"+version), ""
}

// Run is the whole flow.
func Run(o Options) error {
	p := func(f string, v ...any) { fmt.Fprintf(o.Out, f, v...) }
	var ids []string
	switch {
	case o.All:
		for _, m := range modules.Catalog {
			ids = append(ids, m.ID)
		}
	case o.Modules != nil:
		for _, id := range o.Modules {
			if _, ok := modules.ByID(id); !ok {
				return fmt.Errorf("unknown module %q (see keel-setup --list)", id)
			}
		}
		ids = o.Modules
	default:
		detected := Detect(o.Dir)
		if o.Yes {
			for _, m := range modules.Catalog {
				if detected[m.ID] {
					ids = append(ids, m.ID)
				}
			}
		} else {
			var err error
			if ids, err = Ask(o.In, o.Out, detected); err != nil {
				return err
			}
		}
	}
	sort.SliceStable(ids, func(i, j int) bool { return catalogIndex(ids[i]) < catalogIndex(ids[j]) })

	p("\n%s\n", summary(ids, o.All))
	args, dir := Command(ids, o.All, o.Version, o.Source)
	cmdline := "go " + quote(args)
	if dir != "" {
		cmdline = "(cd " + dir + " && " + cmdline + ")"
	}
	if o.PrintCmd {
		p("\nBuild it with:\n  %s\n", cmdline)
	} else {
		p("\nBuilding: %s\n", cmdline)
		run := o.Run
		if run == nil {
			run = goInstall(dir, o.Out)
		}
		if err := run("go", args, []string{"CGO_ENABLED=0"}); err != nil {
			return fmt.Errorf("build failed: %w (is Go 1.25+ installed? https://go.dev/dl)", err)
		}
		p("✓ installed keel (%s)\n", where())
	}
	if o.Config && o.Dir != "" && !o.PrintCmd { // --print is a dry run
		path, wrote, err := StarterConfig(o.Dir, ids)
		if err != nil {
			return err
		}
		if wrote {
			p("✓ wrote %s — fill in the env vars it references, then run `keel doctor`\n", path)
		}
	}
	return nil
}

func goInstall(dir string, out io.Writer) func(string, []string, []string) error {
	return func(name string, args, env []string) error {
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), env...)
		cmd.Stdout, cmd.Stderr = out, out
		return cmd.Run()
	}
}

func where() string {
	out, err := exec.Command("go", "env", "GOBIN").Output()
	if err == nil && strings.TrimSpace(string(out)) != "" {
		return filepath.Join(strings.TrimSpace(string(out)), "keel")
	}
	out, err = exec.Command("go", "env", "GOPATH").Output()
	if err == nil {
		return filepath.Join(strings.TrimSpace(string(out)), "bin", "keel")
	}
	return "$GOPATH/bin/keel"
}

func catalogIndex(id string) int {
	for i, m := range modules.Catalog {
		if m.ID == id {
			return i
		}
	}
	return len(modules.Catalog)
}

func summary(ids []string, all bool) string {
	if all {
		return "Full build: every integration."
	}
	if len(ids) == 0 {
		return "Core only: " + strings.Join(modules.Always, "; ") + "."
	}
	by := map[string][]string{}
	for _, id := range ids {
		m, _ := modules.ByID(id)
		by[m.Group] = append(by[m.Group], m.Name)
	}
	var b strings.Builder
	b.WriteString("Your keel will include:")
	for _, g := range modules.Groups {
		if len(by[g.ID]) > 0 {
			fmt.Fprintf(&b, "\n  %-8s %s", g.ID, strings.Join(by[g.ID], ", "))
		}
	}
	b.WriteString("\n  core     always: intent, radar, test selection, staged rollouts, advice, dashboard")
	return b.String()
}

func quote(args []string) string {
	q := make([]string, len(args))
	for i, a := range args {
		if strings.ContainsAny(a, " \t'\"") {
			q[i] = "'" + a + "'"
		} else {
			q[i] = a
		}
	}
	return strings.Join(q, " ")
}

// StarterConfig adds config stanzas for chosen modules to .keel/config.json
// without touching anything already set. Webhook URLs and keys are env://
// references, so no secret is ever written to the repository.
func StarterConfig(dir string, ids []string) (string, bool, error) {
	path := filepath.Join(dir, ".keel", "config.json")
	cfg := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			return path, false, fmt.Errorf("%s: %w", path, err)
		}
	}
	changed := false
	has := map[string]bool{}
	for _, id := range ids {
		has[id] = true
	}
	if has["ai"] {
		if _, ok := cfg["ai"]; !ok {
			cfg["ai"] = map[string]any{"enabled": true, "api_key": "env://ANTHROPIC_API_KEY"}
			changed = true
		}
	}
	var targets []any
	if existing, ok := cfg["notify"].([]any); ok {
		targets = existing
	}
	present := map[string]bool{}
	for _, t := range targets {
		if m, ok := t.(map[string]any); ok {
			present[fmt.Sprint(m["type"])] = true
		}
	}
	for _, chat := range []string{"slack", "teams", "discord", "google-chat", "mattermost"} {
		if has[chat] && !present[chat] {
			env := "KEEL_" + strings.ToUpper(strings.ReplaceAll(chat, "-", "_")) + "_WEBHOOK"
			targets = append(targets, map[string]any{"type": chat, "url": "env://" + env, "on": []string{"advice", "rollback", "conflict", "ship", "gate"}})
			changed = true
		}
	}
	if len(targets) > 0 {
		cfg["notify"] = targets
	}
	if _, ok := cfg["advise"]; !ok {
		cfg["advise"] = map[string]any{"auto": true, "interval": "24h"}
		changed = true
	}
	if !changed {
		return path, false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return path, false, err
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	return path, true, os.WriteFile(path, append(b, '\n'), 0o644)
}
