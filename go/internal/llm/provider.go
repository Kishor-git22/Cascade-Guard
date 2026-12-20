package llm

import (
	"context"
	"errors"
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

// ErrNoAPIKey means ANTHROPIC_API_KEY is not set.
var ErrNoAPIKey = errors.New("ANTHROPIC_API_KEY is not set")

// ErrNoIntents means the provider was given an empty intent list.
var ErrNoIntents = errors.New("intent list is empty")
