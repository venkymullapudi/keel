// Package advise reads the repository's history and config and suggests
// architecture and infrastructure-cost improvements.
package advise

import (
	"bufio"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/impact"
)

// Kind groups advice.
const (
	Architecture = "architecture"
	Cost         = "cost"
	CI           = "ci"
	Release      = "release"
)

// Advice is one suggestion.
type Advice struct {
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Path   string `json:"path,omitempty"`
	Weight int    `json:"weight"`           // higher = more important
	Source string `json:"source,omitempty"` // "" = rules, "ai" = model suggestion
}

// Fingerprint identifies a suggestion across runs (for "only tell me once").
func (a Advice) Fingerprint() string {
	return strings.ToLower(a.Kind + "|" + a.Path + "|" + strings.Join(strings.Fields(a.Title), " "))
}

// Options tunes the analysis.
type Options struct {
	Commits   int // history depth for churn/coupling
	LargeFile int // lines
}

// Run analyses the repo.
func Run(repo *gitx.Repo, o Options) ([]Advice, error) {
	if o.Commits == 0 {
		o.Commits = 500
	}
	if o.LargeFile == 0 {
		o.LargeFile = 600
	}
	var out []Advice
	files := trackedFiles(repo)
	sizes := map[string]int{}
	for _, f := range files {
		if isSource(f) {
			sizes[f] = countLines(filepath.Join(repo.Dir, filepath.FromSlash(f)))
		}
	}
	churn, pairs := history(repo, o.Commits)

	// hotspots: big files that change often are where bugs and merge conflicts live
	type hs struct {
		f     string
		score int
	}
	var hot []hs
	for f, c := range churn {
		if n := sizes[f]; n > 0 && c >= 3 {
			hot = append(hot, hs{f, c * n})
		}
	}
	sort.Slice(hot, func(i, j int) bool { return hot[i].score > hot[j].score })
	reported := map[string]bool{}
	for i, h := range hot {
		if i == 3 {
			break
		}
		reported[h.f] = true
		out = append(out, Advice{Architecture, "Hotspot: split " + path.Base(h.f),
			fmt.Sprintf("%d lines, changed in %d of the last %d commits. Big files that change often attract merge conflicts and bugs; split it along the seams that change for different reasons.", sizes[h.f], churn[h.f], o.Commits),
			h.f, 60 - i*5, ""})
	}
	for f, n := range sizes {
		if n >= o.LargeFile && !reported[f] {
			out = append(out, Advice{Architecture, "Large file: " + path.Base(f),
				fmt.Sprintf("%d lines. Consider breaking it up before agents start editing it in parallel.", n), f, 30, ""})
		}
	}
	// change coupling across directories = hidden dependency
	type pr struct {
		a, b string
		n    int
	}
	var cp []pr
	for k, n := range pairs {
		ab := strings.SplitN(k, "\x00", 2)
		if n >= 4 && path.Dir(ab[0]) != path.Dir(ab[1]) && churn[ab[0]] > 0 && churn[ab[1]] > 0 {
			ratio := float64(n) / float64(min(churn[ab[0]], churn[ab[1]]))
			if ratio >= 0.7 {
				cp = append(cp, pr{ab[0], ab[1], n})
			}
		}
	}
	sort.Slice(cp, func(i, j int) bool { return cp[i].n > cp[j].n })
	for i, c := range cp {
		if i == 3 {
			break
		}
		out = append(out, Advice{Architecture, "Hidden coupling",
			fmt.Sprintf("%s and %s changed together %d times. They live in different modules but behave like one; move the shared concept into one place or add an explicit interface.", c.a, c.b, c.n),
			c.a, 45, ""})
	}

	out = append(out, dockerAdvice(repo, files)...)
	out = append(out, ciAdvice(repo, files)...)
	out = append(out, k8sAdvice(repo, files)...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Weight > out[j].Weight })
	return out, nil
}

func trackedFiles(repo *gitx.Repo) []string {
	out, err := repo.Run("ls-files")
	if err != nil {
		return nil
	}
	return gitx.Lines(out)
}

var srcExt = map[string]bool{".go": true, ".js": true, ".ts": true, ".tsx": true, ".jsx": true, ".py": true, ".rb": true, ".java": true, ".kt": true, ".rs": true, ".cs": true, ".php": true, ".swift": true, ".c": true, ".cc": true, ".cpp": true}

