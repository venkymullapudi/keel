// Command keel is intent control for teams of humans and AI agents.
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/venkymullapudi/keel/internal/cli"
	"github.com/venkymullapudi/keel/internal/term"
)

func main() {
	dir, _ := os.Getwd()
	app := &cli.App{Dir: dir, Out: os.Stdout, Err: os.Stderr, In: os.Stdin}
	if err := app.Run(os.Args[1:]); err != nil {
		var ee cli.ExitError
		if errors.As(err, &ee) {
			os.Exit(ee.Code)
		}
		fmt.Fprintf(os.Stderr, "%s %v\n", term.Red(term.Bad), err)
		os.Exit(1)
	}
}
