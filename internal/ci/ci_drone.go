//go:build !keel_lean || keel_ci_drone

package ci

func init() {
	register(&Provider{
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
	})
}