func isSource(f string) bool {
	return srcExt[path.Ext(f)] && !impact.IsTest(f) && !strings.Contains(f, "vendor/") && !strings.Contains(f, "node_modules/")
}

func countLines(p string) int {
	fh, err := os.Open(p)
	if err != nil {
		return 0
	}
	defer fh.Close()
	n := 0
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		n++
	}
	return n
}

func history(repo *gitx.Repo, n int) (map[string]int, map[string]int) {
	churn, pairs := map[string]int{}, map[string]int{}
	if !repo.HasCommits() {
		return churn, pairs
	}
	out, err := repo.Run("log", fmt.Sprintf("-n%d", n), "--no-merges", "--name-only", "--format=%x1e")
	if err != nil {
		return churn, pairs
	}
	for _, block := range strings.Split(out, "\x1e") {
		fs := gitx.Lines(block)
		var src []string
		for _, f := range fs {
			if isSource(f) {
				churn[f]++
				src = append(src, f)
			}
		}
		if len(src) > 20 { // sweeping refactors say nothing about coupling
			continue
		}
		sort.Strings(src)
		for i := range src {
			for j := i + 1; j < len(src); j++ {
				pairs[src[i]+"\x00"+src[j]]++
			}
		}
	}
	return churn, pairs
}

var fromRe = regexp.MustCompile(`(?im)^\s*FROM\s+(\S+)`)

func dockerAdvice(repo *gitx.Repo, files []string) []Advice {
	var out []Advice
	has := map[string]bool{}
	for _, f := range files {
		has[f] = true
	}
	for _, f := range files {
		b := path.Base(f)
		if b != "Dockerfile" && !strings.HasSuffix(b, ".Dockerfile") && !strings.HasPrefix(b, "Dockerfile.") {
			continue
		}
		body, _ := os.ReadFile(filepath.Join(repo.Dir, filepath.FromSlash(f)))
		s := string(body)
		froms := fromRe.FindAllStringSubmatch(s, -1)
		if len(froms) == 1 {
			out = append(out, Advice{Cost, "Use a multi-stage Docker build",
				"Single-stage image ships the compiler and build cache to production. A builder stage plus a slim/distroless runtime stage typically cuts image size 60-90%, which means cheaper registry storage, faster pulls and faster autoscaling.", f, 55, ""})
		}
		for i, m := range froms {
			img := strings.ToLower(m[1])
			// only the final stage ships; builder stages may be as fat as they like
			if fat(img) && i == len(froms)-1 {
				out = append(out, Advice{Cost, "Slim base image: " + m[1],
					"Full OS base images are hundreds of MB. Switch the runtime stage to a -slim, -alpine or distroless variant.", f, 40, ""})
				break
			}
			if strings.HasSuffix(img, ":latest") || !strings.Contains(img, ":") && !strings.Contains(img, "@") && img != "scratch" && !isStageRef(s, img) {
				out = append(out, Advice{CI, "Pin base image " + m[1],
					"Unpinned images make builds non-reproducible and bust the layer cache. Pin a version tag or digest.", f, 20, ""})
				break
			}
		}
		dir := path.Dir(f)
		di := ".dockerignore"
		if dir != "." {
			di = dir + "/.dockerignore"
		}
		if !has[di] && !has[".dockerignore"] {
			out = append(out, Advice{Cost, "Add a .dockerignore",
				"Without it the whole repo (including .git and node_modules) is sent as build context, slowing every build.", f, 25, ""})
		}
	}
	return out
}

func isStageRef(s, img string) bool {
	return regexp.MustCompile(`(?i)\bAS\s+` + regexp.QuoteMeta(img) + `\b`).MatchString(s)
}

func fat(img string) bool {
	if strings.Contains(img, "slim") || strings.Contains(img, "alpine") || strings.Contains(img, "distroless") {
		return false
	}
	for _, f := range []string{"ubuntu", "debian", "node:", "python:", "ruby:", "openjdk", "golang:", "centos", "fedora"} {
		if strings.HasPrefix(img, f) || img+":" == f {
			return true
		}
	}
	return img == "node" || img == "python" || img == "ruby" || img == "golang"
}

