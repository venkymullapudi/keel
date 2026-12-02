// Package ci knows how Keel runs inside each CI system: how to detect it, how
// to find the branch a pull/merge request targets, and a config snippet that
// runs only affected tests and blocks conflicting work.
package ci

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Provider is one CI system.
type Provider struct {
	ID   string
	Name string
	// Env is set when running inside this CI (any one is enough).
	Env []string
	// BaseEnv holds the target branch of a PR/MR build, in order of preference.
	BaseEnv []string
	// File is where its config lives (relative to the repo root).
	File string
	// Template is a ready-to-use config running keel.
	Template string
}

const install = "go install github.com/venkymullapudi/keel/cmd/keel@latest"

// Providers lists every supported CI system.
var Providers = []*Provider{
	{
		ID: "github", Name: "GitHub Actions", Env: []string{"GITHUB_ACTIONS"}, BaseEnv: []string{"GITHUB_BASE_REF"},
		File: ".github/workflows/keel.yml",
		Template: `name: keel
on: [pull_request]
concurrency:
  group: keel-${{ github.ref }}
  cancel-in-progress: true
jobs:
  keel:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with: { fetch-depth: 0 }
      # set up your language toolchain here
      - uses: venkymullapudi/keel@main
        with: { command: radar }
      - uses: venkymullapudi/keel@main
        with: { command: test }
      - uses: venkymullapudi/keel@main
        with: { command: pr }
`,
	},
	{
		ID: "gitlab", Name: "GitLab CI", Env: []string{"GITLAB_CI"}, BaseEnv: []string{"CI_MERGE_REQUEST_TARGET_BRANCH_NAME", "CI_DEFAULT_BRANCH"},
		File: ".gitlab-ci.yml",
		Template: `keel:
  stage: test
  image: golang:1.22
  rules:
    - if: $CI_PIPELINE_SOURCE == "merge_request_event"
  variables:
    GIT_DEPTH: "0"
  script:
    - ` + install + `
    - git fetch origin "$CI_MERGE_REQUEST_TARGET_BRANCH_NAME"
    - keel radar --strict
    - keel test --ci
`,
	},
	{
		ID: "circleci", Name: "CircleCI", Env: []string{"CIRCLECI"}, BaseEnv: []string{"KEEL_BASE"},
		File: ".circleci/config.yml",
		Template: `version: 2.1
jobs:
  keel:
    docker:
      - image: cimg/go:1.22
    steps:
      - checkout
      - run: ` + install + `
      # CircleCI does not expose the PR target branch; keel falls back to origin/HEAD.
      # Set KEEL_BASE in project settings to override.
      - run: keel radar --strict
      - run: keel test --ci
workflows:
  keel:
    jobs: [keel]
`,
	},
	{
		ID: "jenkins", Name: "Jenkins", Env: []string{"JENKINS_URL"}, BaseEnv: []string{"CHANGE_TARGET", "ghprbTargetBranch", "gitlabTargetBranch"},
		File: "Jenkinsfile.keel",
		Template: `// Add this stage to your Jenkinsfile (multibranch pipelines set CHANGE_TARGET on PR builds).
stage('keel') {
  when { changeRequest() }
  steps {
    sh '` + install + `'
    sh 'git fetch --no-tags origin "+refs/heads/${CHANGE_TARGET}:refs/remotes/origin/${CHANGE_TARGET}"'
    sh '"$(go env GOPATH)/bin/keel" radar --strict'
    sh '"$(go env GOPATH)/bin/keel" test --ci'
  }
}
`,
	},
	{
		ID: "buildkite", Name: "Buildkite", Env: []string{"BUILDKITE"}, BaseEnv: []string{"BUILDKITE_PULL_REQUEST_BASE_BRANCH"},
		File: ".buildkite/pipeline.keel.yml",
		Template: `steps:
  - label: ":anchor: keel"
    if: build.pull_request.id != null
    commands:
      - ` + install + `
      - git fetch origin "$BUILDKITE_PULL_REQUEST_BASE_BRANCH"
      - keel radar --strict
      - keel test --ci
`,
	},
	{
		ID: "azure", Name: "Azure Pipelines", Env: []string{"TF_BUILD"}, BaseEnv: []string{"SYSTEM_PULLREQUEST_TARGETBRANCH"},
		File: "azure-pipelines.keel.yml",
		Template: `pr: [main]
pool: { vmImage: ubuntu-latest }
steps:
  - checkout: self
    fetchDepth: 0
  - script: ` + install + `
  - script: $(go env GOPATH)/bin/keel radar --strict
  - script: $(go env GOPATH)/bin/keel test --ci
`,
	},
	{
		ID: "bitbucket", Name: "Bitbucket Pipelines", Env: []string{"BITBUCKET_BUILD_NUMBER"}, BaseEnv: []string{"BITBUCKET_PR_DESTINATION_BRANCH"},
		File: "bitbucket-pipelines.yml",
		Template: `image: golang:1.22
clone:
  depth: full
pipelines:
  pull-requests:
    '**':
      - step:
          name: keel
          script:
            - ` + install + `
            - git fetch origin "$BITBUCKET_PR_DESTINATION_BRANCH"
            - keel radar --strict
            - keel test --ci
`,
	},
	{
		ID: "drone", Name: "Drone / Woodpecker", Env: []string{"DRONE", "CI_SYSTEM_NAME"}, BaseEnv: []string{"DRONE_TARGET_BRANCH", "CI_COMMIT_TARGET_BRANCH"},
		File: ".drone.keel.yml",
		Template: `kind: pipeline
type: docker
name: keel
trigger:
  event: [pull_request]
steps:
  - name: keel
    image: golang:1.22
    commands:
      - git fetch origin "$DRONE_TARGET_BRANCH"
      - ` + install + `
      - keel radar --strict
      - keel test --ci
`,
	},
}

