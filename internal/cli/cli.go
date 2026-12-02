// Package cli implements the keel command line.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/venkymullapudi/keel/internal/advise"
	"github.com/venkymullapudi/keel/internal/ai"
	"github.com/venkymullapudi/keel/internal/auto"
	"github.com/venkymullapudi/keel/internal/config"
	"github.com/venkymullapudi/keel/internal/core"
	"github.com/venkymullapudi/keel/internal/deploy"
	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/impact"
	"github.com/venkymullapudi/keel/internal/intent"
	"github.com/venkymullapudi/keel/internal/modules"
	"github.com/venkymullapudi/keel/internal/notify"
	"github.com/venkymullapudi/keel/internal/radar"
	"github.com/venkymullapudi/keel/internal/setup"
	"github.com/venkymullapudi/keel/internal/ship"
	t "github.com/venkymullapudi/keel/internal/term"
	"github.com/venkymullapudi/keel/internal/ui"
)

// Version is set at build time.
var Version = "0.1.0"

// App holds I/O so commands are testable.
type App struct {
	Dir      string
	Out, Err io.Writer
	In       io.Reader
	Now      func() time.Time
}

// ExitError carries a process exit code.
type ExitError struct{ Code int }

func (e ExitError) Error() string { return "exit " + strconv.Itoa(e.Code) }

type command struct {
	name, args, help string
	run              func(a *App, args []string) error
}

func commands() []command {
	return []command{
		{"init", "", "set up keel in this repo (config + git hooks)", (*App).cmdInit},
		{"start", "<title>", "declare what you're about to do and the prompt behind it", (*App).cmdStart},
		{"status", "", "your intent, collisions, tests to run and rollout risk", (*App).cmdStatus},
		{"commit", "-m <msg>", "commit, linking the change to its intent and prompt", (*App).cmdCommit},
		{"radar", "", "who else is touching the files you're touching", (*App).cmdRadar},
		{"test", "", "run only the tests your change can affect", (*App).cmdTest},
		{"ship", "", "score risk and run a staggered rollout", (*App).cmdShip},
		{"pr", "[--open]", "write (or open) a PR/MR: intent, prompts, radar, tests, risk", (*App).cmdPR},
		{"ci", "[init|show|list]", "set up keel in your CI (8 systems)", (*App).cmdCI},
		{"secret", "[list|get]", "check secret references (Vault, 1Password, AWS, GCP, Azure, …)", (*App).cmdSecret},
		{"doctor", "", "check host, CI, delivery and secret integrations", (*App).cmdDoctor},
		{"advise", "", "architecture and cost suggestions from history", (*App).cmdAdvise},
		{"why", "<file[:line]|sha>", "show the intent and prompt behind code", (*App).cmdWhy},
		{"log", "", "history with intents and prompts", (*App).cmdLog},
		{"intents", "", "list intents here and on other branches", (*App).cmdIntents},
		{"done", "[id]", "mark the active intent shipped (or --abandon)", (*App).cmdDone},
		{"sync", "", "fetch teammates' branches and prompt notes", (*App).cmdSync},
		{"ui", "", "open the local dashboard", (*App).cmdUI},
		{"hook", "<name>", "git hook entry point (installed by init)", (*App).cmdHook},
		{"setup", "", "choose integrations and rebuild keel with only those", (*App).cmdSetup},
		{"auto", "", "", (*App).cmdAuto}, // background job started by git hooks
		{"version", "", "print version and the modules in this build", (*App).cmdVersion},
	}
}

// Run dispatches args (without the program name).
func (a *App) Run(args []string) error {
	if a.Now == nil {
		a.Now = time.Now
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		a.usage()
		return nil
	}
	for _, c := range commands() {
		if c.name == args[0] {
			return c.run(a, args[1:])
		}
	}
	a.usage()
	return fmt.Errorf("unknown command %q", args[0])
}

func (a *App) usage() {
	fmt.Fprintf(a.Out, "%s %s\n\n", t.Bold("keel"), t.Dim("— intent control for teams of humans and agents"))
	fmt.Fprintln(a.Out, "Git tracks what changed. Keel tracks why, who else is in there, what to test and how to ship.")
	fmt.Fprintln(a.Out)
	for _, c := range commands() {
		if c.name == "hook" || c.name == "auto" {
			continue
		}
		fmt.Fprintf(a.Out, "  %s %s %s\n", t.Pad(c.name, 8), t.Dim(t.Pad(c.args, 20)), c.help)
	}
	fmt.Fprintf(a.Out, "\nRun %s for command flags.\n", t.Cyan("keel <command> -h"))
}

// parse handles flags placed before or after positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(v string) error { *m = append(*m, v); return nil }

func (a *App) ws() (*core.Workspace, error) { return core.Open(a.Dir) }

func (a *App) json(v any) error {
	e := json.NewEncoder(a.Out)
	e.SetIndent("", "  ")
	return e.Encode(v)
}

func (a *App) flags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("keel "+name, flag.ContinueOnError)
	fs.SetOutput(a.Err)
	return fs
}

// ---- init ------------------------------------------------------------------

const hookMarker = "# keel-hook"

