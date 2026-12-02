package setup

import (
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/venkymullapudi/keel/internal/modules"
)

// Main parses flags shared by `keel-setup` and `keel setup` and runs.
func Main(name string, args []string, in io.Reader, out, errOut io.Writer) error {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	mods := fs.String("modules", "", "comma-separated module ids to include, non-interactive (see --list)")
	all := fs.Bool("all", false, "full build with every integration")
	yes := fs.Bool("yes", false, "accept what was detected in this repo without asking")
	printOnly := fs.Bool("print", false, "print the build command instead of running it")
	version := fs.String("version", "latest", "keel version to install")
	source := fs.String("source", "", "build from a local keel checkout instead of downloading")
	noConfig := fs.Bool("no-config", false, "don't write a starter .keel/config.json")
	list := fs.Bool("list", false, "list module ids and exit")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *list {
		group := ""
		for _, m := range modules.Catalog {
			if m.Group != group {
				group = m.Group
				fmt.Fprintf(out, "\n%s\n", group)
			}
			fmt.Fprintf(out, "  %-15s %-28s %s\n", m.ID, m.Name, m.Note)
		}
		return nil
	}
	o := Options{All: *all, Yes: *yes, PrintCmd: *printOnly, Version: *version, Source: *source,
		Config: !*noConfig, In: in, Out: out}
	if *mods != "" {
		o.Modules = []string{}
		for _, m := range strings.Split(*mods, ",") {
			if m = strings.TrimSpace(m); m != "" {
				o.Modules = append(o.Modules, m)
			}
		}
	}
	// inside a git repo: detect its tools and write its config; elsewhere just build
	if top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output(); err == nil {
		o.Dir = strings.TrimSpace(string(top))
	}
	return Run(o)
}
