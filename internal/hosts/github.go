//go:build !keel_lean || keel_github

package hosts

import "fmt"

func init() {
	register(GitHub, func(c *Client, pr PR) (request, error) {
		return request{
			endpoint: fmt.Sprintf("%s/repos/%s/pulls", c.API, c.Remote.Path),
			body:     map[string]any{"title": pr.Title, "body": pr.Body, "head": pr.Head, "base": pr.Base, "draft": pr.Draft},
			headers:  map[string]string{"Authorization": "Bearer " + c.Token},
			pick:     func(m map[string]any) string { return str(m["html_url"]) },
		}, nil
	})
}
