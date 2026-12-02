//go:build !keel_lean || keel_ci_azure

package ci

func init() {
	register(&Provider{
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
	})
}
