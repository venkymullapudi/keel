// Command keel-setup asks which tools your team uses and installs a keel
// binary containing only those integrations:
//
//	go run github.com/venkymullapudi/keel/cmd/keel-setup@latest
package main

import (
	"fmt"
	"os"

	"github.com/venkymullapudi/keel/internal/setup"
)

func main() {
	if err := setup.Main("keel-setup", os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "✕", err)
		os.Exit(1)
	}
}
