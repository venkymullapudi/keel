//go:build keel_lean

// Package leantest checks a lean build (go test -tags keel_lean,…): modules
// that weren't picked are absent, and asking for them gives a clear error.
package leantest

import (
	"context"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/ai"
	"github.com/venkymullapudi/keel/internal/deploy"
	"github.com/venkymullapudi/keel/internal/hosts"
	"github.com/venkymullapudi/keel/internal/modules"
	"github.com/venkymullapudi/keel/internal/notify"
	"github.com/venkymullapudi/keel/internal/secrets"
)

func TestMissingModulesExplainThemselves(t *testing.T) {
	ctx := context.Background()
	if !modules.Has("slack") || modules.Has("vault") {
		t.Skip("run with -tags keel_lean,keel_slack to exercise this test")
	}
	r := secrets.New(t.TempDir())
	if _, err := r.Resolve(ctx, "vault://secret/data/x#k"); err == nil || !strings.Contains(err.Error(), "keel setup") {
		t.Errorf("vault ref in a build without vault: %v", err)
	}
	if v, err := r.Resolve(ctx, "plain-value"); v != "plain-value" || err != nil {
		t.Errorf("plain values must still pass through: %q %v", v, err)
	}
	_, _, err := deploy.Build(ctx, deploy.Config{Driver: &deploy.Spec{Type: "istio", With: map[string]string{"virtualservice": "x"}}}, r)
	if err == nil || !strings.Contains(err.Error(), "keel setup") {
		t.Errorf("istio driver: %v", err)
	}
	if _, _, err := deploy.Build(ctx, deploy.Config{Deploy: "true"}, r); err != nil {
		t.Errorf("exec driver is always present: %v", err)
	}
	remote, _ := hosts.ParseRemote("git@github.com:a/b.git")
	c, _ := hosts.New(remote, "", "", "tok")
	if _, err := c.CreatePR(ctx, hosts.PR{}); err == nil || !strings.Contains(err.Error(), "GitHub") {
		t.Errorf("github host: %v", err)
	}
	if err := notify.Validate(notify.Target{Type: "teams"}); err == nil || !strings.Contains(err.Error(), "Microsoft Teams") {
		t.Errorf("teams: %v", err)
	}
	if err := notify.Validate(notify.Target{Type: "slack"}); err != nil {
		t.Errorf("slack was compiled in: %v", err)
	}
	if _, err := ai.New(ai.Config{Enabled: true}, ""); err == nil || !strings.Contains(err.Error(), "Claude") {
		t.Errorf("ai: %v", err)
	}
	if got := modules.CurrentTags(); got != "keel_lean,keel_slack" {
		t.Errorf("tags %q", got)
	}
}