func (a *App) cmdInit(args []string) error {
	fs := a.flags("init")
	noHooks := fs.Bool("no-hooks", false, "don't install git hooks")
	prePush := fs.Bool("pre-push", false, "also block pushes that conflict with in-flight work (keel radar --strict)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	cfgPath := filepath.Join(w.Repo.Dir, filepath.FromSlash(config.Path))
	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		if err := config.Save(w.Repo.Dir, w.Config); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "%s created %s\n", t.Green(t.OK), config.Path)
	}
	if err := os.MkdirAll(filepath.Join(w.Repo.Dir, filepath.FromSlash(intent.Dir)), 0o755); err != nil {
		return err
	}
	keep := filepath.Join(w.Repo.Dir, filepath.FromSlash(intent.Dir), ".gitkeep")
	_ = os.WriteFile(keep, nil, 0o644)
	if !*noHooks {
		self, _ := os.Executable()
		if self == "" {
			self = "keel"
		}
		hooksDir := w.Repo.Config("core.hooksPath")
		if hooksDir == "" {
			hooksDir = filepath.Join(w.Repo.GitDir(), "hooks")
		} else if !filepath.IsAbs(hooksDir) {
			hooksDir = filepath.Join(w.Repo.Dir, hooksDir)
		}
		if err := os.MkdirAll(hooksDir, 0o755); err != nil {
			return err
		}
		hooks := []string{"prepare-commit-msg", "post-commit"}
		if *prePush {
			hooks = append(hooks, "pre-push")
		}
		for _, h := range hooks {
			p := filepath.Join(hooksDir, h)
			if b, err := os.ReadFile(p); err == nil && !strings.Contains(string(b), hookMarker) {
				fmt.Fprintf(a.Out, "%s %s exists; add `%s hook %s \"$@\"` to it yourself\n", t.Yellow(t.Warn), h, self, h)
				continue
			}
			body := fmt.Sprintf("#!/bin/sh\n%s\n%q hook %s \"$@\" || true\n", hookMarker, self, h)
			if h == "pre-push" {
				// unlike the others, this one is allowed to stop the push
				body = fmt.Sprintf("#!/bin/sh\n%s\n%q radar --strict || { echo 'keel: conflicts with in-flight work (see above); push with --no-verify to override' >&2; exit 1; }\n", hookMarker, self)
			}
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				return err
			}
		}
		fmt.Fprintf(a.Out, "%s installed git hooks (plain `git commit` now records intent)\n", t.Green(t.OK))
	}
	fmt.Fprintf(a.Out, "\nNext: %s\n", t.Cyan(`keel start "what you're doing" -p "the prompt you gave the agent"`))
	return nil
}

// ---- start / done / intents --------------------------------------------------

func (a *App) cmdStart(args []string) error {
	fs := a.flags("start")
	prompt := fs.String("p", "", "the prompt given to the agent (use - to read stdin)")
	agent := fs.String("agent", os.Getenv("KEEL_AGENT"), "who is doing the work: human, claude-code, cursor, …")
	var ctx, scope multi
	fs.Var(&ctx, "c", "context given to the agent: file, URL or note (repeatable)")
	fs.Var(&scope, "scope", "paths/globs you plan to touch (repeatable)")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errors.New(`usage: keel start "<title>" [-p prompt] [-c context] [--scope path]`)
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	p := *prompt
	if p == "-" {
		b, _ := io.ReadAll(a.In)
		p = strings.TrimSpace(string(b))
	}
	if *agent == "" {
		*agent = "human"
	}
	now := a.Now().UTC().Truncate(time.Second)
	in := &intent.Intent{
		ID: intent.NewID(), Title: strings.Join(pos, " "), Prompt: p, Context: ctx, Author: w.Repo.Identity(),
		Agent: *agent, Branch: w.Repo.Branch(), Scope: scope, Status: intent.Active, CreatedAt: now,
	}
	if err := w.Store.Save(in); err != nil {
		return err
	}
	if err := w.Store.SetActive(in.ID); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "%s %s %s\n", t.Green(t.OK), t.Bold(in.Title), t.Dim(in.ID))
	if p != "" {
		t.Row(a.Out, "prompt", t.Trunc(p, 70))
	}
	if len(scope) > 0 {
		t.Row(a.Out, "scope", strings.Join(scope, ", "))
	}
	t.Row(a.Out, "agent", in.Agent)
	// Immediately warn if someone is already there.
	if rep, err := radar.Scan(w.Repo, w.Store, w.Base("")); err == nil && len(rep.Collisions) > 0 {
		fmt.Fprintln(a.Out)
		printCollisions(a.Out, rep, 3)
	}
	return nil
}

func (a *App) cmdDone(args []string) error {
	fs := a.flags("done")
	abandon := fs.Bool("abandon", false, "mark abandoned instead of shipped")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	var in *intent.Intent
	if len(pos) > 0 {
		in, err = w.Store.Load(pos[0])
	} else {
		in, err = w.Store.Active()
		if in == nil && err == nil {
			err = errors.New("no active intent")
		}
	}
	if err != nil {
		return err
	}
	in.Status = intent.Shipped
	if *abandon {
		in.Status = intent.Abandoned
	}
	if err := w.Store.Save(in); err != nil {
		return err
	}
	if act, _ := w.Store.Active(); act != nil && act.ID == in.ID {
		_ = w.Store.SetActive("")
	}
	fmt.Fprintf(a.Out, "%s %s %s\n", t.Green(t.OK), in.Title, t.Dim(in.Status))
	fmt.Fprintf(a.Out, "  %s\n", t.Dim("commit "+intent.Dir+"/"+in.ID+".json so teammates see it"))
	return nil
}

