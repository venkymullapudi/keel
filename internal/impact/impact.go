// Package impact picks the tests a change can actually affect, so CI runs a
// fraction of the suite instead of all of it.
package impact

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Selection is the set of tests to run for a change.
type Selection struct {
	Strategy string            `json:"strategy"` // "go-packages" | "heuristic" | "none"
	Total    int               `json:"total"`    // test units in the repo
	Selected []string          `json:"selected"` // packages or test files
	Reasons  map[string]string `json:"reasons"`  // unit -> why it was picked
	RunAll   bool              `json:"run_all"`  // change too broad to narrow
	Why      string            `json:"why,omitempty"`
}

// Saved is the fraction of the suite skipped (0..1).
func (s *Selection) Saved() float64 {
	if s.Total == 0 || s.RunAll {
		return 0
	}
	return 1 - float64(len(s.Selected))/float64(s.Total)
}

// Select chooses tests in root for the changed repo-relative paths.
func Select(root string, changed []string) (*Selection, error) {
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
		if s, err := selectGo(root, changed); err == nil {
			return s, nil
		}
	}
	return selectHeuristic(root, changed)
}

// ---- Go: exact, via the package import graph -------------------------------

type goPkg struct {
	ImportPath string
	Dir        string
	Deps       []string
	Imports    []string
	TestImps   []string
	HasTests   bool
}

func listGo(root string) ([]goPkg, error) {
	cmd := exec.Command("go", "list", "-e", "-f",
		"{{.ImportPath}}\t{{.Dir}}\t{{join .Deps \" \"}}\t{{join .TestImports \" \"}} {{join .XTestImports \" \"}}\t{{len .TestGoFiles}}{{len .XTestGoFiles}}", "./...")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var pkgs []goPkg
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		p := strings.Split(l, "\t")
		if len(p) < 5 {
			continue
		}
		pkgs = append(pkgs, goPkg{
			ImportPath: p[0], Dir: p[1], Deps: strings.Fields(p[2]), TestImps: strings.Fields(p[3]),
			HasTests: strings.Trim(p[4], "0") != "",
		})
	}
	return pkgs, nil
}

func selectGo(root string, changed []string) (*Selection, error) {
	pkgs, err := listGo(root)
	if err != nil {
		return nil, err
	}
	abs, _ := filepath.Abs(root)
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		abs = r
	}
	byDir := map[string]string{}
	byPath := map[string]goPkg{}
	for _, p := range pkgs {
		d := p.Dir
		if r, err := filepath.EvalSymlinks(d); err == nil {
			d = r
		}
		if rel, err := filepath.Rel(abs, d); err == nil {
			byDir[filepath.ToSlash(rel)] = p.ImportPath
		}
		byPath[p.ImportPath] = p
	}
	s := &Selection{Strategy: "go-packages", Reasons: map[string]string{}}
	for _, p := range pkgs {
		if p.HasTests {
			s.Total++
		}
	}
	dirty := map[string]string{} // import path -> changed file
	for _, f := range changed {
		base := path.Base(f)
		if base == "go.mod" || base == "go.sum" {
			s.RunAll, s.Why = true, f+" changed: dependencies affect every package"
			break
		}
		if !strings.HasSuffix(f, ".go") && !isEmbeddedAsset(f) {
			continue
		}
		d := path.Dir(f)
		for d != "" {
			if ip, ok := byDir[d]; ok {
				dirty[ip] = f
				break
			}
			if !isEmbeddedAsset(f) || d == "." {
				break
			}
			d = path.Dir(d)
		}
	}
	for _, p := range pkgs {
		if !p.HasTests {
			continue
		}
		if s.RunAll {
			s.Selected = append(s.Selected, p.ImportPath)
			continue
		}
		if f, ok := dirty[p.ImportPath]; ok {
			s.Reasons[p.ImportPath] = "contains " + f
			s.Selected = append(s.Selected, p.ImportPath)
			continue
		}
		deps := map[string]bool{}
		for _, d := range p.Deps {
			deps[d] = true
		}
		for _, ti := range p.TestImps {
			deps[ti] = true
			for _, d := range byPath[ti].Deps {
				deps[d] = true
			}
		}
		for ip, f := range dirty {
			if deps[ip] {
				s.Reasons[p.ImportPath] = "depends on " + ip + " (" + f + ")"
				s.Selected = append(s.Selected, p.ImportPath)
				break
			}
		}
	}
	sort.Strings(s.Selected)
	return s, nil
}

