package advise_test

import (
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/advise"
	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/testutil"
)

func titles(as []advise.Advice) string {
	var t []string
	for _, a := range as {
		t = append(t, a.Title)
	}
	return strings.Join(t, " | ")
}

func TestInfraAdvice(t *testing.T) {
	tr := testutil.New(t)
	tr.Write("Dockerfile", "FROM node:20\nCOPY . .\nRUN npm ci\nCMD [\"node\",\"server.js\"]\n")
	tr.Write(".github/workflows/ci.yml", "on: [push, pull_request]\njobs:\n  t:\n    steps:\n      - uses: actions/setup-node@v4\n      - run: npm test\n")
	tr.Write("k8s/deploy.yaml", "kind: Deployment\nspec:\n  replicas: 6\n")
	tr.Commit("init")
	r, _ := gitx.Open(tr.Dir)
	as, err := advise.Run(r, advise.Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := titles(as)
	for _, want := range []string{"multi-stage", "Slim base image", ".dockerignore", "affected tests", "Cache dependencies", "Cancel superseded", "resource requests", "Autoscale"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in: %s", want, got)
		}
	}
}

func TestGoodInfraIsQuiet(t *testing.T) {
	tr := testutil.New(t)
	tr.Write("Dockerfile", "FROM golang:1.22 AS build\nRUN go build\nFROM gcr.io/distroless/static:nonroot\nCOPY --from=build /app /app\n")
	tr.Write(".dockerignore", ".git\n")
	tr.Commit("init")
	r, _ := gitx.Open(tr.Dir)
	as, _ := advise.Run(r, advise.Options{})
	if len(as) != 0 {
		t.Fatalf("want no advice, got %s", titles(as))
	}
}

func TestHotspotsAndCoupling(t *testing.T) {
	tr := testutil.New(t)
	big := testutil.Lines(700)
	tr.Write("svc/orders.go", big)
	tr.Write("db/orders_repo.go", "package db\n")
	tr.Commit("init")
	for i := 0; i < 5; i++ {
		big = testutil.Replace(big, i+1, "edit")
		tr.Write("svc/orders.go", big)
		tr.Write("db/orders_repo.go", "package db\n// "+strings.Repeat("x", i+1)+"\n")
		tr.Commit("change")
	}
	r, _ := gitx.Open(tr.Dir)
	as, _ := advise.Run(r, advise.Options{})
	got := titles(as)
	if !strings.Contains(got, "Hotspot: split orders.go") || !strings.Contains(got, "Hidden coupling") {
		t.Fatalf("got %s", got)
	}
	if strings.Contains(got, "Large file: orders.go") {
		t.Fatalf("hotspot should not be double-reported: %s", got)
	}
}

func TestAffectedTestsAdviceForEveryCI(t *testing.T) {
	tr := testutil.New(t)
	tr.Write(".gitlab-ci.yml", "test:\n  script: [pytest]\n")
	tr.Write(".circleci/config.yml", "jobs:\n  t:\n    steps: [{run: npm test}]\n")
	tr.Write("Jenkinsfile", "sh 'mvn -B test'\n")
	tr.Write("bitbucket-pipelines.yml", "script: [keel test --ci]\n") // already uses keel
	tr.Commit("init")
	r, _ := gitx.Open(tr.Dir)
	as, _ := advise.Run(r, advise.Options{})
	var paths []string
	for _, a := range as {
		if a.Title == "Run only affected tests in CI" {
			paths = append(paths, a.Path)
		}
	}
	if strings.Join(paths, ",") != ".circleci/config.yml,.gitlab-ci.yml,Jenkinsfile" {
		t.Fatalf("got %v", paths)
	}
}
