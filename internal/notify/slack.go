//go:build !keel_lean || keel_slack

package notify

func init() {
	Register("slack", "slack", func(e Event) any {
		text := Clip(Markdown(e, func(s string) string { return "*" + s + "*" }, 10), 2900)
		return map[string]any{
			"text": Icon(e.Severity) + " " + e.Title, // notification fallback
			"blocks": []map[string]any{
				{"type": "section", "text": map[string]string{"type": "mrkdwn", "text": text}},
				{"type": "context", "elements": []map[string]string{{"type": "mrkdwn", "text": "keel · " + e.Kind}}},
			},
		}
	})
}
