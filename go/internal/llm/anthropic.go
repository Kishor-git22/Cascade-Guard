package llm

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

const (
	// MaxOutputTokens caps each reply; the gateway uses it to bound a call's cost.
	MaxOutputTokens = 1024
	maxReasonChars  = 300
	requestTimeout  = 30 * time.Second
	maxRetries      = 2
)

// Anthropic is the Provider backed by the Claude Messages API.
type Anthropic struct {
	promptSpec
	client anthropic.Client
	cfg    Config
}

// NewAnthropic builds the provider. The API key is read only from the environment variable
// named by cfg.APIKeyEnv (ANTHROPIC_API_KEY when empty); other environment defaults (such as
// ANTHROPIC_BASE_URL) are ignored so they cannot redirect requests. extra options are for
// tests (for example option.WithBaseURL to a fake server).
func NewAnthropic(cfg Config, extra ...option.RequestOption) (*Anthropic, error) {
	env := cfg.APIKeyEnv
	if env == "" {
		env = "ANTHROPIC_API_KEY"
	}
	key := os.Getenv(env)
	if key == "" {
		return nil, ErrNoAPIKey
	}
	spec, err := newPromptSpec(cfg.Intents)
	if err != nil {
		return nil, err
	}
	opts := append([]option.RequestOption{
		option.WithoutEnvironmentDefaults(),
		option.WithAPIKey(key),
		option.WithRequestTimeout(requestTimeout),
		option.WithMaxRetries(maxRetries),
	}, extra...)
	return &Anthropic{promptSpec: spec, client: anthropic.NewClient(opts...), cfg: cfg}, nil
}

// Classify sends the redacted text and validates the reply. API and network failures are
// returned as errors; replies that fail validation return Valid=false.
func (a *Anthropic) Classify(ctx context.Context, redactedText string) (Answer, error) {
	start := time.Now()
	msg, err := a.client.Messages.New(ctx, anthropic.MessageNewParams{
		Model:     a.cfg.Model,
		MaxTokens: MaxOutputTokens,
		System:    []anthropic.TextBlockParam{{Text: a.system}},
		Messages: []anthropic.MessageParam{
			anthropic.NewUserMessage(anthropic.NewTextBlock(redactedText)),
		},
		OutputConfig: anthropic.OutputConfigParam{
			Effort: anthropic.OutputConfigEffortLow,
			Format: anthropic.JSONOutputFormatParam{Schema: a.schema},
		},
	})
	if err != nil {
		return Answer{}, fmt.Errorf("anthropic messages call: %w", err)
	}
	ans := Answer{
		TokensIn:  int(msg.Usage.InputTokens),
		TokensOut: int(msg.Usage.OutputTokens),
		LatencyMs: float64(time.Since(start).Microseconds()) / 1000,
	}
	cost, err := metrics.CallCost(ans.TokensIn, ans.TokensOut, a.cfg.Prices)
	if err != nil {
		return Answer{}, fmt.Errorf("cost of llm call: %w", err)
	}
	ans.CostUSD = cost
	if msg.StopReason == anthropic.StopReasonRefusal || msg.StopReason == anthropic.StopReasonMaxTokens {
		return ans, nil
	}
	var text strings.Builder
	for _, block := range msg.Content {
		if block.Type == "text" {
			text.WriteString(block.Text)
		}
	}
	a.validate(text.String(), &ans)
	return ans, nil
}
