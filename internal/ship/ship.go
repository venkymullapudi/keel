// Package ship scores how risky a change is and turns that score into a
// staggered rollout: small, safe changes go out fast; risky ones bake longer
// at small percentages and wait for a human.
package ship

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/impact"
	"github.com/venkymullapudi/keel/internal/intent"
	"github.com/venkymullapudi/keel/internal/term"
)

// Factor is one contribution to the risk score.
type Factor struct {
	Name   string `json:"name"`
	Points int    `json:"points"`
	Detail string `json:"detail"`
}

// Risk is a 0-100 score with its explanation.
type Risk struct {
	Score   int      `json:"score"`
	Tier    string   `json:"tier"` // low | medium | high
	Factors []Factor `json:"factors"`
}

// Stage is one step of a rollout.
type Stage struct {
	Percent int           `json:"percent"`
	Bake    time.Duration `json:"bake"`
	Gate    bool          `json:"gate"` // wait for manual approval before this stage
}

// Plan is a full rollout.
type Plan struct {
	Risk   Risk    `json:"risk"`
	Stages []Stage `json:"stages"`
}

// Total is the wall-clock time the plan takes, excluding gates.
func (p Plan) Total() time.Duration {
	var d time.Duration
	for _, s := range p.Stages {
		d += s.Bake
	}
	return d
}

var critical = []string{
	"migrations/", "migrate/", "schema", "auth", "login", "session", "payment", "billing",
	"security", "crypto", "secrets", ".github/workflows/", "terraform/", "infra/", "k8s/", "helm/",
	"Dockerfile", "docker-compose",
}

var deps = map[string]bool{
	"go.mod": true, "go.sum": true, "package.json": true, "package-lock.json": true, "yarn.lock": true,
	"pnpm-lock.yaml": true, "requirements.txt": true, "poetry.lock": true, "pyproject.toml": true,
	"Gemfile.lock": true, "Cargo.lock": true,
}

// Input describes a change to score.
type Input struct {
	Files      []gitx.FileChange
	Collisions int // from radar
	Conflicts  int
	Intent     *intent.Intent
	Critical   []string // extra critical patterns from config
	TestsSaved float64
}

// Score computes risk for a change.
func Score(in Input) Risk {
	var r Risk
	add := func(name string, pts int, detail string) {
		if pts > 0 {
			r.Factors = append(r.Factors, Factor{name, pts, detail})
			r.Score += pts
		}
	}
	lines, src, tests := 0, 0, 0
	var crit, dep []string
	pats := append(append([]string{}, critical...), in.Critical...)
	for _, f := range in.Files {
		lines += f.Added + f.Deleted
		if impact.IsTest(f.Path) {
			tests++
			continue
		}
		if strings.HasPrefix(f.Path, ".keel/") || strings.HasSuffix(f.Path, ".md") {
			continue
		}
		src++
		if deps[path.Base(f.Path)] {
			dep = append(dep, f.Path)
			continue
		}
		lp := strings.ToLower(f.Path)
		for _, p := range pats {
			if strings.Contains(lp, strings.ToLower(p)) {
				crit = append(crit, f.Path)
				break
			}
		}
	}
	// size: log-scaled so 10 lines ≈ 6pts, 100 ≈ 12, 1000 ≈ 18, capped at 25
	if lines > 0 {
		add("size", min(25, int(math.Round(6*math.Log10(float64(lines)+1)))), term.Plural(lines, "line")+" changed")
	}
	if src > 3 {
		add("spread", min(15, (src-3)*2), term.Plural(src, "source file")+" touched")
	}
	if len(crit) > 0 {
		add("critical paths", min(30, 12+6*(len(crit)-1)), strings.Join(first(crit, 3), ", "))
	}
	if len(dep) > 0 {
		add("dependencies", 10, strings.Join(dep, ", "))
	}
	if src > 0 && tests == 0 {
		add("no tests", 12, "source changed without touching any test")
	}
	if in.Conflicts > 0 {
		add("conflicts", 15, term.Plural(in.Conflicts, "file")+" conflict with in-flight work")
	} else if in.Collisions > 0 {
		add("overlap", 6, term.Plural(in.Collisions, "file")+" overlap with in-flight work")
	}
	if in.Intent == nil && src > 0 {
		add("no intent", 5, "change has no recorded intent/prompt")
	}
	if r.Score > 100 {
		r.Score = 100
	}
	switch {
	case r.Score < 30:
		r.Tier = "low"
	case r.Score < 60:
		r.Tier = "medium"
	default:
		r.Tier = "high"
	}
	sort.SliceStable(r.Factors, func(i, j int) bool { return r.Factors[i].Points > r.Factors[j].Points })
	return r
}

func first(v []string, n int) []string {
	if len(v) > n {
		return append(v[:n:n], fmt.Sprintf("+%d more", len(v)-n))
	}
	return v
}

