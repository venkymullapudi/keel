package ship_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/intent"
	"github.com/venkymullapudi/keel/internal/ship"
)

func TestTiers(t *testing.T) {
	low := ship.Score(ship.Input{
		Files:  []gitx.FileChange{{Path: "web/button.go", Added: 3, Deleted: 1}, {Path: "web/button_test.go", Added: 5}},
		Intent: &intent.Intent{},
	})
	if low.Tier != "low" {
		t.Fatalf("want low, got %+v", low)
	}
	var many []gitx.FileChange
	for _, p := range []string{"db/migrations/004.sql", "auth/session.go", "billing/charge.go", "go.mod", "a.go", "b.go", "c.go", "d.go"} {
		many = append(many, gitx.FileChange{Path: p, Added: 200, Deleted: 50})
	}
	high := ship.Score(ship.Input{Files: many, Conflicts: 1})
	if high.Tier != "high" || high.Score > 100 {
		t.Fatalf("want high, got %+v", high)
	}
	names := []string{}
	for _, f := range high.Factors {
		names = append(names, f.Name)
	}
	for _, want := range []string{"critical paths", "dependencies", "no tests", "conflicts", "no intent"} {
		if !strings.Contains(strings.Join(names, ","), want) {
			t.Errorf("missing factor %q in %v", want, names)
		}
	}
	// custom critical patterns
	c := ship.Score(ship.Input{Files: []gitx.FileChange{{Path: "pricing/rules.go", Added: 1}}, Critical: []string{"pricing/"}, Intent: &intent.Intent{}})
	if c.Factors[0].Name != "critical paths" {
		t.Fatalf("custom critical not applied: %+v", c)
	}
}

func TestPlans(t *testing.T) {
	for tier, want := range map[string][]int{"low": {25, 100}, "medium": {5, 25, 50, 100}, "high": {1, 5, 25, 50, 100}} {
		p := ship.PlanFor(ship.Risk{Tier: tier}, 1)
		var got []int
		for _, s := range p.Stages {
			got = append(got, s.Percent)
		}
		if len(got) != len(want) || got[len(got)-1] != 100 || got[0] != want[0] {
			t.Errorf("%s plan = %v, want %v", tier, got, want)
		}
	}
	if ship.PlanFor(ship.Risk{Tier: "high"}, 1).Stages[1].Gate != true {
		t.Error("high risk should gate")
	}
	if d := ship.PlanFor(ship.Risk{Tier: "low"}, 0.5).Total(); d != 150*time.Second {
		t.Errorf("scaled total = %v", d)
	}
}

func TestExecuteRollsBackOnUnhealthy(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	h := ship.Hooks{Dir: dir,
		Deploy:   "echo deploy $KEEL_PERCENT >> " + log,
		Health:   "test $KEEL_PERCENT -lt 50",
		Rollback: "echo rollback >> " + log,
	}
	p := ship.PlanFor(ship.Risk{Tier: "medium"}, 0.0001)
	var kinds []string
	err := ship.Execute(context.Background(), p, h.Target(), nil, time.Millisecond, func(e ship.Event) { kinds = append(kinds, e.Kind) })
	if err == nil || !strings.Contains(err.Error(), "50%") {
		t.Fatalf("want failure at 50%%, got %v", err)
	}
	b, _ := os.ReadFile(log)
	if got := strings.TrimSpace(string(b)); got != "deploy 5\ndeploy 25\ndeploy 50\nrollback" {
		t.Fatalf("log:\n%s", got)
	}
	if kinds[len(kinds)-1] != "rollback" {
		t.Fatalf("events %v", kinds)
	}
}

func TestExecuteGates(t *testing.T) {
	p := ship.PlanFor(ship.Risk{Tier: "high"}, 0)
	err := ship.Execute(context.Background(), p, ship.Hooks{Deploy: "true"}.Target(), func(ship.Stage) bool { return false }, time.Millisecond, func(ship.Event) {})
	if err == nil || !strings.Contains(err.Error(), "gate") {
		t.Fatalf("want gate stop, got %v", err)
	}
	ok := ship.Execute(context.Background(), p, ship.Hooks{Deploy: "true"}.Target(), func(ship.Stage) bool { return true }, time.Millisecond, func(ship.Event) {})
	if ok != nil {
		t.Fatal(ok)
	}
}