// ByID finds a provider.
func ByID(id string) *Provider {
	for _, p := range Providers {
		if p.ID == id {
			return p
		}
	}
	return nil
}

// IDs lists provider ids.
func IDs() []string {
	var v []string
	for _, p := range Providers {
		v = append(v, p.ID)
	}
	sort.Strings(v)
	return v
}

// Current returns the CI system Keel is running in, or nil.
func Current(getenv func(string) string) *Provider {
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, p := range Providers {
		for _, e := range p.Env {
			if getenv(e) != "" {
				return p
			}
		}
	}
	return nil
}

// BaseBranch returns the PR/MR target branch from the CI environment.
// KEEL_BASE always wins.
func BaseBranch(getenv func(string) string) string {
	if getenv == nil {
		getenv = os.Getenv
	}
	if b := getenv("KEEL_BASE"); b != "" {
		return b
	}
	p := Current(getenv)
	if p == nil {
		return ""
	}
	for _, e := range p.BaseEnv {
		if b := getenv(e); b != "" {
			return strings.TrimPrefix(b, "refs/heads/") // Azure uses full refs
		}
	}
	return ""
}

// Detect returns providers whose config files exist in root.
func Detect(root string) []*Provider {
	files := map[string][]string{
		"github":    {".github/workflows"},
		"gitlab":    {".gitlab-ci.yml"},
		"circleci":  {".circleci/config.yml"},
		"jenkins":   {"Jenkinsfile"},
		"buildkite": {".buildkite"},
		"azure":     {"azure-pipelines.yml", ".azure-pipelines"},
		"bitbucket": {"bitbucket-pipelines.yml"},
		"drone":     {".drone.yml", ".woodpecker.yml", ".woodpecker"},
	}
	var out []*Provider
	for _, p := range Providers {
		for _, f := range files[p.ID] {
			if _, err := os.Stat(filepath.Join(root, f)); err == nil {
				out = append(out, p)
				break
			}
		}
	}
	return out
}
