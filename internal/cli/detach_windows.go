//go:build windows

package cli

import (
	"os"
	"os/exec"
	"strings"
)

func detach(dir string, args ...string) {
	self, err := os.Executable()
	if err != nil || strings.HasSuffix(self, ".test") || strings.HasSuffix(self, ".test.exe") {
		return // never fork a test binary
	}
	cmd := exec.Command(self, args...)
	cmd.Dir = dir
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}