// ciSystem names the CI system a config file belongs to ("" if none).
func ciSystem(f string) string {
	base := path.Base(f)
	switch {
	case strings.HasPrefix(f, ".github/workflows/") && (strings.HasSuffix(f, ".yml") || strings.HasSuffix(f, ".yaml")):
		return "github"
	case f == ".gitlab-ci.yml":
		return "gitlab"
	case f == ".circleci/config.yml":
		return "circleci"
	case base == "Jenkinsfile" || strings.HasPrefix(base, "Jenkinsfile."):
		return "jenkins"
	case strings.HasPrefix(f, ".buildkite/") && (strings.HasSuffix(f, ".yml") || strings.HasSuffix(f, ".yaml")):
		return "buildkite"
	case strings.HasPrefix(base, "azure-pipelines") || strings.HasPrefix(f, ".azure-pipelines/"):
		return "azure"
	case f == "bitbucket-pipelines.yml":
		return "bitbucket"
	case f == ".drone.yml" || f == ".woodpecker.yml" || strings.HasPrefix(f, ".woodpecker/"):
		return "drone"
	}
	return ""
}

var runsTests = regexp.MustCompile(`(?m)(go test|npm (run )?test|yarn test|pnpm test|npx (jest|vitest)|pytest|rspec|cargo test|mvn (-\S+ )*test|gradle(w)? test|dotnet test)`)

func ciAdvice(repo *gitx.Repo, files []string) []Advice {
	var out []Advice
	for _, f := range files {
		sys := ciSystem(f)
		if sys == "" {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(repo.Dir, filepath.FromSlash(f)))
		s := string(b)
		if runsTests.MatchString(s) && !strings.Contains(s, "keel test") && !(sys == "github" && strings.Contains(s, "paths:")) {
			how := "`keel test --ci`"
			if sys == "github" {
				how = "`uses: venkymullapudi/keel@main` (or `keel test --ci`)"
			}
			out = append(out, Advice{CI, "Run only affected tests in CI",
				"This pipeline runs the full suite on every change. " + how + " runs only the tests a change can affect, usually a fraction of the suite. `keel ci show " + sys + "` prints a ready-made config.", f, 50, ""})
		}
		if sys != "github" {
			continue
		}
		usesSetup := regexp.MustCompile(`actions/setup-(node|python|go|java)`).MatchString(s)
		if usesSetup && !strings.Contains(s, "cache") {
			out = append(out, Advice{CI, "Cache dependencies in CI",
				"setup-* actions support `cache:`; without it every run re-downloads dependencies (minutes and egress cost per run).", f, 35, ""})
		}
		if !strings.Contains(s, "concurrency:") && strings.Contains(s, "pull_request") {
			out = append(out, Advice{Cost, "Cancel superseded CI runs",
				"Add `concurrency: {group: ${{ github.ref }}, cancel-in-progress: true}` so pushing again cancels the stale run instead of paying for both.", f, 30, ""})
		}
	}
	return out
}

func k8sAdvice(repo *gitx.Repo, files []string) []Advice {
	var out []Advice
	for _, f := range files {
		if !(strings.HasSuffix(f, ".yaml") || strings.HasSuffix(f, ".yml")) || strings.HasPrefix(f, ".github/") {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(repo.Dir, filepath.FromSlash(f)))
		s := string(b)
		if !strings.Contains(s, "kind: Deployment") {
			continue
		}
		if !strings.Contains(s, "resources:") {
			out = append(out, Advice{Cost, "Set resource requests/limits",
				"Deployment has no resource requests. The scheduler can't bin-pack pods, so clusters over-provision nodes. Set requests from observed p95 usage.", f, 45, ""})
		}
		if m := regexp.MustCompile(`replicas:\s*(\d+)`).FindStringSubmatch(s); m != nil && atoi(m[1]) >= 4 && !strings.Contains(s, "HorizontalPodAutoscaler") {
			out = append(out, Advice{Cost, "Autoscale instead of fixed replicas",
				"Fixed replica count of " + m[1] + " pays for peak capacity all day. A HorizontalPodAutoscaler scales down off-peak.", f, 40, ""})
		}
	}
	return out
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}
