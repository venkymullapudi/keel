//go:build !keel_lean || keel_gitlab

package hosts

import (
	"fmt"
	"net/url"
)

func init() {
	register(GitLab, func(c *Client, pr PR) (request, error) {
		title := pr.Title
		if pr.Draft {
			title = "Draft: " + title
		}
		return request{
			endpoint: fmt.Sprintf("%s/projects/%s/merge_requests", c.API, url.PathEscape(c.Remote.Path)),
			body: map[string]any{"source_branch": pr.Head, "target_branch": pr.Base, "title": title,
				"description": pr.Body, "remove_source_branch": true},
			headers: map[string]string{"PRIVATE-TOKEN": c.Token},
			pick:    func(m map[string]any) string { return str(m["web_url"]) },
		}, nil
	})
}