func (a *App) cmdIntents(args []string) error {
	fs := a.flags("intents")
	asJSON := fs.Bool("json", false, "JSON output")
	all := fs.Bool("all", false, "include shipped and abandoned")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	local, err := w.Store.List()
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var list []*intent.Intent
	for _, in := range local {
		seen[in.ID] = true
		list = append(list, in)
	}
	refs, _ := w.Repo.Branches()
	for _, r := range refs {
		for _, in := range w.Store.ListAt(r.Name) {
			if !seen[in.ID] {
				seen[in.ID] = true
				list = append(list, in)
			}
		}
	}
	if !*all {
		keep := list[:0]
		for _, in := range list {
			if in.Status == intent.Active {
				keep = append(keep, in)
			}
		}
		list = keep
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].CreatedAt.After(list[j].CreatedAt) })
	if *asJSON {
		return a.json(list)
	}
	if len(list) == 0 {
		fmt.Fprintln(a.Out, t.Dim("no intents in flight"))
		return nil
	}
	act, _ := w.Store.Active()
	for _, in := range list {
		mark := t.Dim(t.Dot)
		if act != nil && act.ID == in.ID {
			mark = t.Green("●")
		}
		where := in.Branch
		if in.Ref != "" {
			where = in.Ref
		}
		fmt.Fprintf(a.Out, "%s %s %s\n", mark, t.Bold(in.Title), t.Dim(in.ID))
		fmt.Fprintf(a.Out, "  %s %s %s %s %s\n", t.Dim(name(in.Author)), t.Dim(t.Dot), t.Dim(in.Agent), t.Dim(t.Dot), t.Dim(where))
		if in.Prompt != "" {
			fmt.Fprintf(a.Out, "  %s\n", t.Cyan("“"+t.Trunc(in.Prompt, 72)+"”"))
		}
	}
	return nil
}

func name(author string) string { return strings.SplitN(author, " <", 2)[0] }

// ---- commit / hooks ----------------------------------------------------------

func (a *App) cmdCommit(args []string) error {
	fs := a.flags("commit")
	msg := fs.String("m", "", "commit message")
	prompt := fs.String("p", "", "prompt used for this step (stored in git notes)")
	agent := fs.String("agent", os.Getenv("KEEL_AGENT"), "agent that produced this step")
	model := fs.String("model", os.Getenv("KEEL_MODEL"), "model that produced this step")
	all := fs.Bool("a", false, "stage modified files (git commit -a)")
	extra, err := parse(fs, args)
	if err != nil {
		return err
	}
	if *msg == "" {
		return errors.New(`usage: keel commit -m "<message>" [-p "<prompt>"] [-a]`)
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	act, _ := w.Store.Active()
	if act != nil {
		// keep the intent file in the commit so teammates see it
		_, _ = w.Repo.Run("add", "--", filepath.ToSlash(filepath.Join(intent.Dir, act.ID+".json")))
	}
	gargs := []string{"commit", "-m", *msg}
	if *all {
		gargs = append(gargs, "-a")
	}
	if act != nil {
		gargs = append(gargs, "--trailer", intent.Trailer+": "+act.ID)
	}
	gargs = append(gargs, extra...)
	cmd := exec.Command("git", gargs...)
	cmd.Dir = w.Repo.Dir
	cmd.Env = append(os.Environ(), "KEEL_SKIP_HOOK=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git commit: %s", strings.TrimSpace(string(out)))
	}
	sha, _ := w.Repo.Run("rev-parse", "HEAD")
	if act != nil || *prompt != "" {
		st := intent.Step{Prompt: *prompt, Agent: *agent, Model: *model}
		if act != nil {
			st.Intent = act.ID
			if st.Agent == "" {
				st.Agent = act.Agent
			}
		}
		if err := w.Store.AddStep(sha, st); err != nil {
			return err
		}
	}
	if auto.Enabled(w) {
		detach(w.Repo.Dir, "auto") // keel commit skips git's hooks, so start the job here
	}
	subj, _ := w.Repo.Run("log", "-1", "--format=%h %s")
	fmt.Fprintf(a.Out, "%s %s\n", t.Green(t.OK), subj)
	if act != nil {
		t.Row(a.Out, "intent", act.Title+" "+t.Dim(act.ID))
	}
	if *prompt != "" {
		t.Row(a.Out, "prompt", t.Trunc(*prompt, 70))
	}
	return nil
}

func (a *App) cmdHook(args []string) error {
	if len(args) == 0 || os.Getenv("KEEL_SKIP_HOOK") != "" {
		return nil
	}
	w, err := a.ws()
	if err != nil {
		return nil // never break a commit
	}
	act, _ := w.Store.Active()
	switch args[0] {
	case "prepare-commit-msg":
		if act == nil || len(args) < 2 {
			return nil
		}
		if len(args) > 2 && (args[2] == "merge" || args[2] == "squash") {
			return nil
		}
		b, err := os.ReadFile(args[1])
		if err != nil || strings.Contains(string(b), intent.Trailer+":") {
			return nil
		}
		out, _, err := w.Repo.RunFull(b, "interpret-trailers", "--trailer", intent.Trailer+": "+act.ID)
		if err == nil {
			return os.WriteFile(args[1], []byte(out+"\n"), 0o644)
		}
	case "post-commit":
		if auto.Enabled(w) {
			detach(w.Repo.Dir, "auto") // advice + conflict alerts, in the background
		}
		p := os.Getenv("KEEL_PROMPT")
		if act == nil && p == "" {
			return nil
		}
		sha, err := w.Repo.Run("rev-parse", "HEAD")
		if err != nil {
			return nil
		}
		st := intent.Step{Prompt: p, Agent: os.Getenv("KEEL_AGENT"), Model: os.Getenv("KEEL_MODEL")}
		if act != nil {
			st.Intent = act.ID
			if st.Agent == "" {
				st.Agent = act.Agent
			}
		}
		_ = w.Store.AddStep(sha, st)
	}
	return nil
}

// ---- status ------------------------------------------------------------------

