package llm

import (
	"context"
	"errors"
	"fmt"

	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

// Answer is the LLM's validated reply for one ticket. Valid is false when the reply did not
// parse, named an intent or action outside the fixed lists, was refused, or was cut off; the
// core then hands the ticket to a human.
type Answer struct {
	Intent    string  `json:"intent"`
	Action    string  `json:"action"`
	Reason    string  `json:"reason"`
	TokensIn  int     `json:"tokens_in"`
	TokensOut int     `json:"tokens_out"`
	LatencyMs float64 `json:"latency_ms"`
	CostUSD   float64 `json:"cost_usd"`
	Valid     bool    `json:"valid"`
	// Cached is true when the answer came from the disk cache and cost nothing this time.
	Cached bool `json:"-"`
}

// Provider classifies one redacted ticket. Implementations must only ever receive redacted
// text.
type Provider interface {
	Classify(ctx context.Context, redactedText string) (Answer, error)
}

// Actions are the only actions an answer may carry.
var Actions = []string{"answer_faq", "ask_details", "handoff_human"}

// ErrNoAPIKey means the environment variable that should hold the provider's API key is
// not set.
var ErrNoAPIKey = errors.New("llm api key environment variable is not set")

// ErrNoIntents means the provider was given an empty intent list.
var ErrNoIntents = errors.New("intent list is empty")

// Provider names accepted in config.
const (
	ProviderOpenAICompatible = "openai_compatible"
	ProviderAnthropic        = "anthropic"
)

// ErrUnknownProvider means config named a provider this build does not have.
var ErrUnknownProvider = errors.New("unknown llm provider")

// Config holds the provider's settings, read from config.yaml and policy.yaml by the caller.
// The API key itself is never in config: APIKeyEnv names the environment variable that
// holds it.
type Config struct {
	Provider      string
	BaseURL       string
	APIKeyEnv     string
	Model         string
	PromptVersion string
	Intents       []string
	Prices        metrics.Prices
}

// New builds the provider that cfg names.
func New(cfg Config) (Provider, error) {
	switch cfg.Provider {
	case ProviderOpenAICompatible:
		return NewOpenAI(cfg)
	case ProviderAnthropic:
		return NewAnthropic(cfg)
	}
	return nil, fmt.Errorf("%q: %w", cfg.Provider, ErrUnknownProvider)
}
