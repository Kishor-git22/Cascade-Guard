package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/Kishor-git22/Cascade-Guard/go/gen/cascadeguard/v1"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/limits"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/llm"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

const secretText = "my card 4111 1111 1111 1111 never came"

// fakeCore redacts by replacing the text, and finalizes as the real core does for a valid
// answer. It records what it was sent.
type fakeCore struct {
	pb.UnimplementedCoreServiceServer
	mu          sync.Mutex
	classifyErr error
	direct      *pb.Decision // the core decides without the LLM
	empty       bool         // the core returns no result
	finalizeErr error
	ready       bool
	gotText     string
	gotMode     pb.Mode
	gotFinalize *pb.FinalizeRequest
}

func (f *fakeCore) Classify(_ context.Context, r *pb.ClassifyRequest) (*pb.ClassifyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.classifyErr != nil {
		return nil, f.classifyErr
	}
	if f.direct != nil {
		return &pb.ClassifyResponse{Result: &pb.ClassifyResponse_Decision{Decision: f.direct}}, nil
	}
	if f.empty {
		return &pb.ClassifyResponse{}, nil
	}
	f.gotText, f.gotMode = r.GetText(), r.GetMode()
	return &pb.ClassifyResponse{Result: &pb.ClassifyResponse_NeedsLlm{NeedsLlm: &pb.NeedsLlm{
		TicketId: r.GetTicketId(), RedactedText: "my card <CARD> never came",
	}}}, nil
}

func (f *fakeCore) Finalize(_ context.Context, r *pb.FinalizeRequest) (*pb.FinalizeResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gotFinalize = r
	if f.finalizeErr != nil {
		return nil, f.finalizeErr
	}
	return &pb.FinalizeResponse{Decision: &pb.Decision{
		TicketId: r.GetTicketId(), Intent: r.GetIntent(), Action: r.GetAction(), Route: pb.Route_ROUTE_LLM,
		Reason: "llm_answer", CostUsd: r.GetCostUsd(), TokensIn: r.GetTokensIn(), TokensOut: r.GetTokensOut(),
	}}, nil
}

func (f *fakeCore) Health(context.Context, *pb.HealthRequest) (*pb.HealthResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return &pb.HealthResponse{Ready: f.ready}, nil
}

// fakeLLM returns a fixed answer and records the text it saw.
type fakeLLM struct {
	onCall  func()
	calls   atomic.Int32
	err     error
	cost    float64
	cached  bool
	gotText atomic.Value
}

func (f *fakeLLM) Classify(_ context.Context, text string) (llm.Answer, error) {
	f.calls.Add(1)
	f.gotText.Store(text)
	if f.onCall != nil {
		f.onCall()
	}
	if f.err != nil {
		return llm.Answer{}, f.err
	}
	return llm.Answer{Intent: "card_arrival", Action: "answer_faq", Reason: "r", TokensIn: 100, TokensOut: 10,
		CostUSD: f.cost, Valid: true, Cached: f.cached}, nil
}

type harness struct {
	core *fakeCore
	llm  *fakeLLM
	s    *server
	h    http.Handler
	logs *bytes.Buffer
}

func newHarness(t *testing.T, capUSD float64, perMin int) *harness {
	t.Helper()
	lis := bufconn.Listen(1 << 20)
	core := &fakeCore{ready: true}
	gs := grpc.NewServer()
	pb.RegisterCoreServiceServer(gs, core)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	logs := &bytes.Buffer{}
	f := &fakeLLM{cost: 0.001}
	s := &server{
		core:    pb.NewCoreServiceClient(conn),
		llm:     f,
		limiter: limits.NewIPLimiter(perMin),
		budget:  limits.NewBudget(capUSD),
		prices:  metrics.Prices{InPerMTok: 4, OutPerMTok: 20},
		log:     slog.New(slog.NewJSONHandler(logs, nil)),
	}
	return &harness{core: core, llm: f, s: s, h: s.routes(), logs: logs}
}

func (h *harness) post(t *testing.T, query, body, ip string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/classify"+query, strings.NewReader(body))
	req.RemoteAddr = ip + ":5555"
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	return rec
}

func body(text string) string {
	b, _ := json.Marshal(map[string]string{"text": text})
	return string(b)
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("error body %q: %v", rec.Body.String(), err)
	}
	return e.Error
}

func TestClassifyReturnsTheDecision(t *testing.T) {
	h := newHarness(t, 1.0, 10)
	rec := h.post(t, "?mode=llm_only", body(secretText), "1.1.1.1")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("security headers missing")
	}
	var d decisionBody
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	if d.Intent != "card_arrival" || d.Action != "answer_faq" || d.Route != "llm" || d.CostUSD != 0.001 || d.Cached || !strings.HasPrefix(d.TicketID, "t-") {
		t.Fatalf("decision %+v", d)
	}
	if h.core.gotText != secretText || h.core.gotMode != pb.Mode_MODE_LLM_ONLY {
		t.Fatalf("core got %q mode %v", h.core.gotText, h.core.gotMode)
	}
	if got := h.llm.gotText.Load(); got != "my card <CARD> never came" {
		t.Fatalf("LLM saw %q, want only the redacted text", got)
	}
	if f := h.core.gotFinalize; f.GetAction() != pb.Action_ACTION_ANSWER_FAQ || !f.GetValid() || f.GetTicketId() != d.TicketID {
		t.Fatalf("finalize got %+v", f)
	}
	if strings.Contains(h.logs.String(), "4111") || strings.Contains(h.logs.String(), "1.1.1.1") {
		t.Fatalf("logs hold the text or the IP: %s", h.logs)
	}
}

