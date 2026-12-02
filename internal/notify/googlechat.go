//go:build !keel_lean || keel_google_chat

package notify

func init() {
	Register("google-chat", "google-chat", func(e Event) any {
		return map[string]any{"text": Clip(Markdown(e, func(s string) string { return "*" + s + "*" }, 10), 4000)}
	})
}
