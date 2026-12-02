//go:build !keel_lean || keel_ci_bitbucket

package ci

func init() {
	register(&Provider{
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
	})
}
