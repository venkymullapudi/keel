// Package llm adds Claude-powered judgement on top of Keel's rule-based
// analysis: release and architecture advice, and plain-language explanations
// of failed rollouts. It is off unless configured ("ai": {"enabled": true}),
// and by default it sees configuration, history and findings, not source code.
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/venkymullapudi/keel/internal/ai"
)

func init() {
	ai.Register(func(cfg ai.Config, apiKey string) (ai.Assistant, error) { return New(cfg, apiKey) })
}

// Config and Suggestion live in package ai so lean builds don't link the SDK.
type (
	Config     = ai.Config
	Suggestion = ai.Suggestion
)

// Redact is ai.Redact.
var Redact = ai.Redact

// DefaultModel is used unless config names another.
const DefaultModel = ai.DefaultModel

// Client calls Claude.
type Client struct {
	cfg     Config
	api     anthropic.Client
	Timeout time.Duration
}

// ErrDisabled is returned when AI is not configured.
var ErrDisabled = ai.ErrDisabled

// New builds a client; apiKey is the already-resolved key ("" = SDK default
// credential chain: ANTHROPIC_API_KEY, `ant auth login` profile, …).
func New(cfg Config, apiKey string) (*Client, error) {
	if !cfg.Enabled {
		return nil, ErrDisabled
	}
	if cfg.Model == "" {
		cfg.Model = DefaultModel
	}
	if cfg.Effort == "" {
		cfg.Effort = "high"
	}
	switch cfg.Effort {
	case "low", "medium", "high", "xhigh", "max":
	default:
		return nil, fmt.Errorf("ai.effort %q: want low, medium, high, xhigh or max", cfg.Effort)
	}
	opts := []option.RequestOption{option.WithMaxRetries(2)}
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	return &Client{cfg: cfg, api: anthropic.NewClient(opts...), Timeout: 3 * time.Minute}, nil
}

// Model returns the configured model id.
func (c *Client) Model() string { return c.cfg.Model }

// IncludeSource reports whether source may be sent.
func (c *Client) IncludeSource() bool { return c.cfg.IncludeSource }

// ask sends one request. With schema set, the reply is constrained to it.
func (c *Client) ask(ctx context.Context, system, user string, schema map[string]any) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	params := anthropic.BetaMessageNewParams{
		Model:     c.cfg.Model,
		MaxTokens: 16000,
		System:    []anthropic.BetaTextBlockParam{{Text: system}},
		Messages:  []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(anthropic.NewBetaTextBlock(user))},
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffort(c.cfg.Effort),
		},
		// if a safety classifier declines, let the API re-serve the request
		// on a fallback model instead of returning nothing
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
	}
	if schema != nil {
		params.OutputConfig.Format = anthropic.BetaJSONOutputFormatParam{Schema: schema}
	}
	msg, err := c.api.Beta.Messages.New(ctx, params)
	if err != nil {
		var apiErr *anthropic.Error
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case 401, 403:
				return "", fmt.Errorf("claude: not authorised (%d) — check ai.api_key or ANTHROPIC_API_KEY", apiErr.StatusCode)
			case 429:
				return "", fmt.Errorf("claude: rate limited, try again later")
			}
			return "", fmt.Errorf("claude: HTTP %d", apiErr.StatusCode)
		}
		return "", fmt.Errorf("claude: %w", err)
	}
	switch msg.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return "", errors.New("claude declined this request")
	case anthropic.BetaStopReasonMaxTokens:
		return "", errors.New("claude's answer was cut off (max tokens)")
	}
	var out strings.Builder
	for _, b := range msg.Content {
		if t, ok := b.AsAny().(anthropic.BetaTextBlock); ok {
			out.WriteString(t.Text)
		}
	}
	if out.Len() == 0 {
		return "", errors.New("claude returned no text")
	}
	return out.String(), nil
}

// ---- advice ------------------------------------------------------------------

var adviceSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"advice": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":   map[string]any{"type": "string", "enum": []string{"release", "ci", "cost", "architecture"}},
					"title":  map[string]any{"type": "string"},
					"detail": map[string]any{"type": "string"},
					"path":   map[string]any{"type": "string"},
					"impact": map[string]any{"type": "string", "enum": []string{"high", "medium", "low"}},
				},
				"required":             []string{"kind", "title", "detail", "path", "impact"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []string{"advice"},
	"additionalProperties": false,
}

const adviseSystem = `You review how a software team builds, tests and releases code, and suggest the changes that would most improve it.

You get a snapshot of one repository: its layout, CI and deployment configuration, the release tool's settings, recent rollout history, change hotspots, and findings already produced by a rule-based checker. Use all of it.

Give at most 8 suggestions, most valuable first. Each one must be specific to this repository: name the file it concerns (or "" if none), say what to change and why it matters here. Prefer changes to the release process ("release" - rollout stages, health checks, rollback safety, deploy frequency, flaky or slow pipelines), CI speed and cost ("ci"), infrastructure cost ("cost"), and code structure that causes merge conflicts or risky releases ("architecture").

Do not repeat a rule-based finding unless you add something it misses; never restate it in other words. Do not give generic advice that would apply to any repository. If the snapshot shows nothing worth changing, return an empty list.`

// Advise asks Claude for suggestions given a repository snapshot.
func (c *Client) Advise(ctx context.Context, snapshot string) ([]Suggestion, error) {
	out, err := c.ask(ctx, adviseSystem, snapshot, adviceSchema)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Advice []Suggestion `json:"advice"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return nil, fmt.Errorf("claude: unexpected reply format")
	}
	var keep []Suggestion
	for _, s := range doc.Advice {
		if strings.TrimSpace(s.Title) != "" && strings.TrimSpace(s.Detail) != "" {
			keep = append(keep, s)
		}
	}
	return keep, nil
}

// ---- rollback explanations ---------------------------------------------------

const explainSystem = `A staged rollout was rolled back automatically. Explain to the engineers what most likely went wrong and what to check first.

Write at most 5 short sentences of plain text, no headings or lists. Start with the most likely cause, grounded in the evidence given (failing stage, health-check output, risk factors, changed files). Say how confident you are. End with the single most useful next step. If the evidence is too thin to say, say so plainly.`

// Explain describes a failed rollout in plain language.
func (c *Client) Explain(ctx context.Context, report string) (string, error) {
	out, err := c.ask(ctx, explainSystem, report, nil)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}