// isEmbeddedAsset catches non-Go files compiled in via go:embed.
func isEmbeddedAsset(f string) bool {
	switch path.Ext(f) {
	case ".html", ".css", ".js", ".tmpl", ".sql", ".json", ".txt", ".svg":
		return true
	}
	return false
}

// ---- Everything else: naming + import heuristics ---------------------------

var testName = regexp.MustCompile(`(^test_.*\.py$)|(_test\.[a-z]+$)|(\.(test|spec)\.[a-z]+$)|(_spec\.rb$)`)

var skipDirs = map[string]bool{".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true, ".venv": true, "venv": true, "__pycache__": true, ".keel": true, "target": true}

// IsTest reports whether a path looks like a test file.
func IsTest(p string) bool {
	b := path.Base(p)
	if testName.MatchString(b) {
		return true
	}
	for _, seg := range strings.Split(path.Dir(p), "/") {
		if seg == "__tests__" {
			return true
		}
	}
	return false
}

var globalFiles = map[string]bool{
	"package.json": true, "package-lock.json": true, "pnpm-lock.yaml": true, "yarn.lock": true,
	"requirements.txt": true, "pyproject.toml": true, "poetry.lock": true, "setup.py": true, "conftest.py": true,
	"Gemfile": true, "Gemfile.lock": true, "tsconfig.json": true, "jest.config.js": true, "vitest.config.ts": true,
	"Cargo.toml": true, "Cargo.lock": true,
}

func stem(p string) string {
	b := path.Base(p)
	b = strings.TrimPrefix(b, "test_")
	for _, suf := range []string{".test", ".spec", "_test", "_spec"} {
		if i := strings.Index(b, suf+"."); i > 0 {
			return b[:i]
		}
	}
	if i := strings.Index(b, "."); i > 0 {
		b = b[:i]
	}
	return strings.TrimSuffix(b, "_test")
}

func selectHeuristic(root string, changed []string) (*Selection, error) {
	var tests []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if IsTest(rel) {
			tests = append(tests, rel)
		}
		return nil
	})
	s := &Selection{Strategy: "heuristic", Total: len(tests), Reasons: map[string]string{}}
	if len(tests) == 0 {
		s.Strategy = "none"
		return s, nil
	}
	pick := func(t, why string) {
		if _, ok := s.Reasons[t]; !ok {
			s.Reasons[t] = why
			s.Selected = append(s.Selected, t)
		}
	}
	contents := map[string]string{}
	read := func(t string) string {
		if c, ok := contents[t]; ok {
			return c
		}
		b, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(t)))
		contents[t] = string(b)
		return contents[t]
	}
	for _, f := range changed {
		if globalFiles[path.Base(f)] {
			s.RunAll, s.Why = true, f+" changed: affects the whole suite"
			s.Selected = append([]string(nil), tests...)
			sort.Strings(s.Selected)
			return s, nil
		}
		if IsTest(f) {
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err == nil {
				pick(f, "test changed")
			}
			continue
		}
		st := stem(f)
		if st == "" || st == "index" || st == "__init__" {
			st = path.Base(path.Dir(f))
		}
		imp := regexp.MustCompile(`(?m)(import|require|from)\b[^\n]*\b` + regexp.QuoteMeta(st) + `\b`)
		for _, t := range tests {
			if stem(t) == st {
				pick(t, "tests "+f)
			} else if imp.MatchString(read(t)) {
				pick(t, "imports "+st)
			}
		}
	}
	sort.Strings(s.Selected)
	return s, nil
}

// Command builds the shell command for a selection (nil when nothing to run).
func Command(root string, s *Selection, override, all string) string {
	if len(s.Selected) == 0 {
		return ""
	}
	files := strings.Join(s.Selected, " ")
	if s.RunAll && all != "" {
		return all
	}
	if override != "" {
		return strings.ReplaceAll(override, "{files}", files)
	}
	switch s.Strategy {
	case "go-packages":
		return "go test " + files
	case "heuristic":
		if b, err := os.ReadFile(filepath.Join(root, "package.json")); err == nil {
			switch pj := string(b); {
			case strings.Contains(pj, "vitest"):
				return "npx vitest run " + files
			case strings.Contains(pj, "jest"):
				return "npx jest " + files
			}
			return "node --test " + files
		}
		if strings.HasSuffix(s.Selected[0], ".py") {
			return "python -m pytest " + files
		}
		if strings.HasSuffix(s.Selected[0], ".rb") {
			return "bundle exec rspec " + files
		}
	}
	return ""
}
