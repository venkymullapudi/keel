//go:build !keel_lean

package ci_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/ci"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestBaseBranchPerProvider(t *testing.T) {
	cases := []struct {
		env  map[string]string
		id   string
		base string
	}{
		{map[string]string{"GITHUB_ACTIONS": "true", "GITHUB_BASE_REF": "main"}, "github", "main"},
		{map[string]string{"GITLAB_CI": "true", "CI_MERGE_REQUEST_TARGET_BRANCH_NAME": "develop", "CI_DEFAULT_BRANCH": "main"}, "gitlab", "develop"},
		{map[string]string{"GITLAB_CI": "true", "CI_DEFAULT_BRANCH": "main"}, "gitlab", "main"},
		{map[string]string{"JENKINS_URL": "x", "CHANGE_TARGET": "release"}, "jenkins", "release"},
		{map[string]string{"BUILDKITE": "true", "BUILDKITE_PULL_REQUEST_BASE_BRANCH": "main"}, "buildkite", "main"},
		{map[string]string{"TF_BUILD": "True", "SYSTEM_PULLREQUEST_TARGETBRANCH": "refs/heads/main"}, "azure", "main"},
		{map[string]string{"BITBUCKET_BUILD_NUMBER": "7", "BITBUCKET_PR_DESTINATION_BRANCH": "master"}, "bitbucket", "master"},
		{map[string]string{"DRONE": "true", "DRONE_TARGET_BRANCH": "main"}, "drone", "main"},
		{map[string]string{"CI_SYSTEM_NAME": "woodpecker", "CI_COMMIT_TARGET_BRANCH": "main"}, "drone", "main"},
		{map[string]string{"CIRCLECI": "true"}, "circleci", ""},
		{map[string]string{"CIRCLECI": "true", "KEEL_BASE": "trunk"}, "circleci", "trunk"},
	}
	for _, c := range cases {
		p := ci.Current(env(c.env))
		if p == nil || p.ID != c.id {
			t.Errorf("%v: provider %v, want %s", c.env, p, c.id)
			continue
		}
		if got := ci.BaseBranch(env(c.env)); got != c.base {
			t.Errorf("%s: base %q, want %q", c.id, got, c.base)
		}
	}
	if ci.Current(env(nil)) != nil || ci.BaseBranch(env(nil)) != "" {
		t.Error("outside CI should detect nothing")
	}
}

func TestTemplatesRunKeel(t *testing.T) {
	for _, p := range ci.Providers {
		if p.Template == "" || p.File == "" || p.Name == "" {
			t.Errorf("%s incomplete", p.ID)
		}
		if !strings.Contains(p.Template, "test") || !strings.Contains(p.Template, "radar") {
			t.Errorf("%s template doesn't run keel test and radar", p.ID)
		}
		if strings.Contains(p.Template, "\t") && !strings.HasPrefix(p.ID, "jenkins") {
			t.Errorf("%s YAML template contains tabs", p.ID)
		}
	}
	if len(ci.IDs()) != 8 {
		t.Errorf("ids %v", ci.IDs())
	}
}

func TestDetectFiles(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".github/workflows"), 0o755)
	os.WriteFile(filepath.Join(dir, ".gitlab-ci.yml"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "Jenkinsfile"), nil, 0o644)
	var ids []string
	for _, p := range ci.Detect(dir) {
		ids = append(ids, p.ID)
	}
	if strings.Join(ids, ",") != "github,gitlab,jenkins" {
		t.Fatalf("detected %v", ids)
	}
}
