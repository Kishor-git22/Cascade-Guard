package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"

	pb "github.com/Kishor-git22/Cascade-Guard/go/gen/cascadeguard/v1"
)

const testPolicy = `critical_intents: ["lost_or_stolen_card"]
intent_actions:
  "card_arrival": answer_faq
  "lost_or_stolen_card": handoff_human
`

const testConfig = `llm:
  model: test-model
  price_per_mtok_in: 4.0
  price_per_mtok_out: 20.0
  prompt_version: v1
`

type env struct {
	dir, data string
	calls     atomic.Int32
	status    func(n int32) (int, string) // the gateway's answer to the n-th call
	auditOK   bool
	cost      float64 // cost_usd the fake gateway reports
	cached    bool    // whether it says the answer came from the cache
	gateway   string
	core      string
}

// newEnv writes n tickets (every 4th one critical), a manifest, policy and config, and
// starts a fake gateway and core.
func newEnv(t *testing.T, n int) *env {
	t.Helper()
	e := &env{dir: t.TempDir(), auditOK: true, cost: 0.006}
	e.data = filepath.Join(e.dir, "splits")
	if err := os.MkdirAll(e.data, 0o750); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	for i := range n {
		label := "card_arrival"
		if i%4 == 0 {
			label = "lost_or_stolen_card"
		}
		fmt.Fprintf(&b, `{"id":"test-%05d","text":"secret ticket %d","label":%q}`+"\n", i, i, label)
	}
	e.writeSplit(t, b.Bytes(), n)
	for name, body := range map[string]string{"policy.yaml": testPolicy, "config.yaml": testConfig} {
		if err := os.WriteFile(filepath.Join(e.dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.status = func(int32) (int, string) { return http.StatusOK, "" }
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		k := e.calls.Add(1)
		var req struct{ Text string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		code, retry := e.status(k)
		if retry != "" {
			w.Header().Set("Retry-After", retry)
		}
		w.WriteHeader(code)
		// The fake model gets every ticket right except "secret ticket 1".
		intent, action := "card_arrival", "answer_faq"
		if strings.Contains(req.Text, "ticket 0") || strings.Contains(req.Text, "ticket 4") {
			intent, action = "lost_or_stolen_card", "handoff_human"
		}
		if req.Text == "secret ticket 1" {
			intent, action = "lost_or_stolen_card", "handoff_human"
		}
		_, _ = fmt.Fprintf(w, `{"intent":%q,"action":%q,"cost_usd":%v,"tokens_in":1000,"tokens_out":100,"cached":%t}`,
			intent, action, e.cost, e.cached)
	}))
	t.Cleanup(gw.Close)
	e.gateway = gw.URL
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	gs := grpc.NewServer()
	pb.RegisterCoreServiceServer(gs, &fakeCore{e: e})
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	e.core = lis.Addr().String()
	return e
}

func (e *env) writeSplit(t *testing.T, data []byte, rows int) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(e.data, "test.jsonl"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	man := fmt.Sprintf(`{"dataset":"PolyAI/banking77","revision":"abc","files":{"test":{"path":"test.jsonl","rows":%d,"sha256":%q}}}`, rows, hex.EncodeToString(sum[:]))
	if err := os.WriteFile(filepath.Join(e.data, "MANIFEST.json"), []byte(man), 0o600); err != nil {
		t.Fatal(err)
	}
}

type fakeCore struct {
	pb.UnimplementedCoreServiceServer
	e *env
}

func (f *fakeCore) VerifyAudit(context.Context, *pb.VerifyAuditRequest) (*pb.VerifyAuditResponse, error) {
	return &pb.VerifyAuditResponse{Ok: f.e.auditOK, Rows: 8}, nil
}

func (e *env) args(extra ...string) []string {
	return append([]string{
		"-gateway", e.gateway, "-core", e.core, "-data", e.data,
		"-config", filepath.Join(e.dir, "config.yaml"), "-policy", filepath.Join(e.dir, "policy.yaml"),
		"-out", filepath.Join(e.dir, "results"), "-commit", "abc123", "-resamples", "200",
	}, extra...)
}

func (e *env) readReport(t *testing.T) (report, string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(e.dir, "results", "*_abc123_llm_only*"))
	if err != nil || len(files) != 2 {
		t.Fatalf("results files: %v %v", files, err)
	}
	var r report
	js, _ := os.ReadFile(files[0])
	if err := json.Unmarshal(js, &r); err != nil {
		t.Fatal(err)
	}
	md, _ := os.ReadFile(files[1])
	return r, string(md)
}

