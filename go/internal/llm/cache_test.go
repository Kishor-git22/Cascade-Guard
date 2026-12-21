package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingProvider is a fake Provider that counts calls and can fail.
type countingProvider struct {
	calls atomic.Int32
	err   error
}

func (c *countingProvider) Classify(_ context.Context, _ string) (Answer, error) {
	c.calls.Add(1)
	if c.err != nil {
		return Answer{}, c.err
	}
	return Answer{Intent: "card_arrival", Action: "answer_faq", Reason: "r", TokensIn: 10, CostUSD: 0.001, Valid: true}, nil
}

func newCache(t *testing.T, inner Provider) (*Cache, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "llm-cache")
	c, err := NewCache(dir, inner, "claude-opus-5-5", "v1")
	if err != nil {
		t.Fatalf("NewCache: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c, dir
}

func TestCacheHitSkipsTheNetwork(t *testing.T) {
	f := newFakeAPI(t)
	c, _ := newCache(t, newTestProvider(t, f))
	first, err := c.Classify(context.Background(), "where is my card")
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	second, err := c.Classify(context.Background(), "where is my card")
	if err != nil {
		t.Fatalf("second call: %v", err)
	}
	if got := f.calls.Load(); got != 1 {
		t.Fatalf("network calls = %d, want 1", got)
	}
	if first.Cached || !second.Cached {
		t.Fatalf("cached flags: first=%v second=%v", first.Cached, second.Cached)
	}
	if first.CostUSD == 0 || second.CostUSD != 0 || second.LatencyMs != 0 {
		t.Fatalf("a hit must cost nothing: first %+v, second %+v", first, second)
	}
	if second.TokensIn == 0 || second.TokensIn != first.TokensIn || second.TokensOut != first.TokensOut {
		t.Fatalf("a hit must keep the answer's tokens: first %+v, second %+v", first, second)
	}
	first.CostUSD, first.LatencyMs = 0, 0
	second.Cached = false
	if first != second {
		t.Fatalf("cached answer differs: %+v vs %+v", first, second)
	}
}

func TestCacheKeyCoversModelPromptAndText(t *testing.T) {
	base := Key("m", "v1", "text")
	for _, other := range []string{Key("m2", "v1", "text"), Key("m", "v2", "text"), Key("m", "v1", "text2"), Key("mv", "1", "text")} {
		if other == base {
			t.Fatalf("key collision: %s", other)
		}
	}
	if Key("m", "v1", "text") != base {
		t.Fatal("key is not stable")
	}
}

func TestCacheFilesArePrivateAndHoldNoText(t *testing.T) {
	inner := &countingProvider{}
	c, dir := newCache(t, inner)
	if _, err := c.Classify(context.Background(), "my card <CARD> was blocked"); err != nil {
		t.Fatalf("Classify: %v", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, err = %v", entries, err)
	}
	path := filepath.Join(dir, entries[0].Name())
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v", fi.Mode().Perm())
	}
	data, err := c.root.ReadFile(entries[0].Name())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "my card") || strings.Contains(string(data), "<CARD>") {
		t.Fatalf("cache file holds the text: %s", data)
	}
}

