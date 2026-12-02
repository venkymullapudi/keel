package llm_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/venkymullapudi/keel/internal/llm"
)

type seen struct {
	body   map[string]any
	beta   string
	apiKey string
}

func fakeClaude(t *testing.T, stop string, text string, status int, got *seen) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got.body)
		got.beta, got.apiKey = r.Header.Get("anthropic-beta"), r.Header.Get("x-api-key")
		if got.apiKey == "" { // some environments make the SDK send the key as a bearer token
			got.apiKey = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		w.Header().Set("Content-Type", "application/json")
		if status != 200 {
			w.WriteHeader(status)
			w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"bad key"}}`))
			return
		}
		reply, _ := json.Marshal(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
			"content":     []map[string]any{{"type": "text", "text": text}},
			"stop_reason": stop, "usage": map[string]int{"input_tokens": 10, "output_tokens": 10},
		})
		w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func client(t *testing.T, url string, cfg llm.Config) *llm.Client {
	cfg.Enabled, cfg.BaseURL = true, url
	c, err := llm.New(cfg, "sk-test-key")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAdviseRequestAndParse(t *testing.T) {
	var got seen
	srv := fakeClaude(t, "end_turn", `{"advice":[
		{"kind":"release","title":"Add a 1% canary stage for auth changes","detail":"Rollbacks last week all touched auth/.","path":".keel/config.json","impact":"high"},
		{"kind":"ci","title":"","detail":"empty title is dropped","path":"","impact":"low"}]}`, 200, &got)
	c := client(t, srv.URL, llm.Config{})
	out, err := c.Advise(context.Background(), "snapshot here")
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 || out[0].Kind != "release" || out[0].Impact != "high" {
		t.Fatalf("advice %+v", out)
	}
	b := got.body
	if b["model"] != "claude-opus-5-5" || got.apiKey != "sk-test-key" {
		t.Fatalf("model/key: %v %q", b["model"], got.apiKey)
	}
	if b["fallbacks"] != "default" || !strings.Contains(got.beta, "server-side-fallback-2026-07-01") {
		t.Fatalf("refusal fallbacks not requested: %v %q", b["fallbacks"], got.beta)
	}
	oc, _ := b["output_config"].(map[string]any)
	if oc["effort"] != "high" {
		t.Fatalf("effort %v", oc["effort"])
	}
	format, _ := oc["format"].(map[string]any)
	if format["type"] != "json_schema" || format["schema"] == nil {
		t.Fatalf("structured output not requested: %v", oc)
	}
	if _, ok := b["thinking"]; ok {
		t.Fatal("thinking must be left unset on this model")
	}
}

func TestExplainAndErrors(t *testing.T) {
	var got seen
	srv := fakeClaude(t, "end_turn", "  The 5xx spike started when 25% hit the new auth path.  ", 200, &got)
	c := client(t, srv.URL, llm.Config{Effort: "medium", Model: "claude-sonnet-5-5"})
	out, err := c.Explain(context.Background(), "report")
	if err != nil || out != "The 5xx spike started when 25% hit the new auth path." {
		t.Fatalf("%q %v", out, err)
	}
	if got.body["model"] != "claude-sonnet-5-5" || got.body["output_config"].(map[string]any)["format"] != nil {
		t.Fatalf("explain request %v", got.body)
	}

	for _, tc := range []struct {
		stop   string
		status int
		want   string
	}{
		{"refusal", 200, "declined"},
		{"max_tokens", 200, "cut off"},
		{"end_turn", 401, "not authorised"},
	} {
		srv := fakeClaude(t, tc.stop, "x", tc.status, &got)
		c := client(t, srv.URL, llm.Config{})
		if _, err := c.Explain(context.Background(), "r"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s/%d: %v", tc.stop, tc.status, err)
		}
	}
}

func TestConfig(t *testing.T) {
	if _, err := llm.New(llm.Config{}, ""); err != llm.ErrDisabled {
		t.Fatalf("disabled by default: %v", err)
	}
	if _, err := llm.New(llm.Config{Enabled: true, Effort: "turbo"}, ""); err == nil {
		t.Fatal("bad effort accepted")
	}
	c, err := llm.New(llm.Config{Enabled: true}, "")
	if err != nil || c.Model() != llm.DefaultModel || c.IncludeSource() {
		t.Fatalf("%v %v", c, err)
	}
}

func TestRedact(t *testing.T) {
	in := strings.Join([]string{
		"aws AKIAABCDEFGHIJKLMNOP here",
		"gh ghp_abcdefghijklmnopqrstuvwxyz123456",
		"slack https://hooks.slack.com/services/T000/B000/XXXX",
		"password: hunter2hunter2",
		"API_KEY=abcd1234efgh",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIE...\n-----END RSA PRIVATE KEY-----",
		`"token": "op://Engineering/GitHub/keel-token"`,
		"plain text stays",
	}, "\n")
	out := llm.Redact(in)
	for _, leak := range []string{"AKIAABCDEFGHIJKLMNOP", "ghp_abc", "hooks.slack.com", "hunter2", "abcd1234efgh", "MIIE"} {
		if strings.Contains(out, leak) {
			t.Errorf("leaked %q:\n%s", leak, out)
		}
	}
	if !strings.Contains(out, "password: [redacted]") || !strings.Contains(out, "plain text stays") || !strings.Contains(out, "op://Engineering") {
		t.Errorf("over/under redacted:\n%s", out)
	}
}
