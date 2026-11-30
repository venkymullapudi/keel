package intent_test

import (
	"testing"
	"time"

	"github.com/venkymullapudi/keel/internal/gitx"
	"github.com/venkymullapudi/keel/internal/intent"
	"github.com/venkymullapudi/keel/internal/testutil"
)

func TestMatchScope(t *testing.T) {
	cases := []struct {
		pat, path string
		want      bool
	}{
		{"auth/", "auth/login.go", true},
		{"auth/**", "auth/x/y.go", true},
		{"auth", "auth/login.go", true},
		{"auth", "authz/login.go", false},
		{"*.sql", "db/migrations/001.sql", true},
		{"api/*.go", "api/h.go", true},
		{"api/*.go", "api/v2/h.go", false},
		{"web/index.html", "web/index.html", true},
	}
	for _, c := range cases {
		if got := intent.MatchScope(c.pat, c.path); got != c.want {
			t.Errorf("MatchScope(%q, %q) = %v, want %v", c.pat, c.path, got, c.want)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	tr := testutil.New(t)
	tr.Write("README", "x\n")
	tr.Commit("init")
	r, _ := gitx.Open(tr.Dir)
	s := &intent.Store{Repo: r}

	in := &intent.Intent{ID: "k-abc123", Title: "Do it", Prompt: "please", Status: intent.Active, CreatedAt: time.Now()}
	if err := s.Save(in); err != nil {
		t.Fatal(err)
	}
	if err := s.SetActive(in.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.Active()
	if err != nil || got == nil || got.Prompt != "please" {
		t.Fatalf("active = %+v, %v", got, err)
	}
	if got, err := s.Load("abc"); err != nil || got.ID != "k-abc123" {
		t.Fatalf("prefix load = %+v, %v", got, err)
	}

	// committed intents are visible from other refs
	tr.Commit("intent")
	tr.Git("checkout", "-q", "-b", "elsewhere", "HEAD~1")
	if at := s.ListAt("main"); len(at) != 1 || at[0].Title != "Do it" {
		t.Fatalf("ListAt(main) = %+v", at)
	}

	// notes round-trip
	sha := tr.Git("rev-parse", "main")
	if err := s.AddStep(sha, intent.Step{Intent: in.ID, Prompt: "step one", Agent: "claude-code"}); err != nil {
		t.Fatal(err)
	}
	st := s.StepFor(sha)
	if st == nil || st.Prompt != "step one" || st.Agent != "claude-code" {
		t.Fatalf("step = %+v", st)
	}
	log, err := s.Log("main", 5)
	if err != nil || len(log) != 2 || log[0].Prompt != "step one" || log[0].Intent != in.ID {
		t.Fatalf("log = %+v, %v", log, err)
	}
	if err := s.SetActive(""); err != nil {
		t.Fatal(err)
	}
	if a, _ := s.Active(); a != nil {
		t.Fatal("active not cleared")
	}
}