func TestRunWritesTheResults(t *testing.T) {
	e := newEnv(t, 8)
	var out bytes.Buffer
	if err := run(t.Context(), e.args(), &out); err != nil {
		t.Fatalf("run: %v\n%s", err, out.String())
	}
	r, md := e.readReport(t)
	if r.Tickets != 8 || r.Errors != 0 || !r.Audit.OK || r.Model != "test-model" || r.Commit != "abc123" {
		t.Fatalf("report %+v", r)
	}
	// 7 of 8 right; ticket 1 is wrongly sent to a human. Both critical tickets (0, 4) go to a human.
	if got := r.Metrics["accuracy"].Value; got != 7.0/8 {
		t.Fatalf("accuracy %v", got)
	}
	if got := r.Metrics["critical_recall"].Value; got != 1 {
		t.Fatalf("critical recall %v", got)
	}
	// 1000 × 4/1e6 + 100 × 20/1e6 = 0.006 a ticket → $6 per 1,000.
	if got := r.Metrics["cost_per_1k_usd"].Value; got < 5.999 || got > 6.001 {
		t.Fatalf("cost per 1k %v", got)
	}
	for _, want := range []string{"| Intent accuracy | 87.5% |", "| Cost per 1,000 tickets | $6.00 |", "Audit chain: verifies, 8 rows", "split SHA-256"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "secret") || strings.Contains(out.String(), "secret") {
		t.Fatal("ticket text leaked into the results or the output")
	}
}

func TestEstimateMakesNoCalls(t *testing.T) {
	e := newEnv(t, 300)
	var out bytes.Buffer
	if err := run(t.Context(), e.args("-estimate"), &out); err != nil {
		t.Fatal(err)
	}
	// 300 × (1500 × 4 + 400 × 20) / 1e6 = $4.20
	if !strings.Contains(out.String(), "300 tickets") || !strings.Contains(out.String(), "$4.20") {
		t.Fatalf("estimate output: %s", out.String())
	}
	if e.calls.Load() != 0 {
		t.Fatal("estimate called the gateway")
	}
}

func TestLargeRunsNeedAnApprovedBudget(t *testing.T) {
	e := newEnv(t, 201)
	var out bytes.Buffer
	for _, extra := range [][]string{nil, {"-approve-usd", "0"}, {"-approve-usd", "2.00"}} {
		if err := run(t.Context(), e.args(extra...), &out); !errors.Is(err, errNeedApproval) {
			t.Fatalf("%v: got %v", extra, err)
		}
	}
	// Ways round the guard: a non-number approval, or an estimate talked down to nothing.
	for _, extra := range [][]string{{"-approve-usd", "NaN"}, {"-approve-usd", "Inf"}, {"-approve-usd", "-1"},
		{"-est-tokens-in", "0", "-est-tokens-out", "0"}, {"-est-tokens-in", "499"}, {"-est-tokens-out", "49"}} {
		if err := run(t.Context(), e.args(extra...), &out); !errors.Is(err, errBadData) {
			t.Fatalf("%v: got %v", extra, err)
		}
	}
	if e.calls.Load() != 0 {
		t.Fatal("an unapproved run called the gateway")
	}
	if err := run(t.Context(), e.args("-limit", "200"), &out); err != nil {
		t.Fatalf("200 tickets need no approval: %v", err)
	}
	if err := run(t.Context(), e.args("-approve-usd", "2.82", "-out", filepath.Join(e.dir, "results2")), &out); err != nil {
		t.Fatalf("approved run: %v", err)
	}
}

