package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

const orgKey = "org-secret-key-123"

// fakeChat is a fake OpenAI-compatible endpoint. reply builds the response to the n-th call.
type fakeChat struct {
	srv   *httptest.Server
	calls atomic.Int32
	body  chan []byte
	auth  chan string
	reply func(n int32, w http.ResponseWriter)
}

func chatJSON(content, finish string) string {
	c, _ := json.Marshal(content)
	return fmt.Sprintf(`{"choices":[{"finish_reason":%q,"message":{"role":"assistant","content":%s}}],"usage":{"prompt_tokens":1000,"completion_tokens":100}}`, finish, c)
}

func newFakeChat(t *testing.T) *fakeChat {
	t.Helper()
	f := &fakeChat{body: make(chan []byte, 10), auth: make(chan string, 10)}
	f.reply = func(_ int32, w http.ResponseWriter) {
		_, _ = io.WriteString(w, chatJSON(`{"intent":"card_arrival","action":"answer_faq","reason":"asks when the card arrives"}`, "stop"))
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := f.calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		select {
		case f.body <- b:
		default:
		}
		select {
		case f.auth <- r.Header.Get("Authorization"):
		default:
		}
		f.reply(n, w)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func openAIConfig(base string) Config {
	return Config{
		Provider: ProviderOpenAICompatible, BaseURL: base + "/v1", Model: "local-model", PromptVersion: "v1",
		Intents: testIntents, Prices: metrics.Prices{InPerMTok: 4, OutPerMTok: 20},
	}
}

func newOpenAI(t *testing.T, cfg Config) *OpenAI {
	t.Helper()
	p, err := NewOpenAI(cfg)
	if err != nil {
		t.Fatalf("NewOpenAI: %v", err)
	}
	return p
}

func TestOpenAIValidAnswerIsParsedAndPriced(t *testing.T) {
	f := newFakeChat(t)
	ans, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(context.Background(), "where is my card <CARD>")
	if err != nil {
		t.Fatal(err)
	}
	if !ans.Valid || ans.Intent != "card_arrival" || ans.Action != "answer_faq" || ans.TokensIn != 1000 || ans.TokensOut != 100 {
		t.Fatalf("answer %+v", ans)
	}
	if ans.CostUSD < 0.00599 || ans.CostUSD > 0.00601 {
		t.Fatalf("cost %v, want 0.006", ans.CostUSD)
	}
}

func TestOpenAISelfHostedCostsNothing(t *testing.T) {
	f := newFakeChat(t)
	cfg := openAIConfig(f.srv.URL)
	cfg.Prices = metrics.Prices{}
	ans, err := newOpenAI(t, cfg).Classify(context.Background(), "hi")
	if err != nil || !ans.Valid || ans.CostUSD != 0 {
		t.Fatalf("answer %+v, %v", ans, err)
	}
}

func TestOpenAIRequestCarriesSchemaTextAndKey(t *testing.T) {
	f := newFakeChat(t)
	t.Setenv("ORG_LLM_KEY", orgKey)
	cfg := openAIConfig(f.srv.URL)
	cfg.APIKeyEnv = "ORG_LLM_KEY"
	if _, err := newOpenAI(t, cfg).Classify(context.Background(), "where is my card <CARD>"); err != nil {
		t.Fatal(err)
	}
	var req struct {
		Model          string
		Temperature    float64
		MaxTokens      int `json:"max_tokens"`
		Messages       []struct{ Role, Content string }
		ResponseFormat struct {
			Type       string
			JSONSchema struct {
				Name   string
				Schema map[string]any
			} `json:"json_schema"`
		} `json:"response_format"`
	}
	if err := json.Unmarshal(<-f.body, &req); err != nil {
		t.Fatal(err)
	}
	if req.Model != "local-model" || req.Temperature != 0 || req.MaxTokens != MaxOutputTokens {
		t.Fatalf("request %+v", req)
	}
	if len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1].Content != "where is my card <CARD>" {
		t.Fatalf("messages %+v", req.Messages)
	}
	if req.ResponseFormat.Type != "json_schema" || req.ResponseFormat.JSONSchema.Schema["additionalProperties"] != false {
		t.Fatalf("response_format %+v", req.ResponseFormat)
	}
	if got := <-f.auth; got != "Bearer "+orgKey {
		t.Fatalf("auth header %q", got)
	}
}

func TestOpenAINoKeyEnvSendsNoKey(t *testing.T) {
	f := newFakeChat(t)
	if _, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if got := <-f.auth; got != "" {
		t.Fatalf("a key was sent: %q", got)
	}
}

func TestOpenAINamedKeyMustBeSet(t *testing.T) {
	t.Setenv("ORG_LLM_KEY", "")
	cfg := openAIConfig("http://127.0.0.1:1")
	cfg.APIKeyEnv = "ORG_LLM_KEY"
	if _, err := NewOpenAI(cfg); !errors.Is(err, ErrNoAPIKey) {
		t.Fatalf("got %v", err)
	}
}

func TestOpenAIInvalidRepliesAreNotValid(t *testing.T) {
	cases := map[string]string{
		"unknown intent": chatJSON(`{"intent":"buy_bitcoin","action":"answer_faq","reason":"x"}`, "stop"),
		"extra field":    chatJSON(`{"intent":"card_arrival","action":"answer_faq","reason":"x","tool":"y"}`, "stop"),
		"malformed json": chatJSON(`{"intent":`, "stop"),
		"cut off":        chatJSON(`{"intent":"card_arrival","action":"answer_faq","reason":"x"}`, "length"),
		"content filter": chatJSON(`{"intent":"card_arrival","action":"answer_faq","reason":"x"}`, "content_filter"),
		"refusal":        `{"choices":[{"finish_reason":"stop","message":{"content":null,"refusal":"I can't help"}}],"usage":{"prompt_tokens":1000,"completion_tokens":5}}`,
		"no choices":     `{"choices":[],"usage":{"prompt_tokens":1000,"completion_tokens":5}}`,
		"null content":   `{"choices":[{"finish_reason":"stop","message":{"content":null}}],"usage":{"prompt_tokens":1000,"completion_tokens":5}}`,
		"trailing brace": chatJSON(`{"intent":"card_arrival","action":"answer_faq","reason":"x"}}`, "stop"),
		"two answers":    chatJSON(`{"intent":"card_arrival","action":"answer_faq","reason":"x"}{}`, "stop"),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeChat(t)
			f.reply = func(_ int32, w http.ResponseWriter) { _, _ = io.WriteString(w, body) }
			ans, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(context.Background(), "hi")
			if err != nil || ans.Valid || ans.Intent != "" {
				t.Fatalf("answer %+v, %v", ans, err)
			}
		})
	}
}

