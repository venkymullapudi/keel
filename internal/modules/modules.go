// Package modules records which optional integrations were compiled into this
// binary. A default build includes everything; a build with the keel_lean tag
// includes only the modules whose own tags are set, e.g.
//
//	go build -tags keel_lean,keel_github,keel_slack,keel_ai ./cmd/keel
//
// Integration files register themselves from init functions guarded by
// "//go:build !keel_lean || keel_<id>".
package modules

import (
	"sort"
	"strings"
	"sync"
)

// Module describes one optional integration.
type Module struct {
	ID    string // e.g. "github", "ci-gitlab", "istio"
	Group string // host | ci | deploy | check | secrets | chat | ai
	Name  string // human name
	Note  string // what it adds
}

// Tag returns the build tag that compiles the module in.
func (m Module) Tag() string { return "keel_" + strings.ReplaceAll(m.ID, "-", "_") }

// Catalog lists every optional module, in questionnaire order.
var Catalog = []Module{
	{"github", "host", "GitHub / GitHub Enterprise", "keel pr --open"},
	{"gitlab", "host", "GitLab", "keel pr --open (merge requests)"},
	{"bitbucket", "host", "Bitbucket Cloud", "keel pr --open"},
	{"azure-devops", "host", "Azure DevOps Repos", "keel pr --open"},
	{"gitea", "host", "Gitea / Forgejo / Codeberg", "keel pr --open"},

	{"ci-github", "ci", "GitHub Actions", "config template + PR base detection"},
	{"ci-gitlab", "ci", "GitLab CI", "config template + MR base detection"},
	{"ci-circleci", "ci", "CircleCI", "config template"},
	{"ci-jenkins", "ci", "Jenkins", "Jenkinsfile stage + PR base detection"},
	{"ci-buildkite", "ci", "Buildkite", "pipeline template + PR base detection"},
	{"ci-azure", "ci", "Azure Pipelines", "pipeline template + PR base detection"},
	{"ci-bitbucket", "ci", "Bitbucket Pipelines", "pipeline template + PR base detection"},
	{"ci-drone", "ci", "Drone / Woodpecker", "pipeline template + PR base detection"},

	{"istio", "deploy", "Istio", "traffic shifting via VirtualService weights"},
	{"argo-rollouts", "deploy", "Argo Rollouts", "promote / abort per stage"},
	{"cloudrun", "deploy", "Google Cloud Run", "revision traffic split"},
	{"lambda", "deploy", "AWS Lambda", "alias weighted routing"},
	{"launchdarkly", "deploy", "LaunchDarkly", "flag percentage rollout"},
	{"unleash", "deploy", "Unleash", "gradual-rollout strategy"},

	{"prometheus", "check", "Prometheus", "health check on a PromQL query"},

	{"vault", "secrets", "HashiCorp Vault", "vault:// references"},
	{"1password", "secrets", "1Password", "op:// references"},
	{"aws-secrets", "secrets", "AWS Secrets Manager + SSM", "aws-sm:// and aws-ssm:// references"},
	{"gcp-secrets", "secrets", "Google Secret Manager", "gcp-sm:// references"},
	{"azure-keyvault", "secrets", "Azure Key Vault", "azure-kv:// references"},
	{"doppler", "secrets", "Doppler", "doppler:// references"},
	{"bitwarden", "secrets", "Bitwarden Secrets Manager", "bws:// references"},
	{"k8s-secrets", "secrets", "Kubernetes Secrets", "k8s:// references"},

	{"slack", "chat", "Slack", "notifications via incoming webhook"},
	{"teams", "chat", "Microsoft Teams", "notifications via workflow webhook"},
	{"discord", "chat", "Discord", "notifications via webhook"},
	{"google-chat", "chat", "Google Chat", "notifications via webhook"},
	{"mattermost", "chat", "Mattermost", "notifications via incoming webhook"},

	{"ai", "ai", "Claude (AI)", "AI release/architecture advice and rollback explanations (+~14 MB)"},
}

// Groups in questionnaire order with their questions.
var Groups = []struct{ ID, Question string }{
	{"host", "Where is your code hosted?"},
	{"ci", "Which CI systems run your builds?"},
	{"deploy", "How do you roll out releases?"},
	{"check", "Which health signals should gate a rollout?"},
	{"secrets", "Where do you keep secrets?"},
	{"chat", "Where should Keel post advice, rollouts and conflicts?"},
	{"ai", "Use AI for advice and rollback explanations?"},
}

// Always lists what every build has (not optional).
var Always = []string{
	"intent, radar, test selection, risk & staged rollout plans, rule-based advice, PR text, dashboard",
	"exec deploy driver, http/exec health checks, env:// and file:// secrets, generic JSON webhook",
}

var (
	mu      sync.Mutex
	present = map[string]bool{}
)

// Register marks a module as compiled in (called from init).
func Register(id string) {
	mu.Lock()
	present[id] = true
	mu.Unlock()
}

// Has reports whether a module is compiled in.
func Has(id string) bool {
	mu.Lock()
	defer mu.Unlock()
	return present[id]
}

// Present lists compiled-in module ids in catalog order.
func Present() []string {
	var out []string
	for _, m := range Catalog {
		if Has(m.ID) {
			out = append(out, m.ID)
		}
	}
	return out
}

// Full reports whether every module is compiled in.
func Full() bool { return len(Present()) == len(Catalog) }

// ByID finds a catalog entry.
func ByID(id string) (Module, bool) {
	for _, m := range Catalog {
		if m.ID == id {
			return m, true
		}
	}
	return Module{}, false
}

// Tags returns the build tags for a set of module ids (lean build).
func Tags(ids []string) string {
	tags := []string{"keel_lean"}
	sorted := append([]string(nil), ids...)
	sort.Strings(sorted)
	for _, id := range sorted {
		if m, ok := ByID(id); ok {
			tags = append(tags, m.Tag())
		}
	}
	return strings.Join(tags, ",")
}

// CurrentTags returns the tags that reproduce this binary ("" = full build).
func CurrentTags() string {
	if Full() {
		return ""
	}
	return Tags(Present())
}

// Missing returns a helpful error message for a module that isn't compiled in.
func Missing(id string) string {
	m, ok := ByID(id)
	name := id
	if ok {
		name = m.Name
	}
	return name + " support isn't in this keel build — rerun `keel setup` and pick it (or build with -tags " + Tags(append(Present(), id)) + ")"
}
