// Package hosts opens pull/merge requests on git hosting services. The
// provider is detected from the remote URL; self-hosted instances are set in
// config (host.provider + host.api).
package hosts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/venkymullapudi/keel/internal/modules"
)

// Provider ids.
const (
	GitHub    = "github"
	GitLab    = "gitlab"
	Bitbucket = "bitbucket"
	Azure     = "azure"
	Gitea     = "gitea" // also Forgejo and Codeberg
)

// Providers lists the supported ids.
var Providers = []string{GitHub, GitLab, Bitbucket, Azure, Gitea}

// Remote is a parsed git remote.
type Remote struct {
	Host     string // e.g. github.com
	Path     string // owner/repo, group/sub/repo, org/project/repo
	Provider string // detected provider, "" if unknown
}

// Owner returns everything before the last path segment.
func (r Remote) Owner() string {
	i := strings.LastIndex(r.Path, "/")
	if i < 0 {
		return ""
	}
	return r.Path[:i]
}

// Name returns the last path segment.
func (r Remote) Name() string { return r.Path[strings.LastIndex(r.Path, "/")+1:] }

var scpLike = regexp.MustCompile(`^(?:[\w.-]+@)?([\w.-]+):(.+)$`)

// ParseRemote understands https, ssh:// and scp-style (git@host:path) URLs.
func ParseRemote(raw string) (Remote, error) {
	raw = strings.TrimSpace(raw)
	var host, p string
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
		host, p = u.Hostname(), u.Path
	} else if m := scpLike.FindStringSubmatch(raw); m != nil {
		host, p = m[1], m[2]
	} else {
		return Remote{}, fmt.Errorf("unrecognised remote %q", raw)
	}
	p = strings.TrimSuffix(strings.Trim(p, "/"), ".git")
	r := Remote{Host: strings.ToLower(host), Path: p}
	switch {
	case r.Host == "github.com" || strings.HasPrefix(r.Host, "github."):
		r.Provider = GitHub
	case r.Host == "gitlab.com" || strings.HasPrefix(r.Host, "gitlab."):
		r.Provider = GitLab
	case r.Host == "bitbucket.org":
		r.Provider = Bitbucket
	case r.Host == "dev.azure.com" || r.Host == "ssh.dev.azure.com" || strings.HasSuffix(r.Host, ".visualstudio.com"):
		r.Provider = Azure
		r.Path = azurePath(r.Host, p)
	case r.Host == "codeberg.org" || strings.HasPrefix(r.Host, "gitea.") || strings.HasPrefix(r.Host, "forgejo."):
		r.Provider = Gitea
	}
	if strings.Count(r.Path, "/") < 1 {
		return Remote{}, fmt.Errorf("remote %q has no owner/repo path", raw)
	}
	return r, nil
}

// azurePath normalises Azure DevOps remotes to org/project/repo.
func azurePath(host, p string) string {
	seg := strings.Split(p, "/")
	switch {
	case host == "ssh.dev.azure.com" && len(seg) >= 4 && seg[0] == "v3": // v3/org/project/repo
		return strings.Join(seg[1:4], "/")
	case strings.HasSuffix(host, ".visualstudio.com"): // org.visualstudio.com/project/_git/repo
		org := strings.TrimSuffix(host, ".visualstudio.com")
		if i := indexOf(seg, "_git"); i >= 1 && i+1 < len(seg) {
			return org + "/" + seg[i-1] + "/" + seg[i+1]
		}
	default: // dev.azure.com/org/project/_git/repo
		if i := indexOf(seg, "_git"); i >= 2 && i+1 < len(seg) {
			return seg[0] + "/" + seg[i-1] + "/" + seg[i+1]
		}
	}
	return p
}

func indexOf(v []string, s string) int {
	for i, x := range v {
		if x == s {
			return i
		}
	}
	return -1
}

// PR is a pull/merge request to open.
type PR struct {
	Title, Body, Head, Base string
	Draft                   bool
}

// Client opens PRs on one provider.
type Client struct {
	Provider string
	API      string // API base URL
	Token    string
	Remote   Remote
	HTTP     *http.Client
}

// DefaultTokenEnv lists env vars checked for each provider's token.
var DefaultTokenEnv = map[string][]string{
	GitHub:    {"GITHUB_TOKEN", "GH_TOKEN"},
	GitLab:    {"GITLAB_TOKEN", "CI_JOB_TOKEN"},
	Bitbucket: {"BITBUCKET_TOKEN"},
	Azure:     {"AZURE_DEVOPS_EXT_PAT", "SYSTEM_ACCESSTOKEN"},
	Gitea:     {"GITEA_TOKEN", "FORGEJO_TOKEN"},
}

