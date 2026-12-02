package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/venkymullapudi/keel/internal/ci"
	"github.com/venkymullapudi/keel/internal/core"
	"github.com/venkymullapudi/keel/internal/hosts"
	"github.com/venkymullapudi/keel/internal/modules"
	"github.com/venkymullapudi/keel/internal/setup"
	t "github.com/venkymullapudi/keel/internal/term"
)

// hostClient builds a PR client for the repo's remote.
func (a *App) hostClient(w *core.Workspace) (*hosts.Client, string, error) {
	remote := w.Config.Host.Remote
	if remote == "" {
		remote = "origin"
	}
	u, err := w.Repo.Run("remote", "get-url", remote)
	if err != nil {
		return nil, remote, fmt.Errorf("no git remote %q", remote)
	}
	r, err := hosts.ParseRemote(u)
	if err != nil {
		return nil, remote, err
	}
	provider := w.Config.Host.Provider
	if provider == "" {
		provider = r.Provider
	}
	token := ""
	var tokenErr error
	if ref := w.Config.Host.Token; ref != "" {
		if token, err = w.Secrets.Resolve(context.Background(), ref); err != nil {
			tokenErr = fmt.Errorf("host.token: %w", err)
		}
	} else {
		for _, e := range hosts.DefaultTokenEnv[provider] {
			if token = w.Getenv(e); token != "" {
				break
			}
		}
	}
	c, err := hosts.New(r, provider, w.Config.Host.API, token)
	if err == nil && tokenErr != nil {
		return c, remote, tokenErr
	}
	return c, remote, err
}

func (a *App) openPR(w *core.Workspace, branch, base, title, body string, draft bool) (string, error) {
	c, remote, err := a.hostClient(w)
	if err != nil {
		return "", err
	}
	if branch == "HEAD" || branch == "" {
		return "", errors.New("not on a branch")
	}
	if !w.Repo.Exists("refs/remotes/"+remote+"/"+branch) && !onRemote(w, remote, branch) {
		return "", fmt.Errorf("branch %s is not on %s yet; push it first (git push -u %s %s)", branch, remote, remote, branch)
	}
	base = strings.TrimPrefix(base, remote+"/")
	u, err := c.CreatePR(context.Background(), hosts.PR{Title: title, Body: body, Head: branch, Base: base, Draft: draft})
	if err != nil {
		return "", fmt.Errorf("%s", w.Secrets.Redact(err.Error()))
	}
	return u, nil
}

func onRemote(w *core.Workspace, remote, branch string) bool {
	out, _ := w.Repo.Run("ls-remote", "--heads", remote, branch)
	return strings.TrimSpace(out) != ""
}

// ---- keel ci -----------------------------------------------------------------

var hostCI = map[string]string{hosts.GitHub: "github", hosts.GitLab: "gitlab", hosts.Bitbucket: "bitbucket", hosts.Azure: "azure", hosts.Gitea: "drone"}

