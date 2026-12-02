//go:build !keel_lean || keel_discord

package notify

import "strings"

func init() {
	Register("discord", "discord", func(e Event) any {
		color := map[string]int{Good: 0x16a34a, Warn: 0xd97706, Error: 0xdc2626}[e.Severity]
		if color == 0 {
			color = 0x2563eb
		}
		body := Markdown(e, func(s string) string { return "**" + s + "**" }, 10)
		// the first line becomes the embed title
		desc := ""
		if i := strings.Index(body, "\n"); i >= 0 {
			desc = body[i+1:]
		}
		return map[string]any{
			"username": "keel",
			"embeds": []map[string]any{{
				"title":       Clip(Icon(e.Severity)+" "+e.Title, 250),
				"description": Clip(desc, 4000),
				"color":       color,
				"footer":      map[string]string{"text": strings.TrimSpace("keel · " + e.Kind + " · " + Where(e))},
			}},
		}
	})
}