func (a *App) cmdStatus(args []string) error {
	fs := a.flags("status")
	base := fs.String("base", "", "integration branch (default: auto)")
	asJSON := fs.Bool("json", false, "JSON output")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	s, err := w.Build(*base, false)
	if err != nil {
		return err
	}
	if *asJSON {
		return a.json(s)
	}
	fmt.Fprintf(a.Out, "%s %s %s %s\n", t.Bold("keel"), t.Dim("on"), t.Cyan(s.Branch), t.Dim(t.Arr+" "+s.Base))

	t.Header(a.Out, "Intent")
	if s.Active == nil {
		fmt.Fprintf(a.Out, "  %s none — %s\n", t.Yellow(t.Warn), t.Dim(`keel start "<what you're doing>" -p "<prompt>"`))
	} else {
		fmt.Fprintf(a.Out, "  %s %s\n", t.Bold(s.Active.Title), t.Dim(s.Active.ID+" · "+s.Active.Agent))
		if s.Active.Prompt != "" {
			fmt.Fprintf(a.Out, "  %s\n", t.Cyan("“"+t.Trunc(s.Active.Prompt, 72)+"”"))
		}
	}

	t.Header(a.Out, "Radar")
	if len(s.Radar.Collisions) == 0 {
		others := len(s.Radar.Streams)
		fmt.Fprintf(a.Out, "  %s clear %s\n", t.Green(t.OK), t.Dim("("+plural(others, "other stream")+" in flight)"))
	} else {
		printCollisions(a.Out, s.Radar, 5)
	}

	t.Header(a.Out, "Tests")
	printSelection(a.Out, s.Tests, s.TestCmd)

	t.Header(a.Out, "Ship")
	printPlan(a.Out, s.Plan)
	fmt.Fprintln(a.Out)
	return nil
}

// ---- radar -------------------------------------------------------------------

func (a *App) cmdRadar(args []string) error {
	fs := a.flags("radar")
	base := fs.String("base", "", "integration branch (default: auto)")
	asJSON := fs.Bool("json", false, "JSON output")
	fetch := fs.Bool("fetch", false, "git fetch first")
	strict := fs.Bool("strict", false, "exit 1 on conflicts (for CI and hooks)")
	notifyNew := fs.Bool("notify", false, "post conflicts not posted before to the chat targets in config")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	if *fetch {
		_, _ = w.Repo.Run("fetch", "--all", "--prune", "--quiet")
	}
	rep, err := radar.Scan(w.Repo, w.Store, w.Base(*base))
	if err != nil {
		return err
	}
	if *asJSON {
		if err := a.json(rep); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(a.Out, "%s %s\n", t.Bold("Radar"), t.Dim(fmt.Sprintf("%s changed on %s · %s in flight", plural(len(rep.MyFiles), "file"), rep.Branch, plural(len(rep.Streams), "other stream"))))
		fmt.Fprintln(a.Out)
		if len(rep.Collisions) == 0 {
			fmt.Fprintf(a.Out, "  %s nobody else is touching your files\n", t.Green(t.OK))
		} else {
			printCollisions(a.Out, rep, 0)
		}
		if len(rep.Streams) > 0 {
			t.Header(a.Out, "In flight")
			for _, st := range rep.Streams {
				title := ""
				if len(st.Intents) > 0 {
					title = st.Intents[0].Title
				}
				fmt.Fprintf(a.Out, "  %s %s %s\n", t.Pad(st.Ref, 26), t.Pad(t.Trunc(title, 38), 38), t.Dim(fmt.Sprintf("%s · %s · %s", st.Author, plural(st.Files, "file"), st.When)))
			}
		}
	}
	if *notifyNew && len(w.Config.Notify) > 0 {
		r := &auto.Runner{W: w}
		st := r.LoadState()
		n, errs := r.NotifyConflicts(context.Background(), st)
		_ = r.SaveState(st)
		for _, e := range errs {
			fmt.Fprintf(a.Err, "%s notify: %v\n", t.Yellow(t.Warn), e)
		}
		if n > 0 && !*asJSON {
			fmt.Fprintf(a.Out, "\n%s posted %s\n", t.Green(t.OK), t.Plural(n, "new conflict"))
		}
	}
	if *strict && rep.Worst() == radar.Conflict {
		return ExitError{1}
	}
	return nil
}

func printCollisions(w io.Writer, rep *radar.Report, limit int) {
	for i, c := range rep.Collisions {
		if limit > 0 && i == limit {
			fmt.Fprintf(w, "  %s\n", t.Dim(fmt.Sprintf("… %d more (keel radar)", len(rep.Collisions)-limit)))
			break
		}
		var g string
		switch c.Level {
		case radar.Conflict:
			g = t.Red(t.Bad + " conflict")
		case radar.Overlap:
			g = t.Yellow(t.Warn + " overlap ")
		default:
			g = t.Blue("◆ claimed ")
		}
		who := c.Author
		if c.Agent != "" && c.Agent != "human" {
			who += " via " + c.Agent
		}
		fmt.Fprintf(w, "  %s  %s\n", g, t.Bold(c.Path))
		detail := who + " on " + c.Ref
		if c.Intent != "" {
			detail += " — “" + t.Trunc(c.Intent, 48) + "”"
		}
		fmt.Fprintf(w, "              %s\n", t.Dim(detail))
		if c.Level == radar.Conflict && len(c.MyRanges) > 0 && len(c.TheirRanges) > 0 {
			fmt.Fprintf(w, "              %s\n", t.Dim("you: "+ranges(c.MyRanges)+"  them: "+ranges(c.TheirRanges)))
		}
	}
}

func ranges(rs []gitx.Range) string {
	var p []string
	for i, r := range rs {
		if i == 3 {
			p = append(p, "…")
			break
		}
		if r.End >= 1<<29 {
			p = append(p, "new file")
		} else if r.Start == r.End {
			p = append(p, "L"+strconv.Itoa(r.Start))
		} else {
			p = append(p, fmt.Sprintf("L%d-%d", r.Start, r.End))
		}
	}
	return strings.Join(p, ",")
}

// ---- test --------------------------------------------------------------------

