//go:build !keel_lean

package notify_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/venkymullapudi/keel/internal/notify"
	"github.com/venkymullapudi/keel/internal/secrets"
)

type inbox struct {
	mu   sync.Mutex
	got  map[string]map[string]any
	fail bool
}

func (b *inbox) server(t *testing.T) *httptest.Server {
	b.got = map[string]map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		json.Unmarshal(raw, &m)
		b.mu.Lock()
		b.got[r.URL.Path] = m
		b.mu.Unlock()
		if b.fail {
			http.Error(w, "invalid_token", 403)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

var ev = notify.Event{
	Kind: notify.Rollback, Severity: notify.Error, Title: "Rollout of “Add SSO” rolled back at 25%",
	Text: "Error rate 4.1% > 1%", Repo: "acme/shop", Branch: "venky/sso",
	Items: []notify.Item{{Title: "Likely cause", Detail: "new auth path returns 500 for SSO users", Tag: "AI"}},
}

func TestEveryProviderPayload(t *testing.T) {
	var b inbox
	srv := b.server(t)
	r := secrets.New(t.TempDir())
	r.Getenv = func(k string) string { return map[string]string{"SLACK_HOOK": srv.URL + "/slack"}[k] }
	targets := []notify.Target{
		{Type: "slack", URL: "env://SLACK_HOOK"},
		{Type: "teams", URL: srv.URL + "/teams"},
		{Type: "discord", URL: srv.URL + "/discord"},
		{Type: "google-chat", URL: srv.URL + "/gchat"},
		{Type: "mattermost", URL: srv.URL + "/mm"},
		{Type: "webhook", URL: srv.URL + "/hook"},
		{Type: "slack", URL: srv.URL + "/advice-only", On: []string{"advice"}},
	}
	if errs := notify.Send(context.Background(), targets, r, ev); len(errs) != 0 {
		t.Fatal(errs)
	}
	if _, ok := b.got["/advice-only"]; ok {
		t.Error("target subscribed to advice only got a rollback")
	}
	slack := b.got["/slack"]
	blocks, _ := slack["blocks"].([]any)
	if len(blocks) != 2 || !strings.Contains(slack["text"].(string), "rolled back") {
		t.Errorf("slack %v", slack)
	}
	sec := blocks[0].(map[string]any)["text"].(map[string]any)["text"].(string)
	if !strings.Contains(sec, "*Likely cause* [AI]") || !strings.Contains(sec, "_acme/shop · venky/sso_") {
		t.Errorf("slack mrkdwn %q", sec)
	}
	card := b.got["/teams"]["attachments"].([]any)[0].(map[string]any)
	if card["contentType"] != "application/vnd.microsoft.card.adaptive" {
		t.Errorf("teams %v", card)
	}
	embed := b.got["/discord"]["embeds"].([]any)[0].(map[string]any)
	if embed["color"].(float64) != 0xdc2626 || !strings.Contains(embed["description"].(string), "**Likely cause**") {
		t.Errorf("discord %v", embed)
	}
	if !strings.Contains(b.got["/gchat"]["text"].(string), "*Likely cause*") || !strings.Contains(b.got["/mm"]["text"].(string), "**Likely cause**") {
		t.Errorf("gchat/mm %v %v", b.got["/gchat"], b.got["/mm"])
	}
	if b.got["/hook"]["kind"] != "rollback" || b.got["/hook"]["repo"] != "acme/shop" {
		t.Errorf("webhook %v", b.got["/hook"])
	}
}

func TestDeliveryErrorsAreReportedNotFatal(t *testing.T) {
	b := inbox{fail: true}
	srv := b.server(t)
	r := secrets.New(t.TempDir())
	errs := notify.Send(context.Background(), []notify.Target{
		{Type: "slack", URL: srv.URL + "/x"},
		{Type: "slack", URL: "env://NOPE"},
		{Type: "carrier-pigeon", URL: "x"},
	}, r, ev)
	if len(errs) != 3 {
		t.Fatalf("errs %v", errs)
	}
	joined := errs[0].Error() + errs[1].Error() + errs[2].Error()
	for _, want := range []string{"403", "NOPE is not set", "unknown notify type"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in %s", want, joined)
		}
	}
}
