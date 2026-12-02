//go:build !keel_lean || keel_gitea

package hosts

import "fmt"

func init() {
	register(Gitea, func(c *Client, pr PR) (request, error) {
		title := pr.Title
		if pr.Draft {
			title = "WIP: " + title
		}
		return request{
			endpoint: fmt.Sprintf("%s/repos/%s/pulls", c.API, c.Remote.Path),
			body:     map[string]any{"title": title, "body": pr.Body, "head": pr.Head, "base": pr.Base},
			headers:  map[string]string{"Authorization": "token " + c.Token},
			pick:     func(m map[string]any) string { return str(m["html_url"]) },
		}, nil
	})
}