func (a *App) cmdTest(args []string) error {
	fs := a.flags("test")
	base := fs.String("base", "", "integration branch (default: auto)")
	dry := fs.Bool("dry-run", false, "print the selection, don't run")
	asJSON := fs.Bool("json", false, "JSON output (implies --dry-run)")
	ci := fs.Bool("ci", false, "CI mode: compare against base, fail on test failure")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	ch, err := w.Changes(w.Base(*base))
	if err != nil {
		return err
	}
	sel, err := impact.Select(w.Repo.Dir, core.Paths(ch))
	if err != nil {
		return err
	}
	cmdline := impact.Command(w.Repo.Dir, sel, w.Config.Test.Command, w.Config.Test.All)
	if *asJSON {
		return a.json(map[string]any{"selection": sel, "command": cmdline, "saved": sel.Saved()})
	}
	printSelection(a.Out, sel, cmdline)
	if *dry || cmdline == "" {
		return nil
	}
	fmt.Fprintf(a.Out, "\n%s %s\n", t.Dim("$"), cmdline)
	start := time.Now()
	cmd := exec.Command("sh", "-c", cmdline)
	cmd.Dir, cmd.Stdout, cmd.Stderr = w.Repo.Dir, a.Out, a.Err
	err = cmd.Run()
	took := time.Since(start).Round(10 * time.Millisecond)
	if err != nil {
		fmt.Fprintf(a.Out, "\n%s tests failed %s\n", t.Red(t.Bad), t.Dim(took.String()))
		if *ci {
			return ExitError{1}
		}
		return nil
	}
	fmt.Fprintf(a.Out, "\n%s %d/%d passed in %s %s\n", t.Green(t.OK), len(sel.Selected), sel.Total, took, t.Dim(fmt.Sprintf("(skipped %.0f%% of the suite)", sel.Saved()*100)))
	return nil
}

func printSelection(w io.Writer, s *impact.Selection, cmd string) {
	switch {
	case s.Strategy == "none":
		fmt.Fprintf(w, "  %s no tests found\n", t.Dim(t.Dot))
		return
	case len(s.Selected) == 0:
		fmt.Fprintf(w, "  %s nothing to run %s\n", t.Green(t.OK), t.Dim(fmt.Sprintf("(0 of %d affected)", s.Total)))
		return
	case s.RunAll:
		fmt.Fprintf(w, "  %s full suite %s\n", t.Yellow(t.Warn), t.Dim("— "+s.Why))
	default:
		fmt.Fprintf(w, "  %s %s of %d %s %s\n", t.Green(t.OK), t.Bold(strconv.Itoa(len(s.Selected))), s.Total, unit(s.Strategy),
			t.Green(fmt.Sprintf("−%.0f%% CI time", s.Saved()*100)))
	}
	for i, u := range s.Selected {
		if i == 6 {
			fmt.Fprintf(w, "    %s\n", t.Dim(fmt.Sprintf("… %d more", len(s.Selected)-6)))
			break
		}
		why := s.Reasons[u]
		fmt.Fprintf(w, "    %s %s\n", t.Pad(u, 40), t.Dim(why))
	}
	if cmd != "" {
		fmt.Fprintf(w, "  %s %s\n", t.Dim("$"), t.Dim(t.Trunc(cmd, 90)))
	}
}

func unit(strategy string) string {
	if strategy == "go-packages" {
		return "test packages"
	}
	return "test files"
}

// ---- ship --------------------------------------------------------------------

