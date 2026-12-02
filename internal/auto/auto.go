// Package auto makes Keel's advice and alerts arrive without anyone asking:
// it runs rule-based (and, when enabled, AI) advice on a throttle, remembers
// what it has already reported so each finding is announced once, watches for
// new conflicts, and keeps a rollout history the AI can learn from.
package auto

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/venkymullapudi/keel/internal/advise"
	"github.com/venkymullapudi/keel/internal/ai"
	"github.com/venkymullapudi/keel/internal/core"
	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/notify"
	"github.com/venkymullapudi/keel/internal/radar"
)

// DefaultInterval is the minimum time between automatic advice runs.
const DefaultInterval = 24 * time.Hour

// State is what auto remembers between runs (.git/keel/auto.json).
type State struct {
	LastAdvise time.Time            `json:"last_advise"`
	LastHead   string               `json:"last_head"`
	Seen       map[string]time.Time `json:"seen"`      // advice fingerprints already announced
	Conflicts  map[string]time.Time `json:"conflicts"` // conflicts already announced
}

// Cache is the latest advice (.git/keel/advice.json), read by status and the dashboard.
type Cache struct {
	At      time.Time       `json:"at"`
	Head    string          `json:"head"`
	Model   string          `json:"model,omitempty"`
	AIError string          `json:"ai_error,omitempty"`
	Advice  []advise.Advice `json:"advice"`
}

// Runner does the work for one workspace.
type Runner struct {
	W   *core.Workspace
	Now func() time.Time
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Runner) dir() string { return filepath.Join(r.W.Repo.GitDir(), "keel") }

func readJSON(p string, v any) error {
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(p string, v any) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// LoadState reads state (empty when missing).
func (r *Runner) LoadState() *State {
	s := &State{}
	_ = readJSON(filepath.Join(r.dir(), "auto.json"), s)
	if s.Seen == nil {
		s.Seen = map[string]time.Time{}
	}
	if s.Conflicts == nil {
		s.Conflicts = map[string]time.Time{}
	}
	return s
}

// SaveState writes state.
func (r *Runner) SaveState(s *State) error { return writeJSON(filepath.Join(r.dir(), "auto.json"), s) }

// LoadCache reads the last advice (nil when none).
func LoadCache(w *core.Workspace) *Cache {
	var c Cache
	if readJSON(filepath.Join(w.Repo.GitDir(), "keel", "advice.json"), &c) != nil {
		return nil
	}
	return &c
}

// Enabled reports whether automatic runs are on (default yes).
func Enabled(w *core.Workspace) bool {
	if os.Getenv("KEEL_NO_AUTO") != "" {
		return false
	}
	return w.Config.Advise.Auto == nil || *w.Config.Advise.Auto
}

// Interval parses advise.interval.
func Interval(w *core.Workspace) time.Duration {
	if d, err := time.ParseDuration(w.Config.Advise.Interval); err == nil && d > 0 {
		return d
	}
	return DefaultInterval
}

// Due reports whether automatic advice should run now: HEAD moved and the
// interval has passed.
func (r *Runner) Due(s *State) bool {
	head, _ := r.W.Repo.Run("rev-parse", "HEAD")
	if head == "" || head == s.LastHead {
		return false
	}
	return r.now().Sub(s.LastAdvise) >= Interval(r.W)
}

// Assistant returns the configured AI assistant, or nil with the reason.
func Assistant(ctx context.Context, w *core.Workspace) (ai.Assistant, error) {
	if !w.Config.AI.Enabled {
		return nil, ai.ErrDisabled
	}
	key := ""
	if ref := w.Config.AI.APIKey; ref != "" {
		var err error
		if key, err = w.Secrets.Resolve(ctx, ref); err != nil {
			return nil, fmt.Errorf("ai.api_key: %w", err)
		}
	}
	return ai.New(w.Config.AI, key)
}

// Result of one advice run.
type Result struct {
	Advice  []advise.Advice
	Model   string // AI model used, "" if none
	AIError error  // AI was enabled but failed (rules still ran)
}

// Advise runs rule-based advice plus AI advice when enabled, and caches it.
func (r *Runner) Advise(ctx context.Context) (*Result, error) {
	rules, err := advise.Run(r.W.Repo, advise.Options{})
	if err != nil {
		return nil, err
	}
	res := &Result{Advice: rules}
	if asst, err := Assistant(ctx, r.W); err == nil {
		res.Model = asst.Model()
		snap := Snapshot(r.W, rules, asst.IncludeSource())
		if sugg, err := asst.Advise(ctx, snap); err != nil {
			res.AIError = err
		} else {
			res.Advice = Merge(rules, sugg)
		}
	} else if !errors.Is(err, ai.ErrDisabled) {
		res.AIError = err
	}
	head, _ := r.W.Repo.Run("rev-parse", "HEAD")
	c := Cache{At: r.now().UTC().Truncate(time.Second), Head: head, Model: res.Model, Advice: res.Advice}
	if res.AIError != nil {
		c.AIError = res.AIError.Error()
	}
	_ = writeJSON(filepath.Join(r.dir(), "advice.json"), c)
	return res, nil
}

var impactWeight = map[string]int{"high": 58, "medium": 42, "low": 26}

// Merge adds AI suggestions to rule findings, skipping near-duplicates.
func Merge(rules []advise.Advice, sugg []ai.Suggestion) []advise.Advice {
	out := append([]advise.Advice(nil), rules...)
	seen := map[string]bool{}
	for _, a := range rules {
		seen[a.Fingerprint()] = true
		seen[strings.ToLower(a.Title)] = true
	}
	for _, s := range sugg {
		a := advise.Advice{Kind: s.Kind, Title: strings.TrimSpace(s.Title), Detail: strings.TrimSpace(s.Detail),
			Path: strings.TrimSpace(s.Path), Weight: impactWeight[s.Impact], Source: "ai"}
		if a.Weight == 0 {
			a.Weight = 30
		}
		if seen[a.Fingerprint()] || seen[strings.ToLower(a.Title)] {
			continue
		}
		seen[a.Fingerprint()] = true
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Weight > out[j].Weight })
	return out
}

