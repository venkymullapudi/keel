// Package testutil builds throwaway git repositories for tests.
package testutil

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Repo is a temp git repository.
type Repo struct {
	T   testing.TB
	Dir string
}

// New creates an empty repo on branch main with a test identity.
func New(t testing.TB) *Repo {
	t.Helper()
	dir := t.TempDir()
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	r := &Repo{T: t, Dir: dir}
	r.Git("init", "-q", "-b", "main")
	r.Git("config", "user.name", "Tester")
	r.Git("config", "user.email", "tester@example.com")
	r.Git("config", "commit.gpgsign", "false")
	return r
}

// Git runs git and returns trimmed stdout, failing the test on error.
func (r *Repo) Git(args ...string) string {
	r.T.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.Dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "KEEL_SKIP_HOOK=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.T.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// Write creates or replaces a file (parent dirs included).
func (r *Repo) Write(path, body string) {
	r.T.Helper()
	p := filepath.Join(r.Dir, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.T.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		r.T.Fatal(err)
	}
}

// Commit stages everything and commits.
func (r *Repo) Commit(msg string) string {
	r.T.Helper()
	r.Git("add", "-A")
	r.Git("commit", "-q", "-m", msg)
	return r.Git("rev-parse", "HEAD")
}

// Lines returns n numbered lines, e.g. "line 1\n...".
func Lines(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		b.WriteString("line ")
		b.WriteString(itoa(i))
		b.WriteString("\n")
	}
	return b.String()
}

// Replace returns body with line i (1-based) replaced.
func Replace(body string, i int, with string) string {
	ls := strings.Split(body, "\n")
	ls[i-1] = with
	return strings.Join(ls, "\n")
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var d []byte
	for i > 0 {
		d = append([]byte{byte('0' + i%10)}, d...)
		i /= 10
	}
	return string(d)
}

// FakeCLI installs an executable shell script called name in a temp bin dir,
// prepends that dir to PATH for the test, and returns a path to a log file
// that records each invocation's arguments (one line per call).
func FakeCLI(t testing.TB, name, script string) string {
	t.Helper()
	bin := filepath.Join(os.TempDir(), "keel-fakes-"+sanitize(t.Name()))
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(bin) })
	log := filepath.Join(bin, name+".log")
	body := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + shq(log) + "\n" + script + "\n"
	if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(os.Getenv("PATH"), bin+string(os.PathListSeparator)) {
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return log
}

// ReadLog returns the recorded invocations of a fake CLI.
func ReadLog(t testing.TB, log string) []string {
	t.Helper()
	b, _ := os.ReadFile(log)
	s := strings.TrimRight(string(b), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == ' ' {
			return '_'
		}
		return r
	}, s)
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