func (a *App) cmdShip(args []string) error {
	fs := a.flags("ship")
	base := fs.String("base", "", "integration branch (default: auto)")
	exe := fs.Bool("exec", false, "run the rollout using the deploy/health/rollback commands in .keel/config.json")
	yes := fs.Bool("yes", false, "auto-approve manual gates")
	scale := fs.Float64("bake-scale", 1, "multiply bake times (e.g. 0.01 for a dry rehearsal)")
	asJSON := fs.Bool("json", false, "JSON output (plan only)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	s, err := w.Build(*base, false)
	if err != nil {
		return err
	}
	plan := ship.PlanFor(s.Plan.Risk, *scale)
	if *asJSON {
		return a.json(plan)
	}
	printPlan(a.Out, plan)
	sc := w.Config.Ship
	configured := sc.Deploy != "" || sc.Driver != nil
	if !*exe {
		if !configured {
			fmt.Fprintf(a.Out, "\n  %s set ship.driver or ship.deploy in %s, then run %s\n", t.Dim("→"), config.Path, t.Cyan("keel ship --exec"))
		} else {
			fmt.Fprintf(a.Out, "\n  %s run %s to roll out\n", t.Dim("→"), t.Cyan("keel ship --exec"))
		}
		return nil
	}
	ctx := context.Background()
	target, desc, err := deploy.Build(ctx, deploy.Config{
		Deploy: sc.Deploy, Health: sc.Health, Rollback: sc.Rollback,
		Driver: sc.Driver, Checks: sc.Checks, Env: sc.Env, Dir: w.Repo.Dir,
	}, w.Secrets)
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "\n  %s %s\n", t.Dim("via"), desc)
	rd := bufio.NewReader(a.In)
	approve := func(st ship.Stage) bool {
		if *yes {
			return true
		}
		fmt.Fprintf(a.Out, "  %s promote to %d%%? [y/N] ", t.Yellow("?"), st.Percent)
		line, _ := rd.ReadString('\n')
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "y")
	}
	poll := 10 * time.Second
	if *scale < 1 {
		poll = time.Duration(float64(poll) * *scale)
	}
	title := s.Branch
	if s.Active != nil {
		title = s.Active.Title
	}
	head, _ := w.Repo.Run("rev-parse", "--short", "HEAD")
	rec := auto.ShipRecord{Time: time.Now().UTC().Truncate(time.Second), Branch: s.Branch, Head: head,
		Risk: plan.Risk.Score, Tier: plan.Risk.Tier, Driver: desc}
	if s.Active != nil {
		rec.Intent = s.Active.ID
	}
	tell := func(ev notify.Event) {
		if len(w.Config.Notify) == 0 {
			return
		}
		ev.Repo, ev.Branch = auto.RepoName(w), s.Branch
		for _, e := range notify.Send(ctx, w.Config.Notify, w.Secrets, ev) {
			fmt.Fprintf(a.Err, "  %s notify: %v\n", t.Yellow(t.Warn), e)
		}
	}
	tell(notify.Event{Kind: notify.Ship, Severity: notify.Info,
		Title: fmt.Sprintf("Rolling out “%s” — risk %d (%s)", title, plan.Risk.Score, plan.Risk.Tier),
		Text:  fmt.Sprintf("%s via %s", planText(plan), desc)})
	var lastErr string
	err = ship.Execute(ctx, plan, target, func(st ship.Stage) bool {
		tell(notify.Event{Kind: notify.Gate, Severity: notify.Warn, Title: fmt.Sprintf("“%s” is waiting for approval to go to %d%%", title, st.Percent)})
		return approve(st)
	}, poll, func(e ship.Event) {
		switch e.Kind {
		case "deploy":
			rec.Reached = e.Percent
			fmt.Fprintf(a.Out, "  %s %s\n", t.Cyan("▸"), e.Msg)
		case "healthy":
			fmt.Fprintf(a.Out, "  %s %s\n", t.Green(t.OK), e.Msg)
		case "unhealthy":
			lastErr = e.Msg
			fmt.Fprintf(a.Out, "  %s unhealthy: %s\n", t.Red(t.Bad), e.Msg)
		case "rollback":
			fmt.Fprintf(a.Out, "  %s %s\n", t.Yellow("↺"), e.Msg)
		case "done":
			fmt.Fprintf(a.Out, "  %s %s\n", t.Green("●"), t.Bold(e.Msg))
		}
	})
	if err != nil {
		rec.Result, rec.Error = "stopped", err.Error()
		if lastErr != "" {
			rec.Result, rec.Error = "rolled_back", lastErr
		}
		fmt.Fprintf(a.Out, "\n%s %v\n", t.Red(t.Bad), err)
		if rec.Result == "rolled_back" {
			var factors []string
			for _, f := range plan.Risk.Factors {
				factors = append(factors, fmt.Sprintf("%s (+%d): %s", f.Name, f.Points, f.Detail))
			}
			intentTitle, intentPrompt := "", ""
			if s.Active != nil {
				intentTitle, intentPrompt = s.Active.Title, s.Active.Prompt
			}
			if w.Config.AI.Enabled {
				fmt.Fprintf(a.Err, "%s\n", t.Dim("asking "+orModel(w.Config.AI.Model)+" what went wrong…"))
			}
			if why, xerr := auto.Explain(ctx, w, rec, factors, s.Changes, intentTitle, intentPrompt); xerr != nil {
				fmt.Fprintf(a.Err, "%s AI explanation unavailable: %v\n", t.Yellow(t.Warn), xerr)
			} else if why != "" {
				rec.Explanation = why
				t.Header(a.Out, "Likely cause "+t.Dim("(AI)"))
				for _, l := range t.Wrap(why, 84) {
					fmt.Fprintf(a.Out, "  %s\n", l)
				}
			}
			ev := notify.Event{Kind: notify.Rollback, Severity: notify.Error,
				Title: fmt.Sprintf("Rollout of “%s” rolled back at %d%%", title, rec.Reached), Text: lastErr}
			if rec.Explanation != "" {
				ev.Items = []notify.Item{{Title: "Likely cause", Detail: rec.Explanation, Tag: "AI"}}
			}
			tell(ev)
		}
		_ = auto.AppendShip(w, rec)
		return ExitError{1}
	}
	rec.Result = "done"
	_ = auto.AppendShip(w, rec)
	tell(notify.Event{Kind: notify.Ship, Severity: notify.Good, Title: fmt.Sprintf("“%s” is fully rolled out", title)})
	if s.Active != nil {
		s.Active.Status = intent.Shipped
		_ = w.Store.Save(s.Active)
		_ = w.Store.SetActive("")
	}
	return nil
}

func planText(p ship.Plan) string {
	var parts []string
	for _, s := range p.Stages {
		x := fmt.Sprintf("%d%%", s.Percent)
		if s.Gate {
			x = "⏸ " + x
		}
		parts = append(parts, x)
	}
	return strings.Join(parts, " → ")
}

func printPlan(w io.Writer, p ship.Plan) {
	r := p.Risk
	tier := map[string]func(string) string{"low": t.Green, "medium": t.Yellow, "high": t.Red}[r.Tier]
	fmt.Fprintf(w, "  risk %s %s %s\n", t.Bar(r.Score, 24), t.Bold(strconv.Itoa(r.Score)), tier(r.Tier))
	for i, f := range r.Factors {
		if i == 4 {
			break
		}
		fmt.Fprintf(w, "    %s %s %s\n", t.Dim(fmt.Sprintf("+%-2d", f.Points)), t.Pad(f.Name, 15), t.Dim(t.Trunc(f.Detail, 56)))
	}
	var parts []string
	for _, s := range p.Stages {
		x := fmt.Sprintf("%d%%", s.Percent)
		if s.Gate {
			x = "⏸ " + x
		}
		if s.Bake > 0 {
			x += t.Dim(" " + short(s.Bake))
		}
		parts = append(parts, x)
	}
	fmt.Fprintf(w, "  plan %s %s\n", strings.Join(parts, t.Dim(" → ")), t.Dim("("+short(p.Total())+" total)"))
}

func short(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Round(time.Minute).Minutes()))
	case d >= time.Second:
		return fmt.Sprintf("%ds", int(d.Round(time.Second).Seconds()))
	}
	return d.Round(time.Millisecond).String()
}

// ---- advise ------------------------------------------------------------------

