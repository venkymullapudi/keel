//go:build !keel_lean || keel_ci_buildkite

package ci

func init() {
	register(&Provider{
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
	})
}