func (a *App) cmdCI(args []string) error {
	fs := a.flags("ci")
	force := fs.Bool("force", false, "overwrite an existing file")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	sub := "list"
	if len(pos) > 0 {
		sub, pos = pos[0], pos[1:]
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	pick := func() (*ci.Provider, error) {
		if len(pos) > 0 {
			if p := ci.ByID(pos[0]); p != nil {
				return p, nil
			}
			return nil, fmt.Errorf("unknown CI %q (want one of %s)", pos[0], strings.Join(ci.IDs(), ", "))
		}
		found := ci.Detect(w.Repo.Dir)
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			var ids []string
			for _, p := range found {
				ids = append(ids, p.ID)
			}
			return nil, fmt.Errorf("several CI systems found (%s); name one: keel ci %s <provider>", strings.Join(ids, ", "), sub)
		}
		if c, _, _ := a.hostClient(w); c != nil {
			if p := ci.ByID(hostCI[c.Provider]); p != nil {
				return p, nil
			}
		}
		return nil, fmt.Errorf("can't tell which CI you use; name one: keel ci %s <%s>", sub, strings.Join(ci.IDs(), "|"))
	}
	switch sub {
	case "list":
		cur := ci.Current(w.Getenv)
		found := map[string]bool{}
		for _, p := range ci.Detect(w.Repo.Dir) {
			found[p.ID] = true
		}
		for _, p := range ci.Providers {
			mark, note := t.Dim(t.Dot), ""
			if found[p.ID] {
				mark, note = t.Green(t.OK), t.Dim("config found")
			}
			if cur != nil && cur.ID == p.ID {
				mark, note = t.Green("●"), t.Green("running here")
			}
			fmt.Fprintf(a.Out, "%s %s %s %s\n", mark, t.Pad(p.ID, 10), t.Pad(p.Name, 22), note)
		}
		fmt.Fprintf(a.Out, "\n%s\n", t.Dim("keel ci init <provider> writes a config that runs keel on every pull/merge request"))
		return nil
	case "show":
		p, err := pick()
		if err != nil {
			return err
		}
		fmt.Fprint(a.Out, withTags(p.Template))
		return nil
	case "init":
		p, err := pick()
		if err != nil {
			return err
		}
		dst := filepath.Join(w.Repo.Dir, filepath.FromSlash(p.File))
		if _, err := os.Stat(dst); err == nil && !*force {
			fmt.Fprintf(a.Out, "%s %s already exists — merge this into it (or rerun with --force):\n\n", t.Yellow(t.Warn), p.File)
			fmt.Fprint(a.Out, withTags(p.Template))
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, []byte(withTags(p.Template)), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "%s wrote %s for %s\n", t.Green(t.OK), p.File, p.Name)
		fmt.Fprintf(a.Out, "  %s\n", t.Dim("runs keel radar --strict and keel test --ci on every pull/merge request"))
		return nil
	}
	return errors.New("usage: keel ci [list | show [provider] | init [provider] [--force]]")
}

// ---- keel secret ---------------------------------------------------------------

func (a *App) cmdSecret(args []string) error {
	fs := a.flags("secret")
	reveal := fs.Bool("reveal", false, "print the value (default: masked)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	if len(pos) == 0 || pos[0] == "list" {
		for _, b := range w.Secrets.Backends() {
			status := t.Green(t.OK + " ready")
			if why := b.Ready(); why != "" {
				status = t.Dim(t.Dot + " " + why)
			}
			fmt.Fprintf(a.Out, "  %s %s %s\n", t.Pad(b.Name, 26), t.Pad(b.Doc, 48), status)
		}
		return nil
	}
	if pos[0] != "get" || len(pos) < 2 {
		return errors.New("usage: keel secret [list | get <ref> [--reveal]]")
	}
	if !w.Secrets.IsRef(pos[1]) {
		return fmt.Errorf("%q is not a secret reference (keel secret list shows the formats)", pos[1])
	}
	v, err := w.Secrets.Resolve(context.Background(), pos[1])
	if err != nil {
		return err
	}
	if *reveal {
		fmt.Fprintln(a.Out, v)
		return nil
	}
	fmt.Fprintf(a.Out, "%s resolved %s %s\n", t.Green(t.OK), pos[1], t.Dim(fmt.Sprintf("(%s, %s)", mask(v), t.Plural(len(v), "char"))))
	return nil
}

func mask(v string) string {
	if len(v) <= 8 {
		return strings.Repeat("•", len(v))
	}
	return v[:2] + strings.Repeat("•", 6) + v[len(v)-2:]
}

// ---- keel doctor ---------------------------------------------------------------

