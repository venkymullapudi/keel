//go:build !keel_lean || keel_azure_devops

package hosts

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
)

func init() {
	register(Azure, func(c *Client, pr PR) (request, error) {
		p := strings.SplitN(c.Remote.Path, "/", 3)
		if len(p) != 3 {
			return request{}, fmt.Errorf("azure remote %q is not org/project/repo", c.Remote.Path)
		}
		return request{
			endpoint: fmt.Sprintf("%s/%s/%s/_apis/git/repositories/%s/pullrequests?api-version=7.1", c.API, p[0], url.PathEscape(p[1]), url.PathEscape(p[2])),
			body: map[string]any{"sourceRefName": "refs/heads/" + pr.Head, "targetRefName": "refs/heads/" + pr.Base,
				"title": pr.Title, "description": truncate(pr.Body, 4000), "isDraft": pr.Draft},
			headers: map[string]string{"Authorization": "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+c.Token))},
			pick: func(m map[string]any) string {
				id := fmt.Sprint(m["pullRequestId"])
				if id == "" || id == "<nil>" {
					return ""
				}
				return fmt.Sprintf("https://dev.azure.com/%s/%s/_git/%s/pullrequest/%s", p[0], url.PathEscape(p[1]), url.PathEscape(p[2]), id)
			},
		}, nil
	})
}
