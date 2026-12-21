package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

// testKey is a fake key that only the fake server sees.
const testKey = "test-key-not-a-real-secret"

var testIntents = []string{"card_arrival", "lost_or_stolen_card", "request_refund"}

// fakeAPI is an httptest stand-in for the Messages API. It records each request body.
type fakeAPI struct {
	srv    *httptest.Server
	calls  atomic.Int32
	status int
	reply  string
	stop   string
	bodies chan map[string]any
	header chan http.Header
}

func newFakeAPI(t *testing.T) *fakeAPI {
	t.Helper()
	f := &fakeAPI{
		status: http.StatusOK,
		reply:  `{"intent":"card_arrival","action":"answer_faq","reason":"asks when the card arrives"}`,
		stop:   "end_turn",
		bodies: make(chan map[string]any, 16),
		header: make(chan http.Header, 16),
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.bodies <- body
		f.header <- r.Header.Clone()
		w.Header().Set("Content-Type", "application/json")
		if f.status != http.StatusOK {
			w.WriteHeader(f.status)
			_, _ = fmt.Fprint(w, `{"type":"error","error":{"type":"api_error","message":"boom"}}`)
			return
		}
		resp := map[string]any{
			"id": "msg_test", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
			"content":       []map[string]any{{"type": "text", "text": f.reply}},
			"stop_reason":   f.stop,
			"stop_sequence": nil,
			"usage":         map[string]any{"input_tokens": 1000, "output_tokens": 100},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func testConfig() Config {
	return Config{
		Model:         "claude-opus-5-5",
		PromptVersion: "v1",
		Intents:       testIntents,
		Prices:        metrics.Prices{InPerMTok: 4, OutPerMTok: 20},
	}
}

func newTestProvider(t *testing.T, f *fakeAPI) *Anthropic {
	t.Helper()
	t.Setenv("ANTHROPIC_API_KEY", testKey)
	p, err := NewAnthropic(testConfig(), option.WithBaseURL(f.srv.URL), option.WithMaxRetries(0))
	if err != nil {
		t.Fatalf("NewAnthropic: %v", err)
	}
	return p
}

func TestValidAnswerIsParsedAndPriced(t *testing.T) {
	f := newFakeAPI(t)
	p := newTestProvider(t, f)
	ans, err := p.Classify(context.Background(), "where is my card <CARD>")
	if err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if !ans.Valid || ans.Intent != "card_arrival" || ans.Action != "answer_faq" {
		t.Fatalf("unexpected answer: %+v", ans)
	}
	if ans.TokensIn != 1000 || ans.TokensOut != 100 {
		t.Fatalf("tokens = %d/%d", ans.TokensIn, ans.TokensOut)
	}
	// 1000 × $4/M + 100 × $20/M = $0.006
	if math.Abs(ans.CostUSD-0.006) > 1e-12 {
		t.Fatalf("cost = %v", ans.CostUSD)
	}
	if ans.Cached {
		t.Fatal("a network answer is not cached")
	}
}

func TestRequestCarriesTextSchemaAndKey(t *testing.T) {
	f := newFakeAPI(t)
	p := newTestProvider(t, f)
	if _, err := p.Classify(context.Background(), "where is my card <CARD>"); err != nil {
		t.Fatalf("Classify: %v", err)
	}
	body, h := <-f.bodies, <-f.header
	if body["model"] != "claude-opus-5-5" {
		t.Fatalf("model = %v", body["model"])
	}
	raw, _ := json.Marshal(body)
	for _, want := range []string{"where is my card \\u003cCARD\\u003e", `"json_schema"`, `"lost_or_stolen_card"`, `"handoff_human"`, `"effort":"low"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("request body is missing %s: %s", want, raw)
		}
	}
	if h.Get("X-Api-Key") != testKey && h.Get("Authorization") != "Bearer "+testKey {
		t.Fatalf("key header not sent: %v", h)
	}
}

func TestInvalidRepliesAreNotValid(t *testing.T) {
	cases := map[string]struct{ reply, stop string }{
		"unknown intent":   {`{"intent":"buy_bitcoin","action":"answer_faq","reason":"x"}`, "end_turn"},
		"bad action":       {`{"intent":"card_arrival","action":"refund_now","reason":"x"}`, "end_turn"},
		"extra field":      {`{"intent":"card_arrival","action":"answer_faq","reason":"x","tool":"y"}`, "end_turn"},
		"malformed json":   {`{"intent":"card_arrival"`, "end_turn"},
		"two objects":      {`{"intent":"card_arrival","action":"answer_faq","reason":"x"}{}`, "end_turn"},
		"long reason":      {`{"intent":"card_arrival","action":"answer_faq","reason":"` + strings.Repeat("a", maxReasonChars+1) + `"}`, "end_turn"},
		"refusal":          {`{"intent":"card_arrival","action":"answer_faq","reason":"x"}`, "refusal"},
		"hit token limit":  {`{"intent":"card_arrival","action":"answer_faq","reason":"x"}`, "max_tokens"},
		"empty reply text": {``, "end_turn"},
		"trailing brace":   {`{"intent":"card_arrival","action":"answer_faq","reason":"x"}}`, "end_turn"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFakeAPI(t)
			f.reply, f.stop = c.reply, c.stop
			ans, err := newTestProvider(t, f).Classify(context.Background(), "hi")
			if err != nil {
				t.Fatalf("Classify: %v", err)
			}
			if ans.Valid || ans.Intent != "" || ans.Action != "" {
				t.Fatalf("expected an invalid answer, got %+v", ans)
			}
			if ans.TokensIn != 1000 || ans.CostUSD == 0 {
				t.Fatalf("an invalid answer still records its cost: %+v", ans)
			}
		})
	}
}

func TestAPIErrorsAreReturnedWithoutTheKey(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests, http.StatusUnauthorized} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			f := newFakeAPI(t)
			f.status = status
			_, err := newTestProvider(t, f).Classify(context.Background(), "hi")
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), "anthropic messages call") {
				t.Fatalf("error lacks context: %v", err)
			}
			if strings.Contains(err.Error(), testKey) {
				t.Fatalf("error leaks the key: %v", err)
			}
		})
	}
}

func TestKeyComesOnlyFromTheEnvironment(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	if _, err := NewAnthropic(testConfig()); !errors.Is(err, ErrNoAPIKey) {
		t.Fatalf("missing key: got %v", err)
	}
	// Environment defaults that could redirect calls are ignored.
	f := newFakeAPI(t)
	t.Setenv("ANTHROPIC_API_KEY", testKey)
	t.Setenv("ANTHROPIC_BASE_URL", "http://127.0.0.1:1")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "other-token")
	p, err := NewAnthropic(testConfig(), option.WithBaseURL(f.srv.URL), option.WithMaxRetries(0))
	if err != nil {
		t.Fatalf("NewAnthropic: %v", err)
	}
	if _, err := p.Classify(context.Background(), "hi"); err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if h := <-f.header; strings.Contains(h.Get("Authorization"), "other-token") {
		t.Fatal("ANTHROPIC_AUTH_TOKEN was used")
	}
}

func TestKeyComesFromTheNamedVariable(t *testing.T) {
	f := newFakeAPI(t)
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ORG_CLAUDE_KEY", "org-claude-key")
	cfg := testConfig()
	cfg.APIKeyEnv = "ORG_CLAUDE_KEY"
	p, err := NewAnthropic(cfg, option.WithBaseURL(f.srv.URL), option.WithMaxRetries(0))
	if err != nil {
		t.Fatalf("NewAnthropic: %v", err)
	}
	if _, err := p.Classify(context.Background(), "hi"); err != nil {
		t.Fatalf("Classify: %v", err)
	}
	if h := <-f.header; h.Get("X-Api-Key") != "org-claude-key" && h.Get("Authorization") != "Bearer org-claude-key" {
		t.Fatal("the named key was not sent")
	}
	t.Setenv("ORG_CLAUDE_KEY", "")
	if _, err := NewAnthropic(cfg); !errors.Is(err, ErrNoAPIKey) {
		t.Fatalf("empty named key: got %v", err)
	}
}

func TestEmptyIntentListIsRefused(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", testKey)
	cfg := testConfig()
	cfg.Intents = nil
	if _, err := NewAnthropic(cfg); !errors.Is(err, ErrNoIntents) {
		t.Fatalf("got %v", err)
	}
}

func TestEmptyOrDuplicateIntentsAreRefused(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", testKey)
	for name, intents := range map[string][]string{
		"empty":     {"card_arrival", ""},
		"duplicate": {"card_arrival", "card_arrival"},
	} {
		cfg := testConfig()
		cfg.Intents = intents
		if _, err := NewAnthropic(cfg); !errors.Is(err, ErrBadIntents) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestFingerprintFollowsTheIntents(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", testKey)
	a, err := NewAnthropic(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	cfg.Intents = append(slices.Clone(cfg.Intents), "new_intent")
	b, err := NewAnthropic(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if a.Fingerprint() == "" || a.Fingerprint() == b.Fingerprint() {
		t.Fatalf("fingerprints: %q vs %q", a.Fingerprint(), b.Fingerprint())
	}
}
