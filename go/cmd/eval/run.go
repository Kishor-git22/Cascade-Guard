package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/Kishor-git22/Cascade-Guard/go/gen/cascadeguard/v1"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

const (
	// approvalFreeCalls is the most LLM calls a run may make without an approved budget.
	approvalFreeCalls = 200
	// minEstIn and minEstOut floor the per-call estimate, so it cannot be talked down to
	// nothing: the system prompt alone is several hundred tokens.
	minEstIn  = 500
	minEstOut = 50
)

var (
	errNeedApproval = errors.New("run needs an approved budget")
	errAuditBroken  = errors.New("audit chain does not verify")
)

type options struct {
	gateway, core, data, config, policy, out, commit string
	limit, workers                                   int
	estimate                                         bool
	approveUSD                                       float64
	estIn, estOut                                    int
	resamples                                        int
	seed                                             uint64
	maxRetries                                       int
}

func parseFlags(args []string, w io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("eval", flag.ContinueOnError)
	fs.SetOutput(w)
	fs.StringVar(&o.gateway, "gateway", "http://127.0.0.1:8080", "gateway base URL")
	fs.StringVar(&o.core, "core", "127.0.0.1:50051", "Rust core gRPC address, for the audit check")
	fs.StringVar(&o.data, "data", "data/splits", "directory with test.jsonl and MANIFEST.json")
	fs.StringVar(&o.config, "config", "config.yaml", "config.yaml, for the model and prices")
	fs.StringVar(&o.policy, "policy", "policy/policy.yaml", "policy.yaml, for actions and critical intents")
	fs.StringVar(&o.out, "out", "results", "directory for the results files")
	fs.StringVar(&o.commit, "commit", "unknown", "git commit recorded in the results")
	fs.IntVar(&o.limit, "limit", 0, "score only the first N tickets (0 = all)")
	fs.IntVar(&o.workers, "workers", 4, "requests in flight")
	fs.BoolVar(&o.estimate, "estimate", false, "print the cost estimate and stop")
	fs.Float64Var(&o.approveUSD, "approve-usd", 0, "approved budget in USD; required above 200 tickets")
	fs.IntVar(&o.estIn, "est-tokens-in", 1500, "estimated input tokens a call")
	fs.IntVar(&o.estOut, "est-tokens-out", 400, "estimated output tokens a call")
	fs.IntVar(&o.resamples, "resamples", 1000, "bootstrap resamples")
	fs.Uint64Var(&o.seed, "seed", 42, "bootstrap seed")
	fs.IntVar(&o.maxRetries, "max-retries", 5, "retries of a rate-limited request")
	if err := fs.Parse(args); err != nil {
		return o, fmt.Errorf("flags: %w", err)
	}
	if o.workers < 1 || o.workers > 32 || o.limit < 0 || o.resamples < 1 {
		return o, fmt.Errorf("flag out of range: %w", errBadData)
	}
	if o.estIn < minEstIn || o.estOut < minEstOut {
		return o, fmt.Errorf("estimate floor is %d in / %d out tokens a call: %w", minEstIn, minEstOut, errBadData)
	}
	if math.IsNaN(o.approveUSD) || math.IsInf(o.approveUSD, 0) || o.approveUSD < 0 {
		return o, fmt.Errorf("-approve-usd must be a finite, non-negative amount: %w", errBadData)
	}
	return o, nil
}

func run(ctx context.Context, args []string, w io.Writer) error {
	o, err := parseFlags(args, w)
	if err != nil {
		return err
	}
	tickets, man, sum, err := loadTest(o.data)
	if err != nil {
		return err
	}
	pol, err := loadPolicy(o.policy)
	if err != nil {
		return err
	}
	cfg, err := loadEvalConfig(o.config)
	if err != nil {
		return err
	}
	if o.limit > 0 && o.limit < len(tickets) {
		tickets = tickets[:o.limit]
	}
	prices := metrics.Prices{InPerMTok: cfg.LLM.PriceIn, OutPerMTok: cfg.LLM.PriceOut}
	perCall, err := metrics.CallCost(o.estIn, o.estOut, prices)
	if err != nil {
		return fmt.Errorf("estimate: %w", err)
	}
	est := perCall * float64(len(tickets))
	_, _ = fmt.Fprintf(w, "estimate: %d tickets, up to %d LLM calls, about $%.2f (%d in / %d out tokens a call, %s)\n",
		len(tickets), len(tickets), est, o.estIn, o.estOut, cfg.LLM.Model)
	if o.estimate {
		return nil
	}
	if err := pol.covers(tickets); err != nil {
		return err
	}
	if len(tickets) > approvalFreeCalls && (o.approveUSD <= 0 || o.approveUSD < est) {
		return fmt.Errorf("%d tickets, estimate $%.2f, approved $%.2f: %w", len(tickets), est, o.approveUSD, errNeedApproval)
	}

	outcomes, st := score(ctx, o, tickets, pol)
	// An unreachable core must not throw away a scored run: record the audit as
	// unchecked, write the report, then fail.
	audit, auditErr := verifyAudit(ctx, o.core)
	if auditErr != nil {
		audit = auditResult{Unchecked: true}
	}
	rep := buildReport(o, cfg, man, sum, outcomes, st, audit, prices)
	paths, err := writeReport(o.out, rep)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "wrote %s and %s\n", paths[0], paths[1])
	if auditErr != nil {
		return auditErr
	}
	if !audit.OK {
		return errAuditBroken
	}
	if st.stoppedByCap {
		return fmt.Errorf("stopped by the gateway's daily cap after %d of %d tickets: %w", st.done, len(tickets), errNeedApproval)
	}
	if st.interrupted {
		return fmt.Errorf("interrupted after %d of %d tickets: %w", st.done, len(tickets), ctx.Err())
	}
	return nil
}