// NotifyNew announces advice not announced before. It returns how many were new.
func (r *Runner) NotifyNew(ctx context.Context, s *State, adv []advise.Advice) (int, []error) {
	var fresh []advise.Advice
	for _, a := range adv {
		if _, ok := s.Seen[a.Fingerprint()]; !ok {
			fresh = append(fresh, a)
		}
	}
	if len(fresh) == 0 {
		return 0, nil
	}
	var items []notify.Item
	for _, a := range fresh {
		tag := a.Kind
		if a.Source == "ai" {
			tag = "AI · " + a.Kind
		}
		items = append(items, notify.Item{Title: a.Title, Detail: a.Detail, Path: a.Path, Tag: tag})
	}
	ev := notify.Event{Kind: notify.Advice, Severity: notify.Info, Repo: r.repoName(), Branch: r.W.Repo.Branch(),
		Title: fmt.Sprintf("%d new suggestion%s for %s", len(fresh), plural(len(fresh)), r.repoName()), Items: items}
	errs := notify.Send(ctx, r.W.Config.Notify, r.W.Secrets, ev)
	now := r.now().UTC()
	for _, a := range fresh {
		s.Seen[a.Fingerprint()] = now
	}
	return len(fresh), errs
}

// NotifyConflicts announces conflicts with in-flight work not announced before.
func (r *Runner) NotifyConflicts(ctx context.Context, s *State) (int, []error) {
	rep, err := radar.Scan(r.W.Repo, r.W.Store, r.W.Base(""))
	if err != nil {
		return 0, []error{err}
	}
	var items []notify.Item
	now := r.now().UTC()
	for _, c := range rep.Collisions {
		if c.Level != radar.Conflict {
			continue
		}
		key := c.Path + "|" + c.Ref
		if _, ok := s.Conflicts[key]; ok {
			continue
		}
		s.Conflicts[key] = now
		who := c.Author
		if c.Agent != "" && c.Agent != "human" {
			who += " via " + c.Agent
		}
		detail := who + " on " + c.Ref
		if c.Intent != "" {
			detail += " — “" + c.Intent + "”"
		}
		items = append(items, notify.Item{Title: c.Path, Detail: detail, Tag: "conflict"})
	}
	if len(items) == 0 {
		return 0, nil
	}
	ev := notify.Event{Kind: notify.Conflict, Severity: notify.Warn, Repo: r.repoName(), Branch: r.W.Repo.Branch(),
		Title: fmt.Sprintf("%s conflicts with %d in-flight change%s", r.W.Repo.Branch(), len(items), plural(len(items))), Items: items}
	return len(items), notify.Send(ctx, r.W.Config.Notify, r.W.Secrets, ev)
}