func TestFreeModelNeedsNoApproval(t *testing.T) {
	e := newEnv(t, 201)
	free := strings.NewReplacer("4.0", "0", "20.0", "0", "llm:\n", "llm:\n  provider: openai_compatible\n  base_url: http://127.0.0.1:11434/v1\n").Replace(testConfig)
	if err := os.WriteFile(filepath.Join(e.dir, "config.yaml"), []byte(free), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := run(t.Context(), e.args(), &out); err != nil {
		t.Fatalf("free run: %v", err)
	}
	if !strings.Contains(out.String(), "$0.00") || e.calls.Load() != 201 {
		t.Fatalf("output %q after %d calls", out.String(), e.calls.Load())
	}
}

func TestCacheHitsComeFromTheGateway(t *testing.T) {
	e := newEnv(t, 8)
	e.cost = 0 // a free model: fresh answers cost $0 too, and are not cache hits
	if err := run(t.Context(), e.args(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if rep, _ := e.readReport(t); rep.CacheHits != 0 {
		t.Fatalf("fresh $0 answers counted as %d cache hits", rep.CacheHits)
	}
	e2 := newEnv(t, 8)
	e2.cached = true
	if err := run(t.Context(), e2.args(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if rep, _ := e2.readReport(t); rep.CacheHits != 8 {
		t.Fatalf("cache hits %d, want 8", rep.CacheHits)
	}
}

func TestBadPricesAreRefused(t *testing.T) {
	for _, bad := range []string{"-1", ".nan", ".inf", "0"} { // 0 on a non-loopback model
		e := newEnv(t, 4)
		cfg := strings.Replace(testConfig, "20.0", bad, 1)
		if err := os.WriteFile(filepath.Join(e.dir, "config.yaml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := run(t.Context(), e.args(), &bytes.Buffer{}); !errors.Is(err, errBadData) {
			t.Fatalf("price %s: got %v", bad, err)
		}
	}
}

func TestChangedSplitIsRefused(t *testing.T) {
	e := newEnv(t, 4)
	f, err := os.OpenFile(filepath.Join(e.data, "test.jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), e.args(), &bytes.Buffer{}); !errors.Is(err, errDatasetChanged) {
		t.Fatalf("got %v", err)
	}
}

func TestRateLimitIsRetried(t *testing.T) {
	e := newEnv(t, 3)
	e.status = func(n int32) (int, string) {
		if n == 1 {
			return http.StatusTooManyRequests, "1"
		}
		return http.StatusOK, ""
	}
	if err := run(t.Context(), e.args("-workers", "1"), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.readReport(t); r.Tickets != 3 || r.Errors != 0 || e.calls.Load() != 4 {
		t.Fatalf("tickets %d errors %d calls %d", r.Tickets, r.Errors, e.calls.Load())
	}
}

func TestCapStopsTheRun(t *testing.T) {
	e := newEnv(t, 10)
	e.status = func(n int32) (int, string) {
		if n > 3 {
			return http.StatusServiceUnavailable, ""
		}
		return http.StatusOK, ""
	}
	err := run(t.Context(), e.args("-workers", "1"), &bytes.Buffer{})
	if !errors.Is(err, errNeedApproval) {
		t.Fatalf("got %v", err)
	}
	r, md := e.readReport(t)
	if !r.StoppedByCap || !r.Partial || r.Tickets != 3 || !strings.Contains(md, "stopped early by the daily cap") {
		t.Fatalf("report %+v", r)
	}
	if files, _ := filepath.Glob(filepath.Join(e.dir, "results", "*_partial.json")); len(files) != 1 {
		t.Fatalf("partial run not marked in the file name: %v", files)
	}
}

func TestInFlightTicketsCutOffByTheCapAreNotScored(t *testing.T) {
	e := newEnv(t, 20)
	e.status = func(n int32) (int, string) {
		if n == 4 {
			return http.StatusServiceUnavailable, ""
		}
		if n > 4 {
			time.Sleep(300 * time.Millisecond) // still in flight when the cap stops the run
		}
		return http.StatusOK, ""
	}
	if err := run(t.Context(), e.args("-workers", "4"), &bytes.Buffer{}); !errors.Is(err, errNeedApproval) {
		t.Fatalf("got %v", err)
	}
	r, _ := e.readReport(t)
	if r.Errors != 0 {
		t.Fatalf("%d cut-off tickets were scored as errors", r.Errors)
	}
	if r.Tickets > 3 {
		t.Fatalf("%d tickets scored; at most the 3 answered before the cap", r.Tickets)
	}
}

func TestRetryWaitsAreNotLatency(t *testing.T) {
	e := newEnv(t, 2)
	e.status = func(n int32) (int, string) {
		if n == 1 {
			return http.StatusTooManyRequests, "1"
		}
		return http.StatusOK, ""
	}
	if err := run(t.Context(), e.args("-workers", "1"), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if r, _ := e.readReport(t); r.Metrics["latency_p95_ms"].Value >= 500 {
		t.Fatalf("p95 %v ms includes the 1 s rate-limit wait", r.Metrics["latency_p95_ms"].Value)
	}
}

func TestResultsAreNeverOverwritten(t *testing.T) {
	e := newEnv(t, 2)
	if err := run(t.Context(), e.args(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), e.args(), &bytes.Buffer{}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second run with the same name: %v", err)
	}
}

func TestLabelsOutsideThePolicyAreRefused(t *testing.T) {
	e := newEnv(t, 1)
	e.writeSplit(t, []byte(`{"id":"test-00000","text":"x","label":"not_an_intent"}`+"\n"), 1)
	if err := run(t.Context(), e.args(), &bytes.Buffer{}); !errors.Is(err, errBadData) {
		t.Fatalf("got %v", err)
	}
	if e.calls.Load() != 0 {
		t.Fatal("called the gateway with an unmapped label")
	}
}

func TestGatewayErrorsCountAsWrong(t *testing.T) {
	e := newEnv(t, 4)
	e.status = func(n int32) (int, string) {
		if n == 2 {
			return http.StatusBadGateway, ""
		}
		return http.StatusOK, ""
	}
	if err := run(t.Context(), e.args("-workers", "1"), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	// With one worker the failed 2nd call is ticket 1, the fake's one wrong answer, so
	// tickets 0, 2 and 3 are right: the error is scored as wrong, not dropped.
	if r, _ := e.readReport(t); r.Errors != 1 || r.Tickets != 4 || r.Metrics["accuracy"].Value != 0.75 {
		t.Fatalf("report %+v", r)
	}
}

func TestBrokenAuditFailsTheRun(t *testing.T) {
	e := newEnv(t, 2)
	e.auditOK = false
	if err := run(t.Context(), e.args(), &bytes.Buffer{}); !errors.Is(err, errAuditBroken) {
		t.Fatalf("got %v", err)
	}
	if _, md := e.readReport(t); !strings.Contains(md, "Audit chain: **broken**") {
		t.Fatal("broken chain not reported")
	}
}

func TestBadFlagsAreRefused(t *testing.T) {
	e := newEnv(t, 1)
	for _, extra := range [][]string{{"-workers", "0"}, {"-workers", "99"}, {"-limit", "-1"}, {"-nope"}} {
		if err := run(t.Context(), e.args(extra...), &bytes.Buffer{}); err == nil {
			t.Errorf("%v accepted", extra)
		}
	}
}

func TestBlankCommitNameFallsBack(t *testing.T) {
	e := newEnv(t, 1)
	if err := run(t.Context(), e.args("-commit", "../.."), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if files, _ := filepath.Glob(filepath.Join(e.dir, "results", "*_unknown_llm_only.json")); len(files) != 1 {
		t.Fatalf("files %v", files)
	}
}

func TestUnreachableCoreStillWritesTheReport(t *testing.T) {
	e := newEnv(t, 3)
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	e.core = ln.Addr().String()
	_ = ln.Close() // nothing listens here now
	if err := run(t.Context(), e.args(), &bytes.Buffer{}); err == nil {
		t.Fatal("run passed without an audit check")
	}
	r, md := e.readReport(t)
	if !r.Audit.Unchecked || r.Audit.OK || !r.Partial || r.Tickets != 3 {
		t.Fatalf("report %+v", r)
	}
	if !strings.Contains(md, "not checked (core unreachable)") {
		t.Fatalf("markdown:\n%s", md)
	}
	if files, _ := filepath.Glob(filepath.Join(e.dir, "results", "*_partial.json")); len(files) != 1 {
		t.Fatalf("not marked partial: %v", files)
	}
}
