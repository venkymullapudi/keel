//go:build !keel_lean || keel_ci_gitlab

package ci

func init() {
	register(&Provider{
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
	})
}