// Run is the background job started after commits: conflicts every time,
// advice when due.
func (r *Runner) Run(ctx context.Context, force bool) (string, error) {
	s := r.LoadState()
	var log []string
	if len(r.W.Config.Notify) > 0 {
		if n, errs := r.NotifyConflicts(ctx, s); n > 0 || len(errs) > 0 {
			log = append(log, fmt.Sprintf("conflicts: %d new, %d delivery errors %v", n, len(errs), errs))
		}
	}
	if force || r.Due(s) {
		res, err := r.Advise(ctx)
		if err != nil {
			return strings.Join(log, "\n"), err
		}
		head, _ := r.W.Repo.Run("rev-parse", "HEAD")
		s.LastAdvise, s.LastHead = r.now().UTC(), head
		line := fmt.Sprintf("advice: %d items", len(res.Advice))
		if res.Model != "" {
			line += " (with " + res.Model + ")"
		}
		if res.AIError != nil {
			line += "; AI failed: " + res.AIError.Error()
		}
		if len(r.W.Config.Notify) > 0 {
			n, errs := r.NotifyNew(ctx, s, res.Advice)
			line += fmt.Sprintf("; %d announced", n)
			for _, e := range errs {
				line += "; " + e.Error()
			}
		}
		log = append(log, line)
	}
	return strings.Join(log, "\n"), r.SaveState(s)
}

func (r *Runner) repoName() string {
	remote := r.W.Config.Host.Remote
	if remote == "" {
		remote = "origin"
	}
	if u, err := r.W.Repo.Run("remote", "get-url", remote); err == nil {
		u = strings.TrimSuffix(strings.TrimSpace(u), ".git")
		parts := strings.FieldsFunc(u, func(c rune) bool { return c == '/' || c == ':' })
		if len(parts) >= 2 {
			return parts[len(parts)-2] + "/" + parts[len(parts)-1]
		}
	}
	return filepath.Base(r.W.Repo.Dir)
}

// RepoName returns owner/repo (or the directory name).
func RepoName(w *core.Workspace) string { return (&Runner{W: w}).repoName() }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ---- rollout history ---------------------------------------------------------

// ShipRecord is one rollout attempt (.git/keel/ships.jsonl).
type ShipRecord struct {
	Time        time.Time `json:"time"`
	Branch      string    `json:"branch"`
	Head        string    `json:"head"`
	Intent      string    `json:"intent,omitempty"`
	Risk        int       `json:"risk"`
	Tier        string    `json:"tier"`
	Driver      string    `json:"driver"`
	Reached     int       `json:"reached"` // highest percent deployed
	Result      string    `json:"result"`  // done | rolled_back | stopped
	Error       string    `json:"error,omitempty"`
	Explanation string    `json:"explanation,omitempty"`
}

