// Command gateway is the CascadeGuard public HTTP API: rate limit, daily USD cap,
// LLM client and dashboard. It calls the Rust core over gRPC.
//
// Settings come from the environment:
//   - CG_GATEWAY_ADDR: listen address, default 127.0.0.1:8080. There is no caller
//     authentication yet (#36, #37), so keep it on loopback.
//   - CG_CORE_ADDR: the Rust core, default 127.0.0.1:50051 (plain gRPC on loopback).
//   - CG_CONFIG and CG_POLICY_PATH: default config.yaml and policy/policy.yaml.
//   - CG_LLM_CACHE: the LLM answer cache, default data/llm-cache.
//   - CG_LLM_MODEL: overrides llm.model from config.yaml (the eval CLI does not read it).
//   - The LLM key, if the provider needs one: read only by the LLM client, from the
//     variable llm.api_key_env names (ANTHROPIC_API_KEY by default for provider anthropic).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/Kishor-git22/Cascade-Guard/go/gen/cascadeguard/v1"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/limits"
	"github.com/Kishor-git22/Cascade-Guard/go/internal/llm"
)

func main() {
	os.Exit(mainCode())
}

func mainCode() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "gateway: %v\n", err)
		return 1
	}
	return 0
}

func setting(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func run(ctx context.Context) error {
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := loadConfig(setting("CG_CONFIG", "config.yaml"), setting("CG_POLICY_PATH", "policy/policy.yaml"))
	if err != nil {
		return err
	}
	provider, err := llm.New(llm.Config{
		Provider: cfg.Provider, BaseURL: cfg.BaseURL, APIKeyEnv: cfg.APIKeyEnv,
		Model: cfg.Model, PromptVersion: cfg.PromptVersion, Intents: cfg.Intents, Prices: cfg.Prices,
	})
	if err != nil {
		return fmt.Errorf("llm client: %w", err)
	}
	cache, err := llm.NewCache(setting("CG_LLM_CACHE", "data/llm-cache"), provider,
		llm.CacheIdentity(cfg.Provider, cfg.BaseURL, cfg.Model), cfg.PromptVersion)
	if err != nil {
		return fmt.Errorf("llm cache: %w", err)
	}
	defer func() { _ = cache.Close() }()
	conn, err := grpc.NewClient(setting("CG_CORE_ADDR", "127.0.0.1:50051"), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return fmt.Errorf("core client: %w", err)
	}
	defer func() { _ = conn.Close() }()
	s := &server{
		core:    pb.NewCoreServiceClient(conn),
		llm:     cache,
		limiter: limits.NewIPLimiter(cfg.PerIPPerMin),
		budget:  limits.NewBudget(cfg.DailyUSDCap),
		prices:  cfg.Prices,
		log:     log,
	}
	return serve(ctx, newHTTPServer(setting("CG_GATEWAY_ADDR", "127.0.0.1:8080"), s.routes()), log)
}

func newHTTPServer(addr string, h http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      llmTimeout + 2*coreTimeout + 5*time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
}

// serve runs srv until ctx is done, then shuts it down, letting requests in flight finish.
func serve(ctx context.Context, srv *http.Server, log *slog.Logger) error {
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("gateway listening", "addr", srv.Addr)
	select {
	case err := <-errc:
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("http server: %w", err)
	}
	return nil
}
