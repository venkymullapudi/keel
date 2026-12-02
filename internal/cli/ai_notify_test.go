//go:build !keel_lean

package cli_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	_ "github.com/venkymullapudi/keel/internal/llm" // AI module, as in the default build
)

func TestShipRollbackExplainedAndPosted(t *testing.T) {
	tr := integrationRepo(t)
	claude := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"m","type":"message","role":"assistant","model":"claude-opus-5-5","stop_reason":"end_turn",
		  "usage":{"input_tokens":1,"output_tokens":1},
		  "content":[{"type":"text","text":"Health checks failed once traffic reached 25%; the new code path most likely errors. Check the deploy log first."}]}`))
	}))
	defer claude.Close()
	var mu sync.Mutex
	var posts []string
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(b, &m)
		mu.Lock()
		posts = append(posts, string(b))
		mu.Unlock()
	}))
	defer chat.Close()
	t.Setenv("KEEL_NO_AUTO", "1")
	tr.Write(".keel/config.json", `{
	  "ai": {"enabled": true, "api_key": "sk-test", "base_url": "`+claude.URL+`"},
	  "notify": [{"type": "mattermost", "url": "`+chat.URL+`"}],
	  "ship": {"deploy": "echo $KEEL_PERCENT >> deploy.log", "health": "test $KEEL_PERCENT -lt 25", "rollback": "true"}}`)
	tr.Write("a.txt", "x\n")
	out, err := run(t, tr.Dir, "ship", "--exec", "--yes", "--bake-scale", "0.0001")
	if err == nil {
		t.Fatal("rollback should exit non-zero")
	}
	if !strings.Contains(out, "Likely cause") || !strings.Contains(out, "Check the deploy log first") {
		t.Fatalf("no AI explanation:\n%s", out)
	}
	b, _ := os.ReadFile(filepath.Join(tr.Dir, ".git/keel/ships.jsonl"))
	if !strings.Contains(string(b), `"result":"rolled_back"`) || !strings.Contains(string(b), `"reached":25`) {
		t.Fatalf("history: %s", b)
	}
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(posts, "\n")
	if !strings.Contains(all, "Rolling out") || !strings.Contains(all, "rolled back at 25%") || !strings.Contains(all, "Likely cause") {
		t.Fatalf("chat posts:\n%s", all)
	}
}

func TestAdviseNotifyCLI(t *testing.T) {
	tr := integrationRepo(t)
	t.Setenv("KEEL_NO_AUTO", "1")
	var n int
	var mu sync.Mutex
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { mu.Lock(); n++; mu.Unlock() }))
	defer chat.Close()
	tr.Write("Dockerfile", "FROM node:20\n")
	tr.Write(".keel/config.json", `{"notify":[{"type":"webhook","url":"`+chat.URL+`"}]}`)
	tr.Commit("docker")
	out := must(t, tr.Dir, "advise", "--notify")
	if !strings.Contains(out, "posted") || !strings.Contains(out, "multi-stage") {
		t.Fatalf("out: %s", out)
	}
	must(t, tr.Dir, "advise", "--notify")
	if n != 1 {
		t.Fatalf("webhook called %d times, want 1 (only new advice is posted)", n)
	}
}