func (a *App) cmdAdvise(args []string) error {
	fs := a.flags("advise")
	asJSON := fs.Bool("json", false, "JSON output")
	notifyNew := fs.Bool("notify", false, "post suggestions not posted before to the chat targets in config")
	background := fs.Bool("auto", false, "run as the automatic background job (throttled; what git hooks call)")
	noAI := fs.Bool("no-ai", false, "rules only, even if AI is enabled")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	ctx := context.Background()
	r := &auto.Runner{W: w}
	if *background {
		return a.runAuto(w, false)
	}
	if *noAI {
		w.Config.AI.Enabled = false
	}
	if w.Config.AI.Enabled && !*asJSON {
		fmt.Fprintf(a.Err, "%s\n", t.Dim("asking "+orModel(w.Config.AI.Model)+" for suggestions…"))
	}
	res, err := r.Advise(ctx)
	if err != nil {
		return err
	}
	if *notifyNew {
		if len(w.Config.Notify) == 0 {
			return fmt.Errorf("no chat targets: add \"notify\": [{\"type\": \"slack\", \"url\": \"…\"}] to %s", config.Path)
		}
		s := r.LoadState()
		n, errs := r.NotifyNew(ctx, s, res.Advice)
		_ = r.SaveState(s)
		for _, e := range errs {
			fmt.Fprintf(a.Err, "%s %v\n", t.Yellow(t.Warn), e)
		}
		defer fmt.Fprintf(a.Out, "%s posted %s\n", t.Green(t.OK), t.Plural(n, "new suggestion"))
	}
	if *asJSON {
		return a.json(res.Advice)
	}
	if res.AIError != nil {
		fmt.Fprintf(a.Err, "%s AI advice unavailable: %v %s\n", t.Yellow(t.Warn), res.AIError, t.Dim("(rule-based advice below)"))
	}
	printAdvice(a.Out, res.Advice)
	return nil
}

func orModel(m string) string {
	if m == "" {
		return ai.DefaultModel
	}
	return m
}

func printAdvice(out io.Writer, adv []advise.Advice) {
	if len(adv) == 0 {
		fmt.Fprintf(out, "%s nothing to suggest — nice and tidy\n", t.Green(t.OK))
		return
	}
	icon := map[string]string{advise.Release: t.Cyan("▲"), advise.Architecture: t.Blue("◇"), advise.Cost: t.Green("$"), advise.CI: t.Yellow("⚡")}
	names := map[string]string{advise.Release: "Release", advise.Cost: "Cost", advise.CI: "CI", advise.Architecture: "Architecture"}
	for _, k := range []string{advise.Release, advise.Cost, advise.CI, advise.Architecture} {
		var group []advise.Advice
		for _, x := range adv {
			if x.Kind == k {
				group = append(group, x)
			}
		}
		if len(group) == 0 {
			continue
		}
		t.Header(out, names[k])
		for _, x := range group {
			tag := ""
			if x.Source == "ai" {
				tag = t.Cyan(" AI")
			}
			fmt.Fprintf(out, "  %s %s%s %s\n", icon[k], t.Bold(x.Title), tag, t.Dim(x.Path))
			for _, l := range t.Wrap(x.Detail, 84) {
				fmt.Fprintf(out, "    %s\n", t.Dim(l))
			}
		}
	}
	fmt.Fprintln(out)
}

// runAuto is the background job: new conflicts every time, advice when due.
func (a *App) runAuto(w *core.Workspace, force bool) error {
	if !force && !auto.Enabled(w) {
		return nil
	}
	lock := filepath.Join(w.Repo.GitDir(), "keel", "auto.lock")
	_ = os.MkdirAll(filepath.Dir(lock), 0o755)
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		if st, serr := os.Stat(lock); serr == nil && time.Since(st.ModTime()) > 15*time.Minute {
			_ = os.Remove(lock) // stale lock from a crashed run
		}
		return nil // another run is in progress
	}
	f.Close()
	defer os.Remove(lock)
	msg, err := (&auto.Runner{W: w}).Run(context.Background(), force)
	logf, lerr := os.OpenFile(filepath.Join(w.Repo.GitDir(), "keel", "auto.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if lerr == nil {
		defer logf.Close()
		stamp := time.Now().UTC().Format(time.RFC3339)
		if msg != "" {
			fmt.Fprintf(logf, "%s %s\n", stamp, strings.ReplaceAll(msg, "\n", "\n"+stamp+" "))
		}
		if err != nil {
			fmt.Fprintf(logf, "%s error: %v\n", stamp, err)
		}
	}
	return err
}

func (a *App) cmdAuto(args []string) error {
	fs := a.flags("auto")
	force := fs.Bool("now", false, "run advice now even if not due")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	return a.runAuto(w, *force)
}

// ---- why / log ---------------------------------------------------------------

