//go:build !keel_lean || keel_teams

package notify

// Teams "Workflows" webhooks accept an Adaptive Card attachment.
func init() {
	Register("teams", "teams", func(e Event) any {
		color := map[string]string{Good: "Good", Warn: "Warning", Error: "Attention"}[e.Severity]
		if color == "" {
			color = "Accent"
		}
		body := []map[string]any{
			{"type": "TextBlock", "text": Icon(e.Severity) + " " + e.Title, "weight": "Bolder", "size": "Medium", "color": color, "wrap": true},
		}
		if w := Where(e); w != "" {
			body = append(body, map[string]any{"type": "TextBlock", "text": w, "isSubtle": true, "spacing": "None", "wrap": true})
		}
		if e.Text != "" {
			body = append(body, map[string]any{"type": "TextBlock", "text": Clip(e.Text, 1500), "wrap": true})
		}
		for i, it := range e.Items {
			if i == 10 {
				body = append(body, map[string]any{"type": "TextBlock", "text": "…and more", "isSubtle": true})
				break
			}
			title := "**" + it.Title + "**"
			if it.Tag != "" {
				title += " [" + it.Tag + "]"
			}
			if it.Path != "" {
				title += " `" + it.Path + "`"
			}
			body = append(body, map[string]any{"type": "TextBlock", "text": title, "wrap": true, "spacing": "Medium"})
			if it.Detail != "" {
				body = append(body, map[string]any{"type": "TextBlock", "text": Clip(it.Detail, 400), "wrap": true, "isSubtle": true, "spacing": "None"})
			}
		}
		return map[string]any{
			"type": "message",
			"attachments": []map[string]any{{
				"contentType": "application/vnd.microsoft.card.adaptive",
				"content": map[string]any{
					"$schema": "http://adaptivecards.io/schemas/adaptive-card.json",
					"type":    "AdaptiveCard", "version": "1.4", "body": body,
				},
			}},
		}
	})
}