func TestBadRequestsAre400(t *testing.T) {
	h := newHarness(t, 1.0, 1000)
	cases := map[string]struct{ query, body string }{
		"no mode":         {"", body("hi")},
		"router mode":     {"?mode=router", body("hi")},
		"bad json":        {"?mode=llm_only", `{"text":`},
		"unknown field":   {"?mode=llm_only", `{"text":"hi","mode":"x"}`},
		"two objects":     {"?mode=llm_only", body("hi") + body("hi")},
		"empty text":      {"?mode=llm_only", body("   ")},
		"text too long":   {"?mode=llm_only", body(strings.Repeat("a", maxTextBytes+1))},
		"body too large":  {"?mode=llm_only", body(strings.Repeat("a", maxBodyBytes))},
		"invalid utf8":    {"?mode=llm_only", `{"text":"` + "\xff\xfe" + `"}`},
		"text not string": {"?mode=llm_only", `{"text":5}`},
	}
	for name, c := range cases {
		rec := h.post(t, c.query, c.body, "2.2.2.2")
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, rec.Code)
		}
	}
	if h.llm.calls.Load() != 0 {
		t.Fatal("a bad request reached the LLM")
	}
}

func TestWrongMethodIs405(t *testing.T) {
	h := newHarness(t, 1.0, 10)
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/classify?mode=llm_only", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestRateLimitIs429PerIP(t *testing.T) {
	h := newHarness(t, 1.0, 2)
	for range 2 {
		if rec := h.post(t, "?mode=llm_only", body("hi"), "3.3.3.3"); rec.Code != http.StatusOK {
			t.Fatalf("status %d", rec.Code)
		}
	}
	rec := h.post(t, "?mode=llm_only", body("hi"), "3.3.3.3")
	if rec.Code != http.StatusTooManyRequests || errCode(t, rec) != "rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("status %d retry-after %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if rec := h.post(t, "?mode=llm_only", body("hi"), "4.4.4.4"); rec.Code != http.StatusOK {
		t.Fatalf("other IP: status %d", rec.Code)
	}
}

func TestForwardedHeaderIsNotTrusted(t *testing.T) {
	h := newHarness(t, 1.0, 1)
	h.post(t, "?mode=llm_only", body("hi"), "5.5.5.5")
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/classify?mode=llm_only", strings.NewReader(body("hi")))
	req.RemoteAddr = "5.5.5.5:1"
	req.Header.Set("X-Forwarded-For", "9.9.9.9")
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("X-Forwarded-For bypassed the limit: %d", rec.Code)
	}
}

func TestCapHitIs503AndStopsLLMCalls(t *testing.T) {
	// One worst-case call (8192+ tokens in, 1024 out at 4/20 USD per MTok) is about 0.054 USD.
	h := newHarness(t, 0.06, 100)
	h.llm.cost = 0.05
	if rec := h.post(t, "?mode=llm_only", body("hi"), "6.6.6.6"); rec.Code != http.StatusOK {
		t.Fatalf("first call: %d", rec.Code)
	}
	rec := h.post(t, "?mode=llm_only", body("hi"), "6.6.6.6")
	if rec.Code != http.StatusServiceUnavailable || errCode(t, rec) != "daily_cap_reached" {
		t.Fatalf("status %d", rec.Code)
	}
	if h.llm.calls.Load() != 1 {
		t.Fatalf("LLM called %d times, want 1", h.llm.calls.Load())
	}
	// The refused ticket is closed in the core as an invalid answer, so it is handed off.
	if f := h.core.gotFinalize; f == nil || f.GetValid() {
		t.Fatalf("refused ticket not finalized as invalid: %+v", f)
	}
}

func TestClientDisconnectStillFinalizes(t *testing.T) {
	h := newHarness(t, 1.0, 10)
	ctx, cancel := context.WithCancel(t.Context())
	h.llm.onCall = cancel // the client leaves while the LLM answers
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/classify?mode=llm_only", strings.NewReader(body("hi")))
	req.RemoteAddr = "11.0.0.1:1"
	h.h.ServeHTTP(httptest.NewRecorder(), req)
	h.core.mu.Lock()
	defer h.core.mu.Unlock()
	if f := h.core.gotFinalize; f == nil || !f.GetValid() || f.GetCostUsd() != 0.001 {
		t.Fatalf("paid answer not finalized after disconnect: %+v", f)
	}
}