// DefaultAPI returns the API base for a remote.
func DefaultAPI(provider string, r Remote) string {
	switch provider {
	case GitHub:
		if r.Host == "github.com" {
			return "https://api.github.com"
		}
		return "https://" + r.Host + "/api/v3" // GitHub Enterprise Server
	case GitLab:
		return "https://" + r.Host + "/api/v4"
	case Bitbucket:
		return "https://api.bitbucket.org/2.0"
	case Azure:
		return "https://dev.azure.com"
	case Gitea:
		return "https://" + r.Host + "/api/v1"
	}
	return ""
}

// New builds a client. provider/api may be empty to use detection/defaults.
func New(remote Remote, provider, api, token string) (*Client, error) {
	if provider == "" {
		provider = remote.Provider
	}
	if provider == "" {
		return nil, fmt.Errorf("can't tell which service hosts %s; set host.provider (%s) in .keel/config.json", remote.Host, strings.Join(Providers, ", "))
	}
	known := false
	for _, p := range Providers {
		known = known || p == provider
	}
	if !known {
		return nil, fmt.Errorf("unknown host provider %q (want one of %s)", provider, strings.Join(Providers, ", "))
	}
	if api == "" {
		api = DefaultAPI(provider, remote)
	}
	return &Client{Provider: provider, API: strings.TrimRight(api, "/"), Token: token, Remote: remote,
		HTTP: &http.Client{Timeout: 30 * time.Second}}, nil
}

// ErrNoToken is returned when no credential is configured.
var ErrNoToken = errors.New("no token")

// request is what a provider needs sent to open a PR.
type request struct {
	endpoint string
	body     any
	headers  map[string]string
	pick     func(map[string]any) string // extracts the web URL from the reply
}

type builder func(c *Client, pr PR) (request, error)

var builders = map[string]builder{}

// moduleOf maps provider ids to their build module.
var moduleOf = map[string]string{GitHub: "github", GitLab: "gitlab", Bitbucket: "bitbucket", Azure: "azure-devops", Gitea: "gitea"}

func register(provider string, b builder) {
	builders[provider] = b
	modules.Register(moduleOf[provider])
}

// Available reports whether a provider is compiled into this build.
func Available(provider string) bool { _, ok := builders[provider]; return ok }

// CreatePR opens a pull/merge request and returns its web URL.
func (c *Client) CreatePR(ctx context.Context, pr PR) (string, error) {
	b, ok := builders[c.Provider]
	if !ok {
		return "", errors.New(modules.Missing(moduleOf[c.Provider]))
	}
	if c.Token == "" {
		return "", fmt.Errorf("%w for %s: set host.token in .keel/config.json (a secret ref like op://… or vault://… works) or $%s",
			ErrNoToken, c.Provider, DefaultTokenEnv[c.Provider][0])
	}
	rq, err := b(c, pr)
	if err != nil {
		return "", err
	}
	raw, _ := json.Marshal(rq.body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rq.endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "keel")
	for k, v := range rq.headers {
		req.Header.Set(k, v)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 300 {
		return "", fmt.Errorf("%s: %s: %s", c.Provider, res.Status, apiMessage(body))
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return "", fmt.Errorf("%s: unexpected response", c.Provider)
	}
	u := rq.pick(m)
	if u == "" {
		return "", fmt.Errorf("%s: response had no URL", c.Provider)
	}
	return u, nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// apiMessage pulls a human message out of an error body.
func apiMessage(raw []byte) string {
	var m map[string]any
	if json.Unmarshal(raw, &m) == nil {
		for _, k := range []string{"message", "error_description", "error"} {
			switch v := m[k].(type) {
			case string:
				msg := v
				if errs, ok := m["errors"].([]any); ok && len(errs) > 0 {
					if e, ok := errs[0].(map[string]any); ok && str(e["message"]) != "" {
						msg += ": " + str(e["message"])
					}
				}
				return msg
			case map[string]any:
				if s := str(v["message"]); s != "" {
					return s
				}
			case []any:
				return fmt.Sprint(v...)
			}
		}
	}
	return truncate(strings.TrimSpace(string(raw)), 200)
}
