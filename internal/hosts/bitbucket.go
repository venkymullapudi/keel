//go:build !keel_lean || keel_bitbucket

package hosts

import (
	"encoding/base64"
	"fmt"
	"strings"
)

func init() {
	register(Bitbucket, func(c *Client, pr PR) (request, error) {
		auth := "Bearer " + c.Token
		if strings.Contains(c.Token, ":") { // username:app-password
			auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(c.Token))
		}
		return request{
			endpoint: fmt.Sprintf("%s/repositories/%s/pullrequests", c.API, c.Remote.Path),
			body: map[string]any{"title": pr.Title, "description": pr.Body, "draft": pr.Draft,
				"source":      map[string]any{"branch": map[string]string{"name": pr.Head}},
				"destination": map[string]any{"branch": map[string]string{"name": pr.Base}}},
			headers: map[string]string{"Authorization": auth},
			pick: func(m map[string]any) string {
				links, _ := m["links"].(map[string]any)
				html, _ := links["html"].(map[string]any)
				return str(html["href"])
			},
		}, nil
	})
}