// PlanFor maps risk to a rollout. bakeScale lets demos/tests shrink waits.
func PlanFor(r Risk, bakeScale float64) Plan {
	m := func(d time.Duration) time.Duration { return time.Duration(float64(d) * bakeScale) }
	var st []Stage
	switch r.Tier {
	case "low":
		st = []Stage{{25, m(5 * time.Minute), false}, {100, 0, false}}
	case "medium":
		st = []Stage{{5, m(10 * time.Minute), false}, {25, m(15 * time.Minute), false}, {50, m(15 * time.Minute), false}, {100, 0, false}}
	default:
		st = []Stage{{1, m(30 * time.Minute), false}, {5, m(30 * time.Minute), true}, {25, m(30 * time.Minute), false}, {50, m(30 * time.Minute), true}, {100, 0, false}}
	}
	return Plan{Risk: r, Stages: st}
}

// Target is what a rollout drives: a deploy system that can move traffic to a
// percentage, report health, and roll back. See package deploy for drivers.
type Target interface {
	Deploy(ctx context.Context, percent, stage int) error
	Health(ctx context.Context, percent, stage int) error
	Rollback(ctx context.Context) error
}

// Hooks is a Target made of shell commands (KEEL_PERCENT and KEEL_STAGE are
// set for each). Empty commands are no-ops.
type Hooks struct {
	Deploy, Health, Rollback string
	Dir                      string
	Env                      []string // extra KEY=VALUE pairs (e.g. resolved secrets)
}

// HooksTarget adapts Hooks to Target.
func (h Hooks) Target() Target { return hooksTarget{h} }

type hooksTarget struct{ h Hooks }

func (t hooksTarget) run(ctx context.Context, c string, pct, stage int) error {
	if c == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", c)
	cmd.Dir = t.h.Dir
	cmd.Env = append(append(os.Environ(), t.h.Env...), fmt.Sprintf("KEEL_PERCENT=%d", pct), fmt.Sprintf("KEEL_STAGE=%d", stage))
	out, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return fmt.Errorf("`%s` failed: %w", c, err)
	}
	return nil
}

func (t hooksTarget) Deploy(ctx context.Context, pct, stage int) error {
	return t.run(ctx, t.h.Deploy, pct, stage)
}

func (t hooksTarget) Health(ctx context.Context, pct, stage int) error {
	return t.run(ctx, t.h.Health, pct, stage)
}

func (t hooksTarget) Rollback(ctx context.Context) error { return t.run(ctx, t.h.Rollback, 0, 0) }

// Event reports rollout progress.
type Event struct {
	Stage   int
	Percent int
	Kind    string // deploy | bake | healthy | unhealthy | gate | rollback | done
	Msg     string
}

// Execute runs the plan against t. approve is consulted at gates; poll is how
// often health is checked during a bake.
func Execute(ctx context.Context, p Plan, t Target, approve func(Stage) bool, poll time.Duration, emit func(Event)) error {
	rollback := func(i int, pct int, why error) error {
		emit(Event{i, pct, "unhealthy", why.Error()})
		if err := t.Rollback(ctx); err != nil {
			emit(Event{i, 0, "rollback", "rollback failed: " + err.Error()})
			return fmt.Errorf("rollback failed after %v: %w", why, err)
		}
		emit(Event{i, 0, "rollback", "rolled back to 0%"})
		return fmt.Errorf("stage %d (%d%%) unhealthy: %w", i+1, pct, why)
	}
	if poll <= 0 {
		poll = 10 * time.Second
	}
	for i, s := range p.Stages {
		if s.Gate {
			emit(Event{i, s.Percent, "gate", "waiting for approval"})
			if approve == nil || !approve(s) {
				return fmt.Errorf("rollout stopped at gate before %d%%", s.Percent)
			}
		}
		emit(Event{i, s.Percent, "deploy", fmt.Sprintf("deploying to %d%%", s.Percent)})
		if err := t.Deploy(ctx, s.Percent, i+1); err != nil {
			return rollback(i, s.Percent, err)
		}
		deadline := time.Now().Add(s.Bake)
		for {
			if err := t.Health(ctx, s.Percent, i+1); err != nil {
				return rollback(i, s.Percent, err)
			}
			left := time.Until(deadline)
			if left <= 0 {
				break
			}
			emit(Event{i, s.Percent, "bake", fmt.Sprintf("baking, %s left", left.Round(time.Second))})
			select {
			case <-ctx.Done():
				return rollback(i, s.Percent, ctx.Err())
			case <-time.After(min(poll, left)):
			}
		}
		emit(Event{i, s.Percent, "healthy", fmt.Sprintf("%d%% healthy", s.Percent)})
	}
	emit(Event{len(p.Stages) - 1, 100, "done", "fully rolled out"})
	return nil
}
