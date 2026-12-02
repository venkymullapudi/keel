//go:build !keel_lean

package hosts_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/hosts"
)

func TestParseRemote(t *testing.T) {
	cases := []struct{ in, provider, path, host string }{
		{"git@github.com:venky/keel.git", hosts.GitHub, "venky/keel", "github.com"},
		{"https://github.com/venky/keel", hosts.GitHub, "venky/keel", "github.com"},
		{"ssh://git@github.acme.com:22/team/app.git", hosts.GitHub, "team/app", "github.acme.com"},
		{"https://gitlab.com/group/sub/app.git", hosts.GitLab, "group/sub/app", "gitlab.com"},
		{"git@bitbucket.org:ws/app.git", hosts.Bitbucket, "ws/app", "bitbucket.org"},
		{"https://acme@dev.azure.com/acme/Shop/_git/web", hosts.Azure, "acme/Shop/web", "dev.azure.com"},
		{"git@ssh.dev.azure.com:v3/acme/Shop/web", hosts.Azure, "acme/Shop/web", "ssh.dev.azure.com"},
		{"https://acme.visualstudio.com/Shop/_git/web", hosts.Azure, "acme/Shop/web", "acme.visualstudio.com"},
		{"https://codeberg.org/me/app.git", hosts.Gitea, "me/app", "codeberg.org"},
		{"https://git.internal.example/me/app.git", "", "me/app", "git.internal.example"},
	}
	for _, c := range cases {
		r, err := hosts.ParseRemote(c.in)
		if err != nil {
			t.Errorf("%s: %v", c.in, err)
			continue
		}
		if r.Provider != c.provider || r.Path != c.path || r.Host != c.host {
			t.Errorf("%s: got %+v", c.in, r)
		}
	}
	if _, err := hosts.ParseRemote("not a url"); err == nil {
		t.Error("want error")
	}
}

type captured struct {
	method, path, auth, private string
	body                        map[string]any
}

func server(t *testing.T, status int, reply string, got *captured) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method, got.path = r.Method, r.URL.RequestURI()
		got.auth, got.private = r.Header.Get("Authorization"), r.Header.Get("PRIVATE-TOKEN")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got.body)
		w.WriteHeader(status)
		w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCreatePRAllProviders(t *testing.T) {
	pr := hosts.PR{Title: "Add SSO", Body: "why", Head: "venky/sso", Base: "main", Draft: true}
	cases := []struct {
		provider, remote, reply, wantURL, wantPath, wantAuth string
		check                                                func(t *testing.T, c captured)
	}{
		{hosts.GitHub, "git@github.com:acme/shop.git", `{"html_url":"https://github.com/acme/shop/pull/7"}`,
			"https://github.com/acme/shop/pull/7", "/repos/acme/shop/pulls", "Bearer tok",
			func(t *testing.T, c captured) {
				if c.body["head"] != "venky/sso" || c.body["draft"] != true {
					t.Errorf("body %v", c.body)
				}
			}},
		{hosts.GitLab, "https://gitlab.com/acme/platform/shop.git", `{"web_url":"https://gitlab.com/acme/platform/shop/-/merge_requests/3"}`,
			"https://gitlab.com/acme/platform/shop/-/merge_requests/3", "/projects/acme%2Fplatform%2Fshop/merge_requests", "",
			func(t *testing.T, c captured) {
				if c.private != "tok" || c.body["title"] != "Draft: Add SSO" || c.body["source_branch"] != "venky/sso" {
					t.Errorf("gitlab %+v", c)
				}
			}},
		{hosts.Bitbucket, "git@bitbucket.org:acme/shop.git", `{"links":{"html":{"href":"https://bitbucket.org/acme/shop/pull-requests/9"}}}`,
			"https://bitbucket.org/acme/shop/pull-requests/9", "/repositories/acme/shop/pullrequests", "Bearer tok", nil},
		{hosts.Azure, "https://dev.azure.com/acme/Shop%20App/_git/web", `{"pullRequestId":42}`,
			"https://dev.azure.com/acme/Shop%20App/_git/web/pullrequest/42", "/acme/Shop%20App/_apis/git/repositories/web/pullrequests?api-version=7.1",
			"Basic " + base64.StdEncoding.EncodeToString([]byte(":tok")),
			func(t *testing.T, c captured) {
				if c.body["sourceRefName"] != "refs/heads/venky/sso" || c.body["isDraft"] != true {
					t.Errorf("azure body %v", c.body)
				}
			}},
		{hosts.Gitea, "https://codeberg.org/acme/shop.git", `{"html_url":"https://codeberg.org/acme/shop/pulls/5"}`,
			"https://codeberg.org/acme/shop/pulls/5", "/repos/acme/shop/pulls", "token tok",
			func(t *testing.T, c captured) {
				if c.body["title"] != "WIP: Add SSO" {
					t.Errorf("gitea title %v", c.body["title"])
				}
			}},
	}
	for _, c := range cases {
		t.Run(c.provider, func(t *testing.T) {
			var got captured
			srv := server(t, 201, c.reply, &got)
			remote, err := hosts.ParseRemote(c.remote)
			if err != nil {
				t.Fatal(err)
			}
			cl, err := hosts.New(remote, "", srv.URL, "tok")
			if err != nil {
				t.Fatal(err)
			}
			u, err := cl.CreatePR(context.Background(), pr)
			if err != nil {
				t.Fatal(err)
			}
			if u != c.wantURL {
				t.Errorf("url %q", u)
			}
			if got.method != "POST" || got.path != c.wantPath {
				t.Errorf("request %s %s", got.method, got.path)
			}
			if c.wantAuth != "" && got.auth != c.wantAuth {
				t.Errorf("auth %q", got.auth)
			}
			if c.check != nil {
				c.check(t, got)
			}
		})
	}
}

func TestCreatePRErrors(t *testing.T) {
	var got captured
	srv := server(t, 422, `{"message":"Validation Failed","errors":[{"message":"A pull request already exists for acme:venky/sso."}]}`, &got)
	remote, _ := hosts.ParseRemote("git@github.com:acme/shop.git")
	cl, _ := hosts.New(remote, "", srv.URL, "tok")
	_, err := cl.CreatePR(context.Background(), hosts.PR{Title: "x", Head: "a", Base: "b"})
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v", err)
	}
	cl.Token = ""
	if _, err := cl.CreatePR(context.Background(), hosts.PR{}); err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("err = %v", err)
	}
	unknown, _ := hosts.ParseRemote("https://git.internal.example/me/app.git")
	if _, err := hosts.New(unknown, "", "", "t"); err == nil || !strings.Contains(err.Error(), "host.provider") {
		t.Fatalf("err = %v", err)
	}
	if c, err := hosts.New(unknown, hosts.GitLab, "", "t"); err != nil || c.API != "https://git.internal.example/api/v4" {
		t.Fatalf("self-hosted gitlab: %+v %v", c, err)
	}
}

func TestBitbucketAppPassword(t *testing.T) {
	var got captured
	srv := server(t, 201, `{"links":{"html":{"href":"u"}}}`, &got)
	remote, _ := hosts.ParseRemote("git@bitbucket.org:acme/shop.git")
	cl, _ := hosts.New(remote, "", srv.URL, "venky:app-pass")
	if _, err := cl.CreatePR(context.Background(), hosts.PR{Title: "x", Head: "a", Base: "b"}); err != nil {
		t.Fatal(err)
	}
	if got.auth != "Basic "+base64.StdEncoding.EncodeToString([]byte("venky:app-pass")) {
		t.Fatalf("auth %q", got.auth)
	}
}