func (a *App) cmdWhy(args []string) error {
	fs := a.flags("why")
	asJSON := fs.Bool("json", false, "JSON output")
	pos, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 {
		return errors.New("usage: keel why <file[:line]> | <commit>")
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	target := pos[0]
	var shas []string
	file, line := target, 0
	if i := strings.LastIndex(target, ":"); i > 0 {
		if n, err := strconv.Atoi(target[i+1:]); err == nil {
			file, line = target[:i], n
		}
	}
	if _, err := os.Stat(filepath.Join(w.Repo.Dir, file)); err == nil {
		if line > 0 {
			out, err := w.Repo.Run("blame", "--porcelain", "-L", fmt.Sprintf("%d,%d", line, line), "--", file)
			if err != nil {
				return err
			}
			shas = []string{strings.Fields(out)[0]}
		} else {
			out, err := w.Repo.Run("log", "-n5", "--format=%H", "--", file)
			if err != nil {
				return err
			}
			shas = gitx.Lines(out)
		}
	} else if w.Repo.Exists(target) {
		sha, _ := w.Repo.Run("rev-parse", target)
		shas = []string{sha}
	} else {
		return fmt.Errorf("%s: not a file or commit", target)
	}
	type why struct {
		Commit intent.Commit  `json:"commit"`
		Intent *intent.Intent `json:"intent,omitempty"`
	}
	var res []why
	for _, sha := range shas {
		if strings.Trim(sha, "0") == "" {
			continue // uncommitted line
		}
		cs, err := w.Store.Log(sha, 1)
		if err != nil || len(cs) == 0 {
			continue
		}
		y := why{Commit: cs[0]}
		if id := cs[0].Intent; id != "" {
			if in, err := w.Store.Load(id); err == nil {
				y.Intent = in
			} else {
				for _, in := range w.Store.ListAt(sha) {
					if in.ID == id {
						y.Intent = in
					}
				}
			}
		}
		res = append(res, y)
	}
	if *asJSON {
		return a.json(res)
	}
	if len(res) == 0 {
		fmt.Fprintln(a.Out, t.Dim("not committed yet"))
		return nil
	}
	for i, y := range res {
		if i > 0 {
			fmt.Fprintln(a.Out)
		}
		c := y.Commit
		fmt.Fprintf(a.Out, "%s %s %s\n", t.Yellow(c.SHA[:7]), t.Bold(c.Subject), t.Dim(c.Author+" · "+c.When))
		if y.Intent != nil {
			t.Row(a.Out, "intent", y.Intent.Title+" "+t.Dim(y.Intent.ID))
			if y.Intent.Prompt != "" {
				t.Row(a.Out, "prompt", t.Cyan("“"+t.Trunc(y.Intent.Prompt, 80)+"”"))
			}
			if len(y.Intent.Context) > 0 {
				t.Row(a.Out, "context", strings.Join(y.Intent.Context, ", "))
			}
		}
		if c.Prompt != "" && (y.Intent == nil || c.Prompt != y.Intent.Prompt) {
			t.Row(a.Out, "step", t.Cyan("“"+t.Trunc(c.Prompt, 80)+"”"))
		}
		agent := c.Agent
		if agent == "" && y.Intent != nil {
			agent = y.Intent.Agent
		}
		if agent != "" {
			t.Row(a.Out, "by", agent)
		}
		if y.Intent == nil && c.Prompt == "" {
			t.Row(a.Out, "intent", t.Dim("none recorded"))
		}
	}
	return nil
}

func (a *App) cmdLog(args []string) error {
	fs := a.flags("log")
	n := fs.Int("n", 15, "number of commits")
	asJSON := fs.Bool("json", false, "JSON output")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	cs, err := w.Store.Log("HEAD", *n)
	if err != nil {
		return err
	}
	if *asJSON {
		return a.json(cs)
	}
	titles := map[string]string{}
	if ins, err := w.Store.List(); err == nil {
		for _, in := range ins {
			titles[in.ID] = in.Title
		}
	}
	for _, c := range cs {
		fmt.Fprintf(a.Out, "%s %s %s\n", t.Yellow(c.SHA[:7]), c.Subject, t.Dim(c.Author+" · "+c.When))
		if c.Intent != "" {
			title := titles[c.Intent]
			if title == "" {
				title = c.Intent
			}
			fmt.Fprintf(a.Out, "        %s %s\n", t.Blue("◆"), t.Dim(title))
		}
		if c.Prompt != "" {
			fmt.Fprintf(a.Out, "        %s\n", t.Cyan("“"+t.Trunc(c.Prompt, 70)+"”"))
		}
	}
	return nil
}

// ---- sync / ui ---------------------------------------------------------------

func (a *App) cmdSync(args []string) error {
	fs := a.flags("sync")
	push := fs.Bool("push", false, "also push your prompt notes")
	remote := fs.String("remote", "origin", "remote name")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	spec := "+" + intent.NotesRef + ":" + intent.NotesRef
	if _, err := w.Repo.Run("fetch", "--prune", "--quiet", *remote); err != nil {
		return err
	}
	// notes may not exist on the remote yet
	_, _ = w.Repo.Run("fetch", "--quiet", *remote, strings.Replace(spec, intent.NotesRef+":", intent.NotesRef+":refs/notes/keel-remote", 1))
	if w.Repo.Exists("refs/notes/keel-remote") {
		_, _ = w.Repo.Run("notes", "--ref", intent.NotesRef, "merge", "-s", "union", "refs/notes/keel-remote")
	}
	fmt.Fprintf(a.Out, "%s fetched %s\n", t.Green(t.OK), *remote)
	if *push {
		if _, err := w.Repo.Run("push", "--quiet", *remote, intent.NotesRef); err != nil {
			return err
		}
		fmt.Fprintf(a.Out, "%s pushed prompt notes\n", t.Green(t.OK))
	}
	return nil
}

func (a *App) cmdUI(args []string) error {
	fs := a.flags("ui")
	addr := fs.String("addr", "127.0.0.1:7878", "listen address")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	w, err := a.ws()
	if err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "%s keel dashboard on %s\n", t.Green("●"), t.Cyan("http://"+*addr))
	return ui.Serve(*addr, w)
}

func plural(n int, word string) string { return t.Plural(n, word) }

func (a *App) cmdVersion(args []string) error {
	fmt.Fprintln(a.Out, "keel", Version)
	if modules.Full() {
		fmt.Fprintf(a.Out, "%s\n", t.Dim("full build: every integration included"))
		return nil
	}
	present := modules.Present()
	if len(present) == 0 {
		fmt.Fprintf(a.Out, "%s\n", t.Dim("lean build: core only"))
	} else {
		fmt.Fprintf(a.Out, "%s %s\n", t.Dim("lean build with:"), strings.Join(present, ", "))
	}
	fmt.Fprintf(a.Out, "%s %s\n", t.Dim("build tags:"), modules.CurrentTags())
	return nil
}

func (a *App) cmdSetup(args []string) error {
	return setup.Main("keel setup", args, a.In, a.Out, a.Err)
}
