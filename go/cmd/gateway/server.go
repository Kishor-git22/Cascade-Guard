package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	pb "github.com/Kishor-git22/Cascade-Guard/go/gen/cascadeguard/v1"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/limits"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/llm"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

const (
	// maxBodyBytes bounds the request body; the text limit below is checked after decoding.
	maxBodyBytes = 32 << 10
	// maxTextBytes matches the Rust core's MAX_TEXT_BYTES.
	maxTextBytes = 16 << 10
	// promptTokensBound is an upper bound on the system prompt and message framing in tokens.
	promptTokensBound = 8192
	coreTimeout       = 5 * time.Second
	llmTimeout        = 60 * time.Second
	healthTimeout     = 2 * time.Second
)

// counters are the /metrics request counts.
type counters struct {
	requests, ok, badRequest, rateLimited, capReached, upstreamError atomic.Int64
	llmCalls, cacheHits, llmErrors                                   atomic.Int64
}

type server struct {
	core    pb.CoreServiceClient
	llm     llm.Provider
	limiter *limits.IPLimiter
	budget  *limits.Budget
	prices  metrics.Prices
	log     *slog.Logger
	stats   counters
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/classify", s.classify)
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /metrics", s.metrics)
	return mux
}

type classifyRequest struct {
	Text string `json:"text"`
}

type errorBody struct {
	Error string `json:"error"`
}

// decisionBody is the public form of the core's Decision.
type decisionBody struct {
	TicketID         string   `json:"ticket_id"`
	Intent           string   `json:"intent"`
	Action           string   `json:"action"`
	Route            string   `json:"route"`
	Reason           string   `json:"reason"`
	Confidence       float32  `json:"confidence"`
	PredSet          []string `json:"pred_set"`
	ModelVersion     string   `json:"model_version"`
	ThresholdVersion string   `json:"threshold_version"`
	LatencyMs        float32  `json:"latency_ms"`
	CostUSD          float64  `json:"cost_usd"`
	TokensIn         int32    `json:"tokens_in"`
	TokensOut        int32    `json:"tokens_out"`
	Cached           bool     `json:"cached"` // the LLM answer came from the cache
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body) // the client may be gone; nothing to do about it
}

// clientIP is the connection's address. Forwarded headers are not trusted: there is no
// trusted proxy in front of the gateway yet.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *server) fail(w http.ResponseWriter, c *atomic.Int64, status int, code string) {
	c.Add(1)
	writeJSON(w, status, errorBody{Error: code})
}

func (s *server) classify(w http.ResponseWriter, r *http.Request) {
	s.stats.requests.Add(1)
	if ok, wait := s.limiter.Allow(clientIP(r)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		s.fail(w, &s.stats.rateLimited, http.StatusTooManyRequests, "rate_limited")
		return
	}
	if r.URL.Query().Get("mode") != "llm_only" {
		s.fail(w, &s.stats.badRequest, http.StatusBadRequest, "unsupported_mode")
		return
	}
	text, ok := readText(w, r)
	if !ok {
		s.fail(w, &s.stats.badRequest, http.StatusBadRequest, "invalid_request")
		return
	}
	out, status, code := s.decide(r.Context(), text)
	switch status {
	case http.StatusOK:
		s.stats.ok.Add(1)
		body := toBody(out.dec)
		body.Cached = out.cached
		writeJSON(w, http.StatusOK, body)
	case http.StatusServiceUnavailable:
		s.fail(w, &s.stats.capReached, status, code)
	default:
		s.fail(w, &s.stats.upstreamError, status, code)
	}
}

