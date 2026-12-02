//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// detach starts `keel <args>` in its own session so a git hook returns at once.
func detach(dir string, args ...string) {
	self, err := os.Executable()
	if err != nil || strings.HasSuffix(self, ".test") || strings.HasSuffix(self, ".test.exe") {
		return // never fork a test binary
	}
	cmd := exec.Command(self, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "NO_COLOR=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}
