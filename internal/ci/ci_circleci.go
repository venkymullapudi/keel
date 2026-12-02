//go:build !keel_lean || keel_ci_circleci

package ci

func init() {
	register(&Provider{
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
	})
}