func TestOpenAIRetriesThenFailsWithoutLeaks(t *testing.T) {
	t.Setenv("ORG_LLM_KEY", orgKey)
	for _, status := range []int{http.StatusTooManyRequests, http.StatusInternalServerError} {
		f := newFakeChat(t)
		f.reply = func(_ int32, w http.ResponseWriter) {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, `{"error":"echo: where is my card"}`)
		}
		cfg := openAIConfig(f.srv.URL)
		cfg.APIKeyEnv = "ORG_LLM_KEY"
		_, err := newOpenAI(t, cfg).Classify(context.Background(), "where is my card")
		if err == nil || f.calls.Load() != maxRetries+1 {
			t.Fatalf("status %d: err %v after %d calls", status, err, f.calls.Load())
		}
		if strings.Contains(err.Error(), orgKey) || strings.Contains(err.Error(), "where is my card") {
			t.Fatalf("error leaks the key or the reply: %v", err)
		}
	}
}

func TestOpenAIRetrySucceeds(t *testing.T) {
	f := newFakeChat(t)
	ok := f.reply
	f.reply = func(n int32, w http.ResponseWriter) {
		if n == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		ok(n, w)
	}
	if ans, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(context.Background(), "hi"); err != nil || !ans.Valid {
		t.Fatalf("answer %+v, %v", ans, err)
	}
}

func TestOpenAIClientErrorsAreNotRetried(t *testing.T) {
	f := newFakeChat(t)
	f.reply = func(_ int32, w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) }
	if _, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(context.Background(), "hi"); err == nil || f.calls.Load() != 1 {
		t.Fatalf("err %v after %d calls", err, f.calls.Load())
	}
}

func TestOpenAIRedirectsAreNotFollowed(t *testing.T) {
	target := newFakeChat(t)
	f := newFakeChat(t)
	f.reply = func(_ int32, w http.ResponseWriter) {
		w.Header().Set("Location", target.srv.URL+"/v1/chat/completions")
		w.WriteHeader(http.StatusTemporaryRedirect)
	}
	if _, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(context.Background(), "hi"); err == nil {
		t.Fatal("a redirect was accepted")
	}
	if target.calls.Load() != 0 {
		t.Fatal("the redirect was followed")
	}
}