// readText decodes {"text": ...}: one JSON object, no unknown fields, valid UTF-8 text of
// 1 to maxTextBytes bytes.
func readText(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	// encoding/json silently replaces invalid UTF-8, so the raw body is checked first.
	if err != nil || !utf8.Valid(raw) {
		return "", false
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var req classifyRequest
	if d.Decode(&req) != nil {
		return "", false
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return "", false
	}
	if strings.TrimSpace(req.Text) == "" || len(req.Text) > maxTextBytes {
		return "", false
	}
	return req.Text, true
}

func newTicketID() string { return "t-" + rand.Text() }

// outcome is a decision and whether its LLM answer came from the cache.
type outcome struct {
	dec    *pb.Decision
	cached bool
}

// decide runs Classify, the LLM call under the daily cap, and Finalize. Errors are logged
// without the text and answered with a generic code.
func (s *server) decide(ctx context.Context, text string) (outcome, int, string) {
	cctx, cancel := context.WithTimeout(ctx, coreTimeout)
	resp, err := s.core.Classify(cctx, &pb.ClassifyRequest{TicketId: newTicketID(), Text: text, Mode: pb.Mode_MODE_LLM_ONLY})
	cancel()
	if err != nil {
		s.log.ErrorContext(ctx, "core classify failed", "err", err)
		return outcome{}, http.StatusBadGateway, "core_unavailable"
	}
	if d := resp.GetDecision(); d != nil {
		return outcome{dec: d}, http.StatusOK, ""
	}
	need := resp.GetNeedsLlm()
	if need == nil {
		s.log.ErrorContext(ctx, "core classify returned no result")
		return outcome{}, http.StatusBadGateway, "core_unavailable"
	}
	hold, err := s.budget.Reserve(s.worstCaseUSD(len(need.GetRedactedText())))
	if err != nil {
		// Close the pending ticket: the core hands it to a human and audits that.
		if _, ferr := s.finalize(ctx, need.GetTicketId(), llm.Answer{}); ferr != nil {
			s.log.ErrorContext(ctx, "core finalize after cap failed", "err", ferr)
		}
		return outcome{}, http.StatusServiceUnavailable, "daily_cap_reached"
	}
	settled := false
	defer func() {
		if !settled {
			hold.Settle(-1) // a panic: charge the full hold rather than leak it
		}
	}()
	lctx, cancel := context.WithTimeout(ctx, llmTimeout)
	ans, err := s.llm.Classify(lctx, need.GetRedactedText())
	cancel()
	if err != nil {
		// No valid answer: Finalize with Valid=false, so the core hands the ticket to a
		// human and audits that decision.
		s.log.ErrorContext(ctx, "llm call failed", "err", err)
		s.stats.llmErrors.Add(1)
		ans = llm.Answer{}
		// A failed or abandoned call may still have been billed: charge the full hold.
		hold.Settle(-1)
	} else {
		hold.Settle(ans.CostUSD)
	}
	settled = true
	switch {
	case err != nil:
	case ans.Cached:
		s.stats.cacheHits.Add(1)
	default:
		s.stats.llmCalls.Add(1)
	}
	dec, err := s.finalize(ctx, need.GetTicketId(), ans)
	if err != nil {
		s.log.ErrorContext(ctx, "core finalize failed", "err", err)
		return outcome{}, http.StatusBadGateway, "core_unavailable"
	}
	return outcome{dec: dec, cached: ans.Cached}, http.StatusOK, ""
}

// finalize sends the answer to the core. It ignores the client going away, so a paid
// answer is still audited and the core's pending ticket is closed.
func (s *server) finalize(ctx context.Context, ticketID string, ans llm.Answer) (*pb.Decision, error) {
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), coreTimeout)
	defer cancel()
	fin, err := s.core.Finalize(fctx, &pb.FinalizeRequest{
		TicketId:  ticketID,
		Intent:    ans.Intent,
		Action:    actionEnum(ans.Action),
		Reason:    ans.Reason,
		TokensIn:  clampInt32(ans.TokensIn),
		TokensOut: clampInt32(ans.TokensOut),
		LatencyMs: float32(ans.LatencyMs),
		Valid:     ans.Valid,
		CostUsd:   ans.CostUSD,
	})
	if err != nil {
		return nil, fmt.Errorf("core finalize: %w", err)
	}
	if fin.GetDecision() == nil {
		return nil, errNoDecision
	}
	return fin.GetDecision(), nil
}

// errNoDecision means the core's Finalize reply had no decision.
var errNoDecision = errors.New("core finalize returned no decision")

// worstCaseUSD bounds one call's cost: every text byte as a token, plus the prompt bound,
// plus the most output tokens a reply may have.
func (s *server) worstCaseUSD(textBytes int) float64 {
	c, err := metrics.CallCost(textBytes+promptTokensBound, llm.MaxOutputTokens, s.prices)
	if err != nil {
		return math.Inf(1) // refused by Reserve
	}
	return c
}

func clampInt32(v int) int32 {
	return int32(max(0, min(v, math.MaxInt32)))
}

func actionEnum(a string) pb.Action {
	switch a {
	case "answer_faq":
		return pb.Action_ACTION_ANSWER_FAQ
	case "ask_details":
		return pb.Action_ACTION_ASK_DETAILS
	case "handoff_human":
		return pb.Action_ACTION_HANDOFF_HUMAN
	}
	return pb.Action_ACTION_UNSPECIFIED
}

func enumName(full, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(full, prefix))
}

func toBody(d *pb.Decision) decisionBody {
	return decisionBody{
		TicketID:         d.GetTicketId(),
		Intent:           d.GetIntent(),
		Action:           enumName(d.GetAction().String(), "ACTION_"),
		Route:            enumName(d.GetRoute().String(), "ROUTE_"),
		Reason:           d.GetReason(),
		Confidence:       d.GetConfidence(),
		PredSet:          d.GetPredSet(),
		ModelVersion:     d.GetModelVersion(),
		ThresholdVersion: d.GetThresholdVersion(),
		LatencyMs:        d.GetLatencyMs(),
		CostUSD:          d.GetCostUsd(),
		TokensIn:         d.GetTokensIn(),
		TokensOut:        d.GetTokensOut(),
	}
}

func (s *server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), healthTimeout)
	defer cancel()
	resp, err := s.core.Health(ctx, &pb.HealthRequest{})
	if err != nil || !resp.GetReady() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *server) metrics(w http.ResponseWriter, _ *http.Request) {
	spent, capUSD := s.budget.Spent()
	writeJSON(w, http.StatusOK, map[string]any{
		"requests":        s.stats.requests.Load(),
		"ok":              s.stats.ok.Load(),
		"bad_request":     s.stats.badRequest.Load(),
		"rate_limited":    s.stats.rateLimited.Load(),
		"cap_reached":     s.stats.capReached.Load(),
		"upstream_error":  s.stats.upstreamError.Load(),
		"llm_calls":       s.stats.llmCalls.Load(),
		"cache_hits":      s.stats.cacheHits.Load(),
		"llm_errors":      s.stats.llmErrors.Load(),
		"spent_usd_today": spent,
		"daily_cap_usd":   capUSD,
	})
}
