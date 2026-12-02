//go:build !keel_lean

package auto_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/venkymullapudi/keel/internal/auto"
	"github.com/venkymullapudi/keel/internal/core"
	_ "github.com/venkymullapudi/keel/internal/llm" // registers the AI module
	"github.com/venkymullapudi/keel/internal/testutil"
)

type fakes struct {
	mu       sync.Mutex
	prompts  []string // user messages sent to Claude
	chat     []map[string]any
	reply    string
	claudeUp bool
}

func (f *fakes) start(t *testing.T) (claude, slack *httptest.Server) {
	claude = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.claudeUp {
			http.Error(w, `{"type":"error","error":{"type":"overloaded_error","message":"x"}}`, 529)
			return
		}
		var body struct {
			Messages []struct {
				Content []struct{ Text string } `json:"content"`
			} `json:"messages"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &body)
		f.mu.Lock()
		f.prompts = append(f.prompts, body.Messages[0].Content[0].Text)
		f.mu.Unlock()
		out, _ := json.Marshal(map[string]any{"id": "m", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
			"content": []map[string]any{{"type": "text", "text": f.reply}}, "stop_reason": "end_turn",
			"usage": map[string]int{"input_tokens": 1, "output_tokens": 1}})
		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
	}))
	slack = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &m)
		f.mu.Lock()
		f.chat = append(f.chat, m)
		f.mu.Unlock()
	}))
	t.Cleanup(claude.Close)
	t.Cleanup(slack.Close)
	return
}

func repo(t *testing.T, claudeURL, slackURL string) (*testutil.Repo, *core.Workspace) {
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("KEEL_TEST_AI_KEY", "sk-test")
	tr := testutil.New(t)
	tr.Write("Dockerfile", "FROM node:20\nCOPY . .\n")
	tr.Write(".github/workflows/ci.yml", "on: [pull_request]\njobs:\n  t:\n    steps:\n      - run: npm test\n        env:\n          NPM_TOKEN: ghp_abcdefghijklmnopqrstuvwxyz0123456789\n")
	tr.Write("src/app.js", "const SECRET_BUSINESS_LOGIC = 42\n")
	tr.Write(".keel/config.json", `{
	  "ai": {"enabled": true, "api_key": "env://KEEL_TEST_AI_KEY", "base_url": "`+claudeURL+`"},
	  "advise": {"interval": "1ns"},
	  "notify": [{"type": "slack", "url": "`+slackURL+`/hook"}]
	}`)
	tr.Commit("init")
	w, err := core.Open(tr.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return tr, w
}

const aiReply = `{"advice":[
 {"kind":"release","title":"Gate auth changes behind a 1% stage","detail":"Two of the last rollouts that touched auth/ rolled back.","path":".keel/config.json","impact":"high"},
 {"kind":"cost","title":"Use a multi-stage Docker build","detail":"duplicate of a rule finding","path":"Dockerfile","impact":"medium"}]}`

func TestAdviseMergesAIAndAnnouncesOnce(t *testing.T) {
	f := &fakes{reply: aiReply, claudeUp: true}
	claude, slack := f.start(t)
	_, w := repo(t, claude.URL, slack.URL)
	r := &auto.Runner{W: w}

	res, err := r.Advise(context.Background())
	if err != nil || res.AIError != nil {
		t.Fatal(err, res.AIError)
	}
	var ai, rules int
	for _, a := range res.Advice {
		if a.Source == "ai" {
			ai++
		} else {
			rules++
		}
	}
	if ai != 1 || rules == 0 || res.Advice[0].Title != "Gate auth changes behind a 1% stage" {
		t.Fatalf("merge: ai=%d rules=%d first=%q", ai, rules, res.Advice[0].Title)
	}

	// what Claude saw: CI config yes, secrets no, source no
	sent := f.prompts[0]
	if !strings.Contains(sent, "npm test") || !strings.Contains(sent, "Use a multi-stage Docker build") {
		t.Errorf("snapshot missing CI config or rule findings")
	}
	if strings.Contains(sent, "ghp_abcdef") || strings.Contains(sent, "SECRET_BUSINESS_LOGIC") {
		t.Errorf("snapshot leaked a secret or source code:\n%s", sent)
	}
	if c := auto.LoadCache(w); c == nil || c.Model != "claude-opus-5-5" || len(c.Advice) != len(res.Advice) {
		t.Errorf("cache %+v", c)
	}

	s := r.LoadState()
	n, errs := r.NotifyNew(context.Background(), s, res.Advice)
	if n != len(res.Advice) || len(errs) != 0 || len(f.chat) != 1 {
		t.Fatalf("first notify n=%d errs=%v chats=%d", n, errs, len(f.chat))
	}
	if !strings.Contains(f.chat[0]["text"].(string), "new suggestions") {
		t.Errorf("slack text %v", f.chat[0]["text"])
	}
	if n, _ := r.NotifyNew(context.Background(), s, res.Advice); n != 0 || len(f.chat) != 1 {
		t.Fatalf("same advice announced twice (n=%d)", n)
	}
}

func TestAIOutageFallsBackToRules(t *testing.T) {
	f := &fakes{claudeUp: false}
	claude, slack := f.start(t)
	_, w := repo(t, claude.URL, slack.URL)
	res, err := (&auto.Runner{W: w}).Advise(context.Background())
	if err != nil || res.AIError == nil || len(res.Advice) == 0 {
		t.Fatalf("want rules + AI error, got %v %+v", err, res)
	}
}

func TestBackgroundRunIsThrottled(t *testing.T) {
	f := &fakes{reply: `{"advice":[]}`, claudeUp: true}
	claude, slack := f.start(t)
	tr, w := repo(t, claude.URL, slack.URL)
	now := time.Now()
	r := &auto.Runner{W: w, Now: func() time.Time { return now }}

	if _, err := r.Run(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(f.prompts) != 1 {
		t.Fatalf("first run should advise, prompts=%d", len(f.prompts))
	}
	r.Run(context.Background(), false) // same HEAD: nothing to do
	if len(f.prompts) != 1 {
		t.Fatal("ran again without a new commit")
	}
	tr.Write("src/app.js", "changed\n")
	tr.Commit("next")
	w.Config.Advise.Interval = "1h"
	r.Run(context.Background(), false) // new commit, but interval not passed
	if len(f.prompts) != 1 {
		t.Fatal("ignored the interval")
	}
	now = now.Add(2 * time.Hour)
	r.Run(context.Background(), false)
	if len(f.prompts) != 2 {
		t.Fatal("did not run once due")
	}
}

func TestConflictsAnnouncedOnce(t *testing.T) {
	f := &fakes{claudeUp: true, reply: `{"advice":[]}`}
	claude, slack := f.start(t)
	tr, w := repo(t, claude.URL, slack.URL)
	tr.Git("checkout", "-q", "-b", "alice/x")
	tr.Write("src/app.js", "alice\n")
	tr.Commit("alice")
	tr.Git("checkout", "-q", "main")
	tr.Git("checkout", "-q", "-b", "me/y")
	tr.Write("src/app.js", "mine\n")
	r := &auto.Runner{W: w}
	s := r.LoadState()
	if n, errs := r.NotifyConflicts(context.Background(), s); n != 1 || len(errs) != 0 {
		t.Fatalf("n=%d errs=%v", n, errs)
	}
	if n, _ := r.NotifyConflicts(context.Background(), s); n != 0 {
		t.Fatal("conflict announced twice")
	}
	last := f.chat[len(f.chat)-1]
	if !strings.Contains(last["text"].(string), "conflicts with 1 in-flight change") {
		t.Errorf("chat %v", last)
	}
}

func TestShipHistoryAndExplain(t *testing.T) {
	f := &fakes{claudeUp: true, reply: "The new SSO branch returns 500 for users without a session; check auth/login.go."}
	claude, slack := f.start(t)
	_, w := repo(t, claude.URL, slack.URL)
	rec := auto.ShipRecord{Time: time.Now(), Branch: "me/sso", Risk: 53, Tier: "medium", Driver: "istio", Reached: 25, Result: "rolled_back", Error: "error rate 0.04 > 0.01"}
	why, err := auto.Explain(context.Background(), w, rec, []string{"critical paths (+12): auth/login.go"}, nil, "Add SSO", "support SSO")
	if err != nil || !strings.Contains(why, "SSO branch") {
		t.Fatalf("%q %v", why, err)
	}
	if p := f.prompts[0]; !strings.Contains(p, "error rate 0.04") || !strings.Contains(p, "support SSO") {
		t.Errorf("explain prompt missing evidence:\n%s", p)
	}
	auto.AppendShip(w, rec)
	auto.AppendShip(w, auto.ShipRecord{Branch: "later", Result: "done"})
	if got := auto.RecentShips(w, 5); len(got) != 2 || got[0].Branch != "later" {
		t.Fatalf("history %+v", got)
	}
	w.Config.AI.Enabled = false
	if why, err := auto.Explain(context.Background(), w, rec, nil, nil, "", ""); why != "" || err != nil {
		t.Fatalf("AI off should be silent: %q %v", why, err)
	}
	if _, err := os.Stat(filepath.Join(w.Repo.GitDir(), "keel", "ships.jsonl")); err != nil {
		t.Fatal(err)
	}
}