func TestOpenAIOversizedReplyIsRefused(t *testing.T) {
	f := newFakeChat(t)
	f.reply = func(_ int32, w http.ResponseWriter) {
		_, _ = io.WriteString(w, `{"choices":[],"pad":"`+strings.Repeat("a", maxReplyBytes)+`"}`)
	}
	if _, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(context.Background(), "hi"); err == nil {
		t.Fatal("oversized reply accepted")
	}
}

func TestBaseURLRules(t *testing.T) {
	ok := map[string]string{
		"https://api.example.com/v1":  "https://api.example.com/v1/chat/completions",
		"https://api.example.com/v1/": "https://api.example.com/v1/chat/completions",
		"http://127.0.0.1:11434/v1":   "http://127.0.0.1:11434/v1/chat/completions",
		"http://localhost:8000/v1":    "http://localhost:8000/v1/chat/completions",
		"http://[::1]:8000/v1":        "http://[::1]:8000/v1/chat/completions",
	}
	for in, want := range ok {
		if got, err := chatEndpoint(in); err != nil || got != want {
			t.Errorf("%s: %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{
		"http://api.example.com/v1", "http://10.0.0.5/v1", "https://user:pass@api.example.com/v1",
		"ftp://api.example.com", "https://:443/v1", "file:///etc/passwd", "https://api.example.com/v1?key=x", "", "not a url",
	} {
		if _, err := chatEndpoint(bad); !errors.Is(err, ErrBadBaseURL) {
			t.Errorf("%q accepted: %v", bad, err)
		}
	}
}

func TestPricedReplyWithoutUsageIsAnError(t *testing.T) {
	c, _ := json.Marshal(`{"intent":"card_arrival","action":"answer_faq","reason":"x"}`)
	content := `{"choices":[{"finish_reason":"stop","message":{"content":` + string(c) + `}}]`
	for name, body := range map[string]string{
		"no usage":       content + `}`,
		"zero usage":     content + `,"usage":{"prompt_tokens":0,"completion_tokens":0}}`,
		"negative usage": content + `,"usage":{"prompt_tokens":-5,"completion_tokens":10}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeChat(t)
			f.reply = func(_ int32, w http.ResponseWriter) { _, _ = io.WriteString(w, body) }
			if _, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(context.Background(), "hi"); !errors.Is(err, ErrNoUsage) {
				t.Fatalf("priced: got %v", err)
			}
			cfg := openAIConfig(f.srv.URL)
			cfg.Prices = metrics.Prices{}
			if ans, err := newOpenAI(t, cfg).Classify(context.Background(), "hi"); err != nil || !ans.Valid || ans.CostUSD != 0 {
				t.Fatalf("free: %+v, %v", ans, err)
			}
		})
	}
}

func TestCancelDuringRetryWaitStops(t *testing.T) {
	f := newFakeChat(t)
	ctx, cancel := context.WithCancel(context.Background())
	f.reply = func(_ int32, w http.ResponseWriter) {
		cancel()
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	start := time.Now()
	_, err := newOpenAI(t, openAIConfig(f.srv.URL)).Classify(ctx, "hi")
	if !errors.Is(err, context.Canceled) || f.calls.Load() != 1 || time.Since(start) > 400*time.Millisecond {
		t.Fatalf("err %v after %d calls in %v", err, f.calls.Load(), time.Since(start))
	}
}

func TestIsLoopbackURL(t *testing.T) {
	for in, want := range map[string]bool{
		"http://127.0.0.1:11434/v1": true, "http://localhost:8000/v1": true, "http://[::1]/v1": true,
		"https://api.example.com/v1": false, "http://10.0.0.5/v1": false, "": false,
	} {
		if IsLoopbackURL(in) != want {
			t.Errorf("%q: want %v", in, want)
		}
	}
}

func TestNewPicksTheProvider(t *testing.T) {
	cfg := openAIConfig("http://127.0.0.1:1")
	if p, err := New(cfg); err != nil {
		t.Fatal(err)
	} else if _, ok := p.(*OpenAI); !ok {
		t.Fatalf("got %T", p)
	}
	t.Setenv("ANTHROPIC_API_KEY", testKey)
	cfg.Provider = ProviderAnthropic
	if p, err := New(cfg); err != nil {
		t.Fatal(err)
	} else if _, ok := p.(*Anthropic); !ok {
		t.Fatalf("got %T", p)
	}
	cfg.Provider = "made_up"
	if _, err := New(cfg); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("got %v", err)
	}
	cfg.Provider, cfg.Model = ProviderOpenAICompatible, ""
	if _, err := New(cfg); !errors.Is(err, ErrNoModel) {
		t.Fatalf("got %v", err)
	}
}
