//go:build !keel_lean || keel_mattermost

package notify

func init() {
	Register("mattermost", "mattermost", func(e Event) any {
		return map[string]any{"username": "keel", "text": Clip(Markdown(e, func(s string) string { return "**" + s + "**" }, 10), 3900)}
	})
}
