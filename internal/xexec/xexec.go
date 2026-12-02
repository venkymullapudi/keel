// Package xexec runs vendor CLIs (vault, op, aws, gcloud, kubectl, …) without a
// shell, so values from config can never be interpreted as shell syntax.
package xexec

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Timeout bounds every CLI call.
var Timeout = 60 * time.Second

// ErrMissing is returned when the CLI is not installed.
var ErrMissing = errors.New("not installed")

// Run executes name with args and returns trimmed stdout. Errors include the
// CLI's stderr (never stdout, which may hold a secret).
func Run(ctx context.Context, env []string, name string, args ...string) (string, error) {
	if _, err := exec.LookPath(name); err != nil {
		return "", fmt.Errorf("%s: %w (install it or put it on PATH)", name, ErrMissing)
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if env != nil {
		cmd.Env = env
	}
	var so, se bytes.Buffer
	cmd.Stdout, cmd.Stderr = &so, &se
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(se.String())
		if len(msg) > 400 {
			msg = msg[:400] + "…"
		}
		if msg == "" {
			return "", fmt.Errorf("%s %s: %w", name, first(args), err)
		}
		return "", fmt.Errorf("%s %s: %w: %s", name, first(args), err, msg)
	}
	return strings.TrimRight(so.String(), "\r\n"), nil
}

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// Has reports whether a CLI is on PATH.
func Has(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
