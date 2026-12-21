package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

const (
	// openAITimeout bounds one attempt; self-hosted models can be slow.
	openAITimeout = 60 * time.Second
	// maxReplyBytes caps a reply body, so a misbehaving endpoint cannot exhaust memory.
	maxReplyBytes = 1 << 20
)

var (
	// ErrBadBaseURL means the endpoint URL is not allowed: it must be HTTPS unless it
	// points to this machine, and it must not carry credentials.
	ErrBadBaseURL = errors.New("llm base_url must be https (or http on loopback) without credentials")
	// ErrNoUsage means a priced endpoint replied without positive token counts.
	ErrNoUsage = errors.New("llm reply has no usable token counts")
	// ErrNoModel means config names no model.
	ErrNoModel = errors.New("llm model is required")
	// errRetryable marks a failure worth another attempt.
	errRetryable = errors.New("retryable llm endpoint failure")
)

// OpenAI is the Provider for any endpoint that serves the OpenAI-compatible chat
// completions API: Ollama, vLLM, LM Studio, llama.cpp, Azure OpenAI, OpenAI and others.
// It lets an organisation bring its own model.
type OpenAI struct {
	promptSpec
	cfg      Config
	endpoint string
	key      string
	client   *http.Client
}

// NewOpenAI builds the provider. When cfg.APIKeyEnv is set, the key is read from that
// environment variable and must be present; when it is empty, no key is sent (for a local
// model). Redirects are never followed.
func NewOpenAI(cfg Config) (*OpenAI, error) {
	endpoint, err := chatEndpoint(cfg.BaseURL)
	if err != nil {
		return nil, err
	}
	var key string
	if cfg.APIKeyEnv != "" {
		if key = os.Getenv(cfg.APIKeyEnv); key == "" {
			return nil, ErrNoAPIKey
		}
	}
	if cfg.Model == "" {
		return nil, ErrNoModel
	}
	spec, err := newPromptSpec(cfg.Intents)
	if err != nil {
		return nil, err
	}
	return &OpenAI{
		promptSpec: spec,
		cfg:        cfg,
		endpoint:   endpoint,
		key:        key,
		client: &http.Client{
			Timeout: openAITimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// chatEndpoint checks base_url and returns the chat completions URL.
func chatEndpoint(base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", ErrBadBaseURL
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopback(u.Hostname()) {
			return "", ErrBadBaseURL
		}
	default:
		return "", ErrBadBaseURL
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/chat/completions"
	return u.String(), nil
}

// IsLoopbackURL reports whether base parses to a loopback host, such as a local Ollama.
func IsLoopbackURL(base string) bool {
	u, err := url.Parse(base)
	return err == nil && isLoopback(u.Hostname())
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

type chatRequest struct {
	Model          string         `json:"model"`
	Messages       []chatMessage  `json:"messages"`
	ResponseFormat map[string]any `json:"response_format"`
	Temperature    float64        `json:"temperature"`
	MaxTokens      int            `json:"max_tokens"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content *string `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Classify sends the redacted text and validates the reply. Endpoint and network failures
// are returned as errors after up to maxRetries retries; replies that fail validation, are
// refused or are cut off return Valid=false.
func (o *OpenAI) Classify(ctx context.Context, redactedText string) (Answer, error) {
	body, err := json.Marshal(chatRequest{
		Model: o.cfg.Model,
		Messages: []chatMessage{
			{Role: "system", Content: o.system},
			{Role: "user", Content: redactedText},
		},
		ResponseFormat: map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": "ticket_answer", "schema": o.schema},
		},
		Temperature: 0,
		MaxTokens:   MaxOutputTokens,
	})
	if err != nil {
		return Answer{}, fmt.Errorf("encode llm request: %w", err)
	}
	start := time.Now()
	var resp chatResponse
	for attempt := 0; ; attempt++ {
		resp, err = o.call(ctx, body)
		if err == nil || !errors.Is(err, errRetryable) || attempt >= maxRetries {
			break
		}
		select {
		case <-time.After(time.Duration(attempt+1) * 500 * time.Millisecond):
		case <-ctx.Done():
			return Answer{}, fmt.Errorf("llm retry wait: %w", ctx.Err())
		}
	}
	if err != nil {
		return Answer{}, err
	}
	priced := o.cfg.Prices.InPerMTok > 0 || o.cfg.Prices.OutPerMTok > 0
	if priced && (resp.Usage.PromptTokens <= 0 || resp.Usage.CompletionTokens <= 0) {
		// A priced call must be counted; without usage the gateway charges the full hold.
		return Answer{}, ErrNoUsage
	}
	ans := Answer{
		TokensIn:  max(resp.Usage.PromptTokens, 0), // a free endpoint's bad count costs nothing
		TokensOut: max(resp.Usage.CompletionTokens, 0),
		LatencyMs: float64(time.Since(start).Microseconds()) / 1000,
	}
	cost, err := metrics.CallCost(ans.TokensIn, ans.TokensOut, o.cfg.Prices)
	if err != nil {
		return Answer{}, fmt.Errorf("cost of llm call: %w", err)
	}
	ans.CostUSD = cost
	if len(resp.Choices) == 0 {
		return ans, nil
	}
	c := resp.Choices[0]
	refused := c.Message.Refusal != nil && *c.Message.Refusal != ""
	if c.FinishReason != "stop" || refused || c.Message.Content == nil {
		return ans, nil // refused, cut off or filtered: the core hands the ticket to a human
	}
	o.validate(*c.Message.Content, &ans)
	return ans, nil
}

// call makes one attempt. Errors carry the status code only, never the reply body or key.
func (o *OpenAI) call(ctx context.Context, body []byte) (chatResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.endpoint, bytes.NewReader(body))
	if err != nil {
		return chatResponse{}, fmt.Errorf("build llm request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if o.key != "" {
		req.Header.Set("Authorization", "Bearer "+o.key)
	}
	res, err := o.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return chatResponse{}, fmt.Errorf("llm request: %w", ctx.Err())
		}
		kind := "network error"
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			kind = "timeout"
		}
		return chatResponse{}, fmt.Errorf("llm request failed (%s): %w", kind, errRetryable)
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500:
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096)) // so the connection is reused
		return chatResponse{}, fmt.Errorf("llm endpoint status %d: %w", res.StatusCode, errRetryable)
	case res.StatusCode != http.StatusOK:
		return chatResponse{}, fmt.Errorf("llm endpoint status %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxReplyBytes+1))
	if err != nil {
		return chatResponse{}, fmt.Errorf("read llm reply: %w", err)
	}
	if len(data) > maxReplyBytes {
		return chatResponse{}, errors.New("llm reply larger than the limit")
	}
	var out chatResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return chatResponse{}, errors.New("llm reply is not a chat completion")
	}
	return out, nil
}