type runStats struct {
	done, errors, cacheHits   int
	stoppedByCap, interrupted bool
}

type decision struct {
	Intent    string  `json:"intent"`
	Action    string  `json:"action"`
	CostUSD   float64 `json:"cost_usd"`
	TokensIn  int     `json:"tokens_in"`
	TokensOut int     `json:"tokens_out"`
}

var errCap = errors.New("daily cap reached")

// score sends every ticket through the gateway. Ticket text is never logged.
func score(ctx context.Context, o options, tickets []ticket, pol policy) ([]metrics.Outcome, runStats) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client := &http.Client{Timeout: 90 * time.Second}
	outcomes := make([]metrics.Outcome, len(tickets))
	var mu sync.Mutex
	var st runStats
	jobs := make(chan int)
	var wg sync.WaitGroup
	for range o.workers {
		wg.Go(func() {
			for i := range jobs {
				t := tickets[i]
				ga, crit := pol.goldAction(t.Label)
				out := metrics.Outcome{Gold: t.Label, GoldAction: ga, Critical: crit}
				d, took, err := classify(ctx, client, o.gateway, t.Text, o.maxRetries)
				mu.Lock()
				// A ticket refused by the cap, or cut off by the run stopping, has no answer
				// to score, so it is left out rather than counted as wrong.
				unscored := errors.Is(err, errCap) || (err != nil && ctx.Err() != nil)
				switch {
				case errors.Is(err, errCap):
					st.stoppedByCap = true
					cancel()
				case unscored:
				case err != nil:
					st.errors++
				default:
					out.Pred, out.PredAction, out.OK = d.Intent, d.Action, true
					out.LatencyMs = float64(took.Microseconds()) / 1000
					out.TokensIn, out.TokensOut = d.TokensIn, d.TokensOut
					if d.CostUSD == 0 && d.TokensIn > 0 {
						st.cacheHits++
					}
				}
				if !unscored {
					st.done++
					outcomes[i] = out
				}
				mu.Unlock()
			}
		})
	}
feed:
	for i := range tickets {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
	st.interrupted = !st.stoppedByCap && ctx.Err() != nil
	if st.stoppedByCap || st.interrupted {
		// Score only the tickets that were attempted, in order.
		n := 0
		for _, x := range outcomes {
			if x.Gold != "" {
				outcomes[n] = x
				n++
			}
		}
		outcomes = outcomes[:n]
	}
	return outcomes, st
}

func classify(ctx context.Context, c *http.Client, base, text string, retries int) (decision, time.Duration, error) {
	body, err := json.Marshal(map[string]string{"text": text})
	if err != nil {
		return decision{}, 0, fmt.Errorf("encode request: %w", err)
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/classify?mode=llm_only", bytes.NewReader(body))
		if err != nil {
			return decision{}, 0, fmt.Errorf("build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		start := time.Now()
		resp, err := c.Do(req)
		if err != nil {
			return decision{}, 0, fmt.Errorf("gateway request: %w", err)
		}
		var d decision
		decErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&d)
		_ = resp.Body.Close()
		took := time.Since(start) // this attempt only; rate-limit waits are not latency
		switch resp.StatusCode {
		case http.StatusOK:
			if decErr != nil {
				return decision{}, 0, fmt.Errorf("decode decision: %w", decErr)
			}
			return d, took, nil
		case http.StatusServiceUnavailable:
			return decision{}, 0, errCap
		case http.StatusTooManyRequests:
			if attempt >= retries {
				return decision{}, 0, fmt.Errorf("gateway: still rate limited after %d retries", retries)
			}
			wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			select {
			case <-time.After(time.Duration(min(max(wait, 1), 60)) * time.Second):
			case <-ctx.Done():
				return decision{}, 0, fmt.Errorf("wait for rate limit: %w", ctx.Err())
			}
		default:
			return decision{}, 0, fmt.Errorf("gateway status %d", resp.StatusCode)
		}
	}
}

type auditResult struct {
	OK        bool   `json:"ok"`
	Rows      uint64 `json:"rows"`
	Unchecked bool   `json:"unchecked"` // the core could not be reached
}

func verifyAudit(ctx context.Context, addr string) (auditResult, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return auditResult{}, fmt.Errorf("core client: %w", err)
	}
	defer func() { _ = conn.Close() }()
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	r, err := pb.NewCoreServiceClient(conn).VerifyAudit(cctx, &pb.VerifyAuditRequest{})
	if err != nil {
		return auditResult{}, fmt.Errorf("verify audit: %w", err)
	}
	return auditResult{OK: r.GetOk(), Rows: r.GetRows()}, nil
}