// AppendShip records a rollout attempt.
func AppendShip(w *core.Workspace, rec ShipRecord) error {
	p := filepath.Join(w.Repo.GitDir(), "keel", "ships.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	b, _ := json.Marshal(rec)
	_, err = f.Write(append(b, '\n'))
	return err
}

// RecentShips returns up to n rollouts, newest first.
func RecentShips(w *core.Workspace, n int) []ShipRecord {
	b, err := os.ReadFile(filepath.Join(w.Repo.GitDir(), "keel", "ships.jsonl"))
	if err != nil {
		return nil
	}
	var out []ShipRecord
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for i := len(lines) - 1; i >= 0 && len(out) < n; i-- {
		var r ShipRecord
		if json.Unmarshal([]byte(lines[i]), &r) == nil {
			out = append(out, r)
		}
	}
	return out
}

// Explain asks the AI why a rollout failed. Returns "" (no error) when AI is off.
func Explain(ctx context.Context, w *core.Workspace, rec ShipRecord, factors []string, changes []gitx.FileChange, intentTitle, intentPrompt string) (string, error) {
	asst, err := Assistant(ctx, w)
	if errors.Is(err, ai.ErrDisabled) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	p := func(f string, v ...any) { fmt.Fprintf(&b, f+"\n", v...) }
	p("Repository: %s, branch %s, commit %s", RepoName(w), rec.Branch, rec.Head)
	if intentTitle != "" {
		p("Intent: %s", intentTitle)
	}
	if intentPrompt != "" {
		p("Prompt given to the coding agent: %s", intentPrompt)
	}
	p("Delivery: %s. Risk %d (%s): %s", rec.Driver, rec.Risk, rec.Tier, strings.Join(factors, "; "))
	p("Rolled back after reaching %d%%. Health check / deploy error:\n%s", rec.Reached, rec.Error)
	p("\nChanged files (+added/-deleted):")
	for i, f := range changes {
		if i == 60 {
			p("(%d more)", len(changes)-60)
			break
		}
		p("- %s +%d/-%d", f.Path, f.Added, f.Deleted)
	}
	if asst.IncludeSource() {
		if mb, err := w.Repo.MergeBase(w.Base(""), "HEAD"); err == nil {
			diff, _ := w.Repo.Run("diff", "--no-color", "-U3", mb)
			p("\nDiff:\n```\n%s\n```", clip(diff, 30000))
		}
	}
	for _, s := range RecentShips(w, 5) {
		p("Earlier rollout: %s %s reached %d%% %s %s", s.Time.Format("2006-01-02"), s.Branch, s.Reached, s.Result, clip(s.Error, 120))
	}
	return asst.Explain(ctx, ai.Redact(b.String()))
}

// ---- what the AI sees ----------------------------------------------------------

const (
	maxFile     = 6000
	maxSnapshot = 60000
)

// Snapshot builds the text sent to the AI: layout, CI/deploy/infra config,
// Keel config, rollout history, hotspots and rule findings. Source code is
// included only when includeSource is set. Everything passes through
// ai.Redact.
func Snapshot(w *core.Workspace, rules []advise.Advice, includeSource bool) string {
	var b strings.Builder
	p := func(f string, v ...any) { fmt.Fprintf(&b, f+"\n", v...) }
	files := gitx.Lines(mustRun(w, "ls-files"))

	p("# Repository")
	p("name: %s · branch: %s · base: %s · %d tracked files", RepoName(w), w.Repo.Branch(), w.Base(""), len(files))
	exts, dirs := map[string]int{}, map[string]int{}
	for _, f := range files {
		if e := path.Ext(f); e != "" {
			exts[e]++
		}
		if i := strings.Index(f, "/"); i > 0 {
			dirs[f[:i]+"/"]++
		}
	}
	p("file types: %s", top(exts, 10))
	p("top-level directories: %s", top(dirs, 20))

	p("\n# Keel configuration (secret references, never values)")
	cfg, _ := json.MarshalIndent(w.Config, "", "  ")
	p("%s", cfg)

	section := func(title string, match func(string) bool, limit int) {
		var hit []string
		for _, f := range files {
			if match(f) {
				hit = append(hit, f)
			}
		}
		if len(hit) == 0 {
			return
		}
		p("\n# %s", title)
		for i, f := range hit {
			if i == limit {
				p("(%d more not shown)", len(hit)-limit)
				break
			}
			body, err := os.ReadFile(filepath.Join(w.Repo.Dir, filepath.FromSlash(f)))
			if err != nil {
				continue
			}
			p("## %s\n```\n%s\n```", f, clip(string(body), maxFile))
		}
	}
	section("CI configuration", isCI, 6)
	section("Build and deployment files", isDeploy, 8)
	section("Dependency manifests", isManifest, 4)

	p("\n# Recent rollouts (newest first)")
	ships := RecentShips(w, 15)
	if len(ships) == 0 {
		p("none recorded yet")
	}
	for _, s := range ships {
		line := fmt.Sprintf("- %s %s risk %d (%s) via %s: reached %d%%, %s", s.Time.Format("2006-01-02"), s.Branch, s.Risk, s.Tier, s.Driver, s.Reached, s.Result)
		if s.Error != "" {
			line += " — " + clip(s.Error, 200)
		}
		p("%s", line)
	}

	p("\n# Change hotspots (commits touching each file, last 400 commits)")
	churn := map[string]int{}
	for _, f := range gitx.Lines(mustRun(w, "log", "-n400", "--no-merges", "--name-only", "--format=")) {
		churn[f]++
	}
	p("%s", top(churn, 15))

	p("\n# Findings the rule-based checker already reported")
	if len(rules) == 0 {
		p("none")
	}
	for _, a := range rules {
		p("- [%s] %s (%s): %s", a.Kind, a.Title, a.Path, clip(a.Detail, 200))
	}

	if includeSource {
		p("\n# Source of the busiest files")
		keys := sortedKeys(churn)
		for i, f := range keys {
			if i == 3 {
				break
			}
			body, err := os.ReadFile(filepath.Join(w.Repo.Dir, filepath.FromSlash(f)))
			if err == nil {
				p("## %s\n```\n%s\n```", f, clip(string(body), maxFile))
			}
		}
	}
	return clip(ai.Redact(b.String()), maxSnapshot)
}

func mustRun(w *core.Workspace, args ...string) string {
	out, _ := w.Repo.Run(args...)
	return out
}

func isCI(f string) bool {
	b := path.Base(f)
	return strings.HasPrefix(f, ".github/workflows/") || f == ".gitlab-ci.yml" || f == ".circleci/config.yml" ||
		strings.HasPrefix(b, "Jenkinsfile") || strings.HasPrefix(f, ".buildkite/") || strings.HasPrefix(b, "azure-pipelines") ||
		f == "bitbucket-pipelines.yml" || f == ".drone.yml" || strings.HasPrefix(f, ".woodpecker")
}

func isDeploy(f string) bool {
	b := strings.ToLower(path.Base(f))
	if strings.HasPrefix(b, "dockerfile") || strings.HasPrefix(b, "docker-compose") || b == "skaffold.yaml" || b == "fly.toml" ||
		b == "vercel.json" || b == "netlify.toml" || b == "app.yaml" || b == "serverless.yml" || b == "chart.yaml" || b == "values.yaml" ||
		b == "kustomization.yaml" || strings.HasSuffix(b, ".tf") || b == "procfile" || b == "makefile" {
		return true
	}
	for _, d := range []string{"k8s/", "kube/", "kubernetes/", "deploy/", "helm/", "infra/", "manifests/"} {
		if strings.Contains(f, d) && (strings.HasSuffix(b, ".yaml") || strings.HasSuffix(b, ".yml")) {
			return true
		}
	}
	return false
}

func isManifest(f string) bool {
	switch path.Base(f) {
	case "go.mod", "package.json", "requirements.txt", "pyproject.toml", "Gemfile", "Cargo.toml", "pom.xml", "build.gradle", "build.gradle.kts":
		return !strings.Contains(f, "node_modules/") && !strings.Contains(f, "vendor/")
	}
	return false
}

func top(m map[string]int, n int) string {
	keys := sortedKeys(m)
	var parts []string
	for i, k := range keys {
		if i == n {
			parts = append(parts, fmt.Sprintf("+%d more", len(keys)-n))
			break
		}
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, ", ")
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n…(truncated)"
}
