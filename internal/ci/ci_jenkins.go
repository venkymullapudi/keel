//go:build !keel_lean || keel_ci_jenkins

package ci

func init() {
	register(&Provider{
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
	})
}
