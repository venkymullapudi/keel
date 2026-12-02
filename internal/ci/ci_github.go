//go:build !keel_lean || keel_ci_github

package ci

func init() {
	register(&Provider{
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
	})
}
