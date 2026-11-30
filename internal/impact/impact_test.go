package impact_test

import (
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/impact"
	"github.com/venkymullapudi/keel/internal/testutil"
)

func goRepo(t *testing.T) *testutil.Repo {
	tr := testutil.New(t)
	tr.Write("go.mod", "module example.com/m\n\ngo 1.22\n")
	tr.Write("core/core.go", "package core\n\nfunc F() int { return 1 }\n")
	tr.Write("core/core_test.go", "package core\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {}\n")
	tr.Write("api/api.go", "package api\n\nimport \"example.com/m/core\"\n\nfunc G() int { return core.F() }\n")
	tr.Write("api/api_test.go", "package api\n\nimport \"testing\"\n\nfunc TestG(t *testing.T) {}\n")
	tr.Write("web/web.go", "package web\n\nfunc H() {}\n")
	tr.Write("web/web_test.go", "package web\n\nimport \"testing\"\n\nfunc TestH(t *testing.T) {}\n")
	tr.Write("tools/tools.go", "package tools\n")
	return tr
}

func TestGoSelectsReverseDeps(t *testing.T) {
	tr := goRepo(t)
	s, err := impact.Select(tr.Dir, []string{"core/core.go"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Strategy != "go-packages" || s.Total != 3 {
		t.Fatalf("bad selection meta: %+v", s)
	}
	got := strings.Join(s.Selected, ",")
	if got != "example.com/m/api,example.com/m/core" {
		t.Fatalf("selected %s", got)
	}
	if s.Saved() < 0.33 || s.Saved() > 0.34 {
		t.Fatalf("saved = %v", s.Saved())
	}
	if cmd := impact.Command(tr.Dir, s, "", ""); cmd != "go test example.com/m/api example.com/m/core" {
		t.Fatalf("cmd = %q", cmd)
	}
}

func TestGoLeafChange(t *testing.T) {
	tr := goRepo(t)
	s, _ := impact.Select(tr.Dir, []string{"web/web.go", "README.md"})
	if strings.Join(s.Selected, ",") != "example.com/m/web" {
		t.Fatalf("selected %v", s.Selected)
	}
}

func TestGoModRunsAll(t *testing.T) {
	tr := goRepo(t)
	s, _ := impact.Select(tr.Dir, []string{"go.mod"})
	if !s.RunAll || len(s.Selected) != 3 {
		t.Fatalf("want all: %+v", s)
	}
}

func TestHeuristicJS(t *testing.T) {
	tr := testutil.New(t)
	tr.Write("package.json", `{"devDependencies":{"vitest":"1"}}`)
	tr.Write("src/cart.ts", "export const cart = 1\n")
	tr.Write("src/cart.test.ts", "import { cart } from './cart'\n")
	tr.Write("src/user.ts", "export const user = 1\n")
	tr.Write("src/user.test.ts", "import { user } from './user'\n")
	tr.Write("src/checkout.test.ts", "import { cart } from './cart'\n")
	tr.Write("node_modules/x/x.test.js", "ignored\n")
	s, _ := impact.Select(tr.Dir, []string{"src/cart.ts"})
	if s.Strategy != "heuristic" || s.Total != 3 {
		t.Fatalf("meta: %+v", s)
	}
	if strings.Join(s.Selected, ",") != "src/cart.test.ts,src/checkout.test.ts" {
		t.Fatalf("selected %v", s.Selected)
	}
	if cmd := impact.Command(tr.Dir, s, "", ""); !strings.HasPrefix(cmd, "npx vitest run ") {
		t.Fatalf("cmd %q", cmd)
	}
	all, _ := impact.Select(tr.Dir, []string{"package.json"})
	if !all.RunAll {
		t.Fatal("package.json should run all")
	}
}

func TestHeuristicPython(t *testing.T) {
	tr := testutil.New(t)
	tr.Write("app/billing.py", "x = 1\n")
	tr.Write("tests/test_billing.py", "from app.billing import x\n")
	tr.Write("tests/test_other.py", "import os\n")
	s, _ := impact.Select(tr.Dir, []string{"app/billing.py"})
	if strings.Join(s.Selected, ",") != "tests/test_billing.py" {
		t.Fatalf("selected %v", s.Selected)
	}
	if cmd := impact.Command(tr.Dir, s, "", ""); cmd != "python -m pytest tests/test_billing.py" {
		t.Fatalf("cmd %q", cmd)
	}
	if cmd := impact.Command(tr.Dir, s, "make test FILES='{files}'", ""); cmd != "make test FILES='tests/test_billing.py'" {
		t.Fatalf("override %q", cmd)
	}
}

func TestIsTest(t *testing.T) {
	for p, want := range map[string]bool{
		"a_test.go": true, "x/test_a.py": true, "a.spec.ts": true, "a.test.jsx": true,
		"src/__tests__/a.js": true, "spec/a_spec.rb": true, "a.go": false, "testing.py": false,
	} {
		if impact.IsTest(p) != want {
			t.Errorf("IsTest(%q) != %v", p, want)
		}
	}
}