func (a *App) cmdDoctor(args []string) error {
	fs := a.flags("doctor")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	line := func(mark, label, msg string) { fmt.Fprintf(a.Out, "  %s %s %s\n", mark, t.Pad(label, 10), msg) }
	ok := func(label, msg string) { line(t.Green(t.OK), label, msg) }
	warn := func(label, msg string) { line(t.Yellow(t.Warn), label, msg) }
	info := func(label, msg string) { line(t.Dim(t.Dot), label, t.Dim(msg)) }

	t.Header(a.Out, "Build")
	if modules.Full() {
		ok("modules", "full build (every integration)")
	} else {
		ok("modules", orNone(strings.Join(modules.Present(), ", ")))
	}
	var missing []string
	for _, m := range modules.Catalog {
		if setup.Detect(w.Repo.Dir)[m.ID] && !modules.Has(m.ID) {
			missing = append(missing, m.Name)
		}
	}
	if len(missing) > 0 {
		warn("missing", "this repo uses "+strings.Join(missing, ", ")+" — run `keel setup` to rebuild with them")
	}

	t.Header(a.Out, "Version control")
	if v, err := w.Repo.Run("version"); err == nil {
		ok("git", strings.TrimPrefix(v, "git version "))
	}
	c, remote, err := a.hostClient(w)
	switch {
	case c == nil:
		warn("host", err.Error())
	default:
		ok("host", fmt.Sprintf("%s · %s/%s (%s)", c.Provider, c.Remote.Host, c.Remote.Path, remote))
		switch {
		case err != nil:
			warn("token", err.Error())
		case c.Token != "":
			ok("token", "configured")
		default:
			warn("token", fmt.Sprintf("none — keel pr --open needs host.token or $%s", hosts.DefaultTokenEnv[c.Provider][0]))
		}
	}
	info("base", w.Base(""))

	t.Header(a.Out, "CI")
	if cur := ci.Current(w.Getenv); cur != nil {
		ok("running", cur.Name)
	}
	found := ci.Detect(w.Repo.Dir)
	for _, p := range found {
		if usesKeel(w.Repo.Dir, p) {
			ok(p.ID, p.Name+" runs keel")
		} else {
			info(p.ID, p.Name+" — keel ci init "+p.ID+" adds keel")
		}
	}
	if len(found) == 0 {
		info("config", "none found — keel ci init <"+strings.Join(ci.IDs(), "|")+">")
	}

	t.Header(a.Out, "Delivery")
	sc := w.Config.Ship
	switch {
	case sc.Driver != nil:
		ok("driver", sc.Driver.Type)
	case sc.Deploy != "":
		ok("driver", "exec (ship.deploy)")
	default:
		info("driver", "not set — ship.driver: istio, argo-rollouts, cloudrun, lambda, launchdarkly, unleash or exec")
	}
	for _, c := range sc.Checks {
		ok("check", c.Type)
	}
	if sc.Health != "" {
		ok("check", "exec (ship.health)")
	}

	t.Header(a.Out, "Secrets")
	used := map[string]bool{}
	note := func(v string) {
		if r, err := w.Secrets.Parse(v); err == nil {
			used[r.Scheme] = true
		}
	}
	note(w.Config.Host.Token)
	for _, v := range sc.Env {
		note(v)
	}
	if sc.Driver != nil {
		for _, v := range sc.Driver.With {
			note(v)
		}
	}
	for _, c := range sc.Checks {
		for _, v := range c.With {
			note(v)
		}
	}
	for _, b := range w.Secrets.Backends() {
		why := b.Ready()
		switch {
		case used[b.Scheme] && why != "":
			warn(b.Scheme, b.Name+" — "+why)
		case used[b.Scheme]:
			ok(b.Scheme, b.Name+" — used by config, ready")
		case why == "" && b.Scheme != "env" && b.Scheme != "file":
			info(b.Scheme, b.Name+" — ready")
		}
	}
	fmt.Fprintln(a.Out)
	return nil
}

func usesKeel(root string, p *ci.Provider) bool {
	paths := []string{p.File}
	switch p.ID {
	case "github":
		ents, _ := os.ReadDir(filepath.Join(root, ".github/workflows"))
		for _, e := range ents {
			paths = append(paths, ".github/workflows/"+e.Name())
		}
	case "jenkins":
		paths = append(paths, "Jenkinsfile")
	case "azure":
		paths = append(paths, "azure-pipelines.yml")
	case "drone":
		paths = append(paths, ".drone.yml", ".woodpecker.yml")
	case "buildkite":
		paths = append(paths, ".buildkite/pipeline.yml")
	}
	for _, f := range paths {
		if b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(f))); err == nil && strings.Contains(string(b), "keel") {
			return true
		}
	}
	return false
}

// withTags makes CI install the same lean module set as this binary.
func withTags(tpl string) string {
	tags := modules.CurrentTags()
	if tags == "" {
		return tpl
	}
	tpl = strings.ReplaceAll(tpl, "go install github.com/venkymullapudi/keel", "go install -tags "+tags+" github.com/venkymullapudi/keel")
	return strings.ReplaceAll(tpl, "uses: venkymullapudi/keel@main\n        with: { command:", "uses: venkymullapudi/keel@main\n        with: { tags: "+tags+", command:")
}

func orNone(s string) string {
	if s == "" {
		return "core only"
	}
	return s
}