func TestCorruptEntryIsAMissAndErrorsAreNotCached(t *testing.T) {
	inner := &countingProvider{}
	c, dir := newCache(t, inner)
	_ = dir
	if err := c.root.WriteFile(Key("claude-opus-5-5", "v1", "hi")+".json", []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ans, err := c.Classify(context.Background(), "hi")
	if err != nil || ans.Cached || inner.calls.Load() != 1 {
		t.Fatalf("corrupt entry: ans=%+v err=%v calls=%d", ans, err, inner.calls.Load())
	}

	failing := &countingProvider{err: errors.New("upstream down")}
	c2, dir2 := newCache(t, failing)
	for range 2 {
		if _, err := c2.Classify(context.Background(), "hi"); err == nil {
			t.Fatal("expected the inner error")
		}
	}
	if failing.calls.Load() != 2 {
		t.Fatalf("an error was cached: calls = %d", failing.calls.Load())
	}
	if entries, _ := os.ReadDir(dir2); len(entries) != 0 {
		t.Fatalf("cache wrote entries on error: %v", entries)
	}
}

func TestInvalidAnswersAreCached(t *testing.T) {
	f := newFakeAPI(t)
	f.reply = `{"intent":"buy_bitcoin","action":"answer_faq","reason":"x"}`
	c, _ := newCache(t, newTestProvider(t, f))
	for range 2 {
		ans, err := c.Classify(context.Background(), "hi")
		if err != nil || ans.Valid {
			t.Fatalf("ans=%+v err=%v", ans, err)
		}
	}
	if f.calls.Load() != 1 {
		t.Fatalf("an invalid answer costs money once: calls = %d", f.calls.Load())
	}
}

func TestOpenCacheDirsAreRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shared")
	// Simulate a shared dir: group-readable, as a careless umask or a manual mkdir leaves it.
	if err := os.Mkdir(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCache(dir, &countingProvider{}, "m", "v1"); !errors.Is(err, ErrCacheDirTooOpen) {
		t.Fatalf("got %v", err)
	}
}

func TestStaleOrEmptyEntriesAreMisses(t *testing.T) {
	f := newFakeAPI(t)
	c, _ := newCache(t, newTestProvider(t, f))
	for name, ans := range map[string]Answer{
		"intent no longer allowed": {Intent: "old_intent", Action: "answer_faq", Valid: true},
		"empty valid answer":       {Valid: true},
		"invalid with an intent":   {Intent: "card_arrival", Action: "answer_faq"},
	} {
		data, err := json.Marshal(ans)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.root.WriteFile(Key(c.model, c.promptVersion, c.spec, name)+".json", data, 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := c.Classify(context.Background(), name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got.Cached || !got.Valid || got.Intent != "card_arrival" {
			t.Errorf("%s: served stale entry %+v", name, got)
		}
	}
	if got := f.calls.Load(); got != 3 {
		t.Fatalf("network calls = %d, want 3", got)
	}
}

func TestFailedCacheWriteKeepsThePaidAnswer(t *testing.T) {
	inner := &countingProvider{}
	c, dir := newCache(t, inner)
	// A closed root makes every cache read and write fail.
	if err := c.root.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := c.Classify(context.Background(), "hi")
	if err != nil || !got.Valid || got.Cached {
		t.Fatalf("got %+v, %v", got, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("unexpected files: %v", entries)
	}
}

// blockingProvider holds every call until release is closed.
type blockingProvider struct {
	countingProvider
	release chan struct{}
}

func (b *blockingProvider) Classify(ctx context.Context, text string) (Answer, error) {
	<-b.release
	return b.countingProvider.Classify(ctx, text)
}

func TestConcurrentIdenticalCallsPayOnce(t *testing.T) {
	inner := &blockingProvider{release: make(chan struct{})}
	c, _ := newCache(t, inner)
	const n = 8
	results := make(chan Answer, n)
	var started sync.WaitGroup
	for range n {
		started.Add(1)
		go func() {
			started.Done()
			ans, err := c.Classify(context.Background(), "same text")
			if err != nil {
				t.Error(err)
			}
			results <- ans
		}()
	}
	started.Wait()
	time.Sleep(50 * time.Millisecond) // let the callers join the in-flight call
	close(inner.release)
	paid := 0
	for range n {
		if ans := <-results; ans.CostUSD > 0 {
			paid++
		}
	}
	// Callers that arrived after the first finished read the disk cache; either way only
	// one call is paid.
	if got := inner.calls.Load(); got != 1 || paid != 1 {
		t.Fatalf("provider calls %d, paid answers %d, want 1 and 1", got, paid)
	}
}

// ctxProvider blocks until release, then fails if its own context has ended.
type ctxProvider struct {
	countingProvider
	release chan struct{}
}

func (p *ctxProvider) Classify(ctx context.Context, text string) (Answer, error) {
	<-p.release
	if err := ctx.Err(); err != nil {
		return Answer{}, fmt.Errorf("provider: %w", err)
	}
	return p.countingProvider.Classify(ctx, text)
}

func TestFirstCallerLeavingDoesNotFailOthers(t *testing.T) {
	inner := &ctxProvider{release: make(chan struct{})}
	c, _ := newCache(t, inner)
	firstCtx, cancelFirst := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, err := c.Classify(firstCtx, "same")
		firstErr <- err
	}()
	time.Sleep(20 * time.Millisecond) // the first caller starts the shared call
	second := make(chan error, 1)
	go func() {
		ans, err := c.Classify(context.Background(), "same")
		if err == nil && !ans.Valid {
			err = errors.New("invalid answer")
		}
		second <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancelFirst()
	if err := <-firstErr; !errors.Is(err, context.Canceled) {
		t.Fatalf("first caller: %v, want canceled", err)
	}
	close(inner.release)
	if err := <-second; err != nil {
		t.Fatalf("second caller failed after the first left: %v", err)
	}
	if got := inner.calls.Load(); got != 1 {
		t.Fatalf("provider calls %d, want 1", got)
	}
}

func TestCacheIdentitySeparatesEndpoints(t *testing.T) {
	local := CacheIdentity(ProviderOpenAICompatible, "http://127.0.0.1:11434/v1", "llama3")
	hosted := CacheIdentity(ProviderOpenAICompatible, "https://api.example.com/v1", "llama3")
	claude := CacheIdentity(ProviderAnthropic, "http://127.0.0.1:11434/v1", "llama3")
	if local == hosted || local == claude || hosted == claude {
		t.Fatalf("identities collide: %s %s %s", local, hosted, claude)
	}
	if local != CacheIdentity(ProviderOpenAICompatible, "http://127.0.0.1:11434/v1", "llama3") {
		t.Fatal("identity is not stable")
	}
	dir := filepath.Join(t.TempDir(), "llm-cache")
	inner := &countingProvider{}
	a, err := NewCache(dir, inner, local, "v1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Classify(context.Background(), "where is my card"); err != nil {
		t.Fatal(err)
	}
	_ = a.Close()
	b, err := NewCache(dir, inner, hosted, "v1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = b.Close() }()
	if _, err := b.Classify(context.Background(), "where is my card"); err != nil {
		t.Fatal(err)
	}
	if inner.calls.Load() != 2 {
		t.Fatalf("another endpoint's answer was reused: %d calls", inner.calls.Load())
	}
}