func TestCachedAnswersDoNotSpend(t *testing.T) {
	h := newHarness(t, 1.0, 100)
	h.llm.cached, h.llm.cost = true, 0
	rec := h.post(t, "?mode=llm_only", body("hi"), "7.7.7.7")
	var d decisionBody
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || !d.Cached {
		t.Fatalf("response does not say cached: %s, %v", rec.Body, err)
	}
	if spent, _ := h.s.budget.Spent(); spent != 0 {
		t.Fatalf("cache hit spent %v", spent)
	}
	if h.s.stats.cacheHits.Load() != 1 || h.s.stats.llmCalls.Load() != 0 {
		t.Fatal("cache hit not counted")
	}
}

func TestCoreErrorIs502AndLLMErrorIsAHandoff(t *testing.T) {
	h := newHarness(t, 1.0, 100)
	h.core.classifyErr = status.Error(codes.Unavailable, "core detail")
	rec := h.post(t, "?mode=llm_only", body(secretText), "8.8.8.8")
	if rec.Code != http.StatusBadGateway || errCode(t, rec) != "core_unavailable" || strings.Contains(rec.Body.String(), "detail") {
		t.Fatalf("core error: %d %s", rec.Code, rec.Body)
	}
	h.core.classifyErr = nil
	h.llm.err = errors.New("anthropic says no")
	rec = h.post(t, "?mode=llm_only", body(secretText), "8.8.8.8")
	// The core turns an invalid answer into handoff_human and audits it.
	if rec.Code != http.StatusOK || h.core.gotFinalize.GetValid() || h.core.gotFinalize.GetIntent() != "" {
		t.Fatalf("llm error: %d %s, finalize %+v", rec.Code, rec.Body, h.core.gotFinalize)
	}
	if h.s.stats.llmErrors.Load() != 1 {
		t.Fatal("llm error not counted")
	}
	// The failed call may have been billed, so the full worst case is charged.
	if spent, _ := h.s.budget.Spent(); spent != h.s.worstCaseUSD(len("my card <CARD> never came")) {
		t.Fatalf("failed call charged %v", spent)
	}
	if strings.Contains(h.logs.String(), "4111") {
		t.Fatal("logs hold the text")
	}
}

func TestCoreOutcomesWithoutAnLLMAnswer(t *testing.T) {
	h := newHarness(t, 1.0, 100)
	h.core.direct = &pb.Decision{TicketId: "t-direct", Intent: "lost_or_stolen_card",
		Action: pb.Action_ACTION_HANDOFF_HUMAN, Route: pb.Route_ROUTE_RULE}
	rec := h.post(t, "?mode=llm_only", body(secretText), "9.9.9.9")
	var d decisionBody
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil || rec.Code != http.StatusOK || d.Cached ||
		d.Intent != "lost_or_stolen_card" || h.llm.calls.Load() != 0 {
		t.Fatalf("direct decision: %d %s, %d llm calls", rec.Code, rec.Body, h.llm.calls.Load())
	}
	h.core.direct, h.core.empty = nil, true
	if rec = h.post(t, "?mode=llm_only", body(secretText), "9.9.9.9"); rec.Code != http.StatusBadGateway || errCode(t, rec) != "core_unavailable" {
		t.Fatalf("empty core reply: %d %s", rec.Code, rec.Body)
	}
	h.core.empty, h.core.finalizeErr = false, status.Error(codes.Unavailable, "finalize detail")
	if rec = h.post(t, "?mode=llm_only", body(secretText), "9.9.9.9"); rec.Code != http.StatusBadGateway ||
		errCode(t, rec) != "core_unavailable" || strings.Contains(rec.Body.String(), "detail") {
		t.Fatalf("finalize error: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(h.logs.String(), "4111") {
		t.Fatal("logs hold the text")
	}
}

func TestHealthFollowsTheCore(t *testing.T) {
	h := newHarness(t, 1.0, 10)
	get := func() int {
		rec := httptest.NewRecorder()
		h.h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health", nil))
		return rec.Code
	}
	if c := get(); c != http.StatusOK {
		t.Fatalf("ready core: %d", c)
	}
	h.core.mu.Lock()
	h.core.ready = false
	h.core.mu.Unlock()
	if c := get(); c != http.StatusServiceUnavailable {
		t.Fatalf("unready core: %d", c)
	}
}

func TestMetricsCountOutcomes(t *testing.T) {
	h := newHarness(t, 1.0, 1)
	h.post(t, "?mode=llm_only", body("hi"), "10.0.0.1")
	h.post(t, "?mode=llm_only", body("hi"), "10.0.0.1")
	h.post(t, "?mode=x", body("hi"), "10.0.0.2")
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
	var m map[string]float64
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	want := map[string]float64{"requests": 3, "ok": 1, "rate_limited": 1, "bad_request": 1, "llm_calls": 1, "spent_usd_today": 0.001, "daily_cap_usd": 1}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("%s = %v, want %v", k, m[k], v)
		}
	}
}
