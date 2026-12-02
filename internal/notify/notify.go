// Package notify posts Keel events (new advice, rollouts, rollbacks,
// conflicts) to chat tools. Each chat provider is an optional module; a
// generic JSON webhook is always available.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/venkymullapudi/keel/internal/modules"
	"github.com/venkymullapudi/keel/internal/secrets"
)

// Event kinds.
const (
	Advice   = "advice"   // new suggestions
	Ship     = "ship"     // rollout started / finished
	Rollback = "rollback" // rollout failed and was rolled back
	Conflict = "conflict" // radar found conflicting in-flight work
	Gate     = "gate"     // rollout waiting for approval
)

// Kinds lists every event kind.
var Kinds = []string{Advice, Ship, Rollback, Conflict, Gate}

// Severity levels.
const (
	Info  = "info"
	Good  = "good"
	Warn  = "warn"
	Error = "error"
)

// Item is one line of detail in an event.
type Item struct {
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
	Path   string `json:"path,omitempty"`
	Tag    string `json:"tag,omitempty"` // e.g. "AI", "cost", "conflict"
}

// Event is something worth telling the team.
type Event struct {
	Kind     string    `json:"kind"`
	Severity string    `json:"severity"`
	Title    string    `json:"title"`
	Text     string    `json:"text,omitempty"`
	Repo     string    `json:"repo,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	Items    []Item    `json:"items,omitempty"`
	Time     time.Time `json:"time"`
}

// Target is one destination from config:
//
//	{"type": "slack", "url": "vault://secret/data/slack#webhook", "on": ["rollback", "conflict"]}
type Target struct {
	Type string   `json:"type"`
	URL  string   `json:"url"`          // literal or secret ref
	On   []string `json:"on,omitempty"` // event kinds; empty = all
}

// Wants reports whether the target subscribes to kind.
func (t Target) Wants(kind string) bool {
	if len(t.On) == 0 {
		return true
	}
	for _, k := range t.On {
		if k == kind || k == "all" {
			return true
		}
	}
	return false
}

// Formatter turns an event into a provider payload.
type Formatter func(Event) any

var (
	mu         sync.Mutex
	formatters = map[string]Formatter{"webhook": func(e Event) any { return e }}
)

// Register adds a chat provider (called from module init).
func Register(typ, module string, f Formatter) {
	mu.Lock()
	formatters[typ] = f
	mu.Unlock()
	modules.Register(module)
}

// Types lists available target types.
func Types() []string {
	mu.Lock()
	defer mu.Unlock()
	var t []string
	for k := range formatters {
		t = append(t, k)
	}
	sort.Strings(t)
	return t
}

var moduleFor = map[string]string{"slack": "slack", "teams": "teams", "discord": "discord", "google-chat": "google-chat", "mattermost": "mattermost"}

// Validate checks a target's type is compiled in.
func Validate(t Target) error {
	mu.Lock()
	_, ok := formatters[t.Type]
	mu.Unlock()
	if ok {
		return nil
	}
	if m, known := moduleFor[t.Type]; known {
		return fmt.Errorf("notify %q: %s", t.Type, modules.Missing(m))
	}
	return fmt.Errorf("unknown notify type %q (available: %s)", t.Type, strings.Join(Types(), ", "))
}

// HTTP is the client used to post (tests swap it).
var HTTP = &http.Client{Timeout: 15 * time.Second}

// Send posts ev to every target that wants it. It never fails the caller:
// delivery problems are returned for logging, with secrets redacted.
func Send(ctx context.Context, targets []Target, res *secrets.Resolver, ev Event) []error {
	if ev.Time.IsZero() {
		ev.Time = time.Now().UTC().Truncate(time.Second)
	}
	if ev.Severity == "" {
		ev.Severity = Info
	}
	var errs []error
	for _, t := range targets {
		if !t.Wants(ev.Kind) {
			continue
		}
		if err := Validate(t); err != nil {
			errs = append(errs, err)
			continue
		}
		u, err := res.Resolve(ctx, t.URL)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", t.Type, err))
			continue
		}
		mu.Lock()
		f := formatters[t.Type]
		mu.Unlock()
		if err := post(ctx, u, f(ev)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %s", t.Type, res.Redact(err.Error())))
		}
	}
	return errs
}

func post(ctx context.Context, u string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("bad webhook URL")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "keel")
	res, err := HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("post failed: %s", strings.ReplaceAll(err.Error(), u, "<webhook>"))
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("webhook returned %s: %s", res.Status, strings.TrimSpace(string(raw)))
	}
	return nil
}

// ---- shared text helpers used by provider formatters -------------------------

// Icon is a plain-text marker per severity.
func Icon(sev string) string {
	switch sev {
	case Good:
		return "✅"
	case Warn:
		return "⚠️"
	case Error:
		return "🔴"
	}
	return "🔵"
}

// Where describes the repo/branch.
func Where(e Event) string {
	switch {
	case e.Repo != "" && e.Branch != "":
		return e.Repo + " · " + e.Branch
	case e.Repo != "":
		return e.Repo
	}
	return e.Branch
}

// Markdown renders an event as simple markdown (bold with **).
func Markdown(e Event, bold func(string) string, max int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", Icon(e.Severity), bold(e.Title))
	if w := Where(e); w != "" {
		fmt.Fprintf(&b, "  _%s_", w)
	}
	if e.Text != "" {
		fmt.Fprintf(&b, "\n%s", e.Text)
	}
	for i, it := range e.Items {
		if i == max {
			fmt.Fprintf(&b, "\n…and %d more", len(e.Items)-max)
			break
		}
		line := "\n• " + bold(it.Title)
		if it.Tag != "" {
			line += " [" + it.Tag + "]"
		}
		if it.Path != "" {
			line += " `" + it.Path + "`"
		}
		if it.Detail != "" {
			line += " — " + Clip(it.Detail, 300)
		}
		b.WriteString(line)
	}
	return b.String()
}

// Clip shortens s to n runes.
func Clip(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}
