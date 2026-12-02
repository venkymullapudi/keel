//go:build !keel_lean

package modules_test

import (
	"testing"

	"github.com/venkymullapudi/keel/internal/modules"

	// every package that registers modules
	_ "github.com/venkymullapudi/keel/internal/ci"
	_ "github.com/venkymullapudi/keel/internal/deploy"
	_ "github.com/venkymullapudi/keel/internal/hosts"
	_ "github.com/venkymullapudi/keel/internal/llm"
	_ "github.com/venkymullapudi/keel/internal/notify"
	_ "github.com/venkymullapudi/keel/internal/secrets"
)

func TestFullBuildRegistersEveryCatalogModule(t *testing.T) {
	for _, m := range modules.Catalog {
		if !modules.Has(m.ID) {
			t.Errorf("module %q is in the catalog but nothing registers it", m.ID)
		}
	}
	if !modules.Full() || modules.CurrentTags() != "" {
		t.Errorf("full build should report no tags, got %q", modules.CurrentTags())
	}
}

func TestTags(t *testing.T) {
	got := modules.Tags([]string{"slack", "azure-devops", "nope", "ai"})
	if got != "keel_lean,keel_ai,keel_azure_devops,keel_slack" {
		t.Fatal(got)
	}
	groups := map[string]bool{}
	for _, g := range modules.Groups {
		groups[g.ID] = true
	}
	for _, m := range modules.Catalog {
		if !groups[m.Group] {
			t.Errorf("%s has unknown group %s", m.ID, m.Group)
		}
	}
}
