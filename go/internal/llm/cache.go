package llm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"golang.org/x/sync/singleflight"
)

// SharedCallTimeout bounds a provider call made on behalf of every waiting caller.
const SharedCallTimeout = 60 * time.Second

// ErrCacheDirTooOpen means the cache directory is readable or writable by other users.
var ErrCacheDirTooOpen = errors.New("llm cache dir must not be accessible to other users")

// Cache wraps a Provider and stores each answer on disk, keyed by
// sha256(model, prompt version, provider fingerprint, redacted text), so an eval pays for each call once. Files hold
// only the answer, never the text. All file access goes through an os.Root, so it cannot
// leave the cache directory.
type Cache struct {
	root          *os.Root
	inner         Provider
	model         string
	promptVersion string
	spec          string
	check         answerChecker
	calls         singleflight.Group
}

// answerChecker is implemented by providers whose prompt and allowed answers can change
// without a prompt version bump. The fingerprint goes into the cache key, and cached
// answers are checked against the current allowed sets.
type answerChecker interface {
	Fingerprint() string
	Allows(intent, action string) bool
}

// NewCache opens dir, creating it with mode 0700 if needed. An existing dir that group or
// other users can access is refused.
func NewCache(dir string, inner Provider, model, promptVersion string) (*Cache, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create llm cache dir: %w", err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("stat llm cache dir: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("llm cache dir mode %v: %w", info.Mode().Perm(), ErrCacheDirTooOpen)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open llm cache dir: %w", err)
	}
	c := &Cache{root: root, inner: inner, model: model, promptVersion: promptVersion}
	if chk, ok := inner.(answerChecker); ok {
		c.check, c.spec = chk, chk.Fingerprint()
	}
	return c, nil
}

// Close releases the cache directory.
func (c *Cache) Close() error {
	if err := c.root.Close(); err != nil {
		return fmt.Errorf("close llm cache dir: %w", err)
	}
	return nil
}

// CacheIdentity names the model a cache stores answers for: the provider, its base URL and
// the model name, never the key. Pass it as NewCache's model, so two endpoints serving a
// model of the same name never share answers.
func CacheIdentity(provider, baseURL, model string) string {
	return model + "@" + Key(provider, baseURL, model)[:16]
}

// Key is the cache key for one call: a sha256 over the parts, each ended by a zero byte.
func Key(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Classify returns the cached answer when there is one, otherwise calls the inner provider
// and stores its answer. Errors are not cached. An unreadable, corrupt or no longer allowed
// entry is a miss. A failed write is logged, not returned: the paid answer is still used.
func (c *Cache) Classify(ctx context.Context, redactedText string) (Answer, error) {
	name := Key(c.model, c.promptVersion, c.spec, redactedText) + ".json"
	if data, err := c.root.ReadFile(name); err == nil {
		var ans Answer
		if json.Unmarshal(data, &ans) == nil && c.usable(ans) {
			return c.free(ans), nil
		}
	}
	// Identical calls in flight share one paid call; the callers that waited paid nothing.
	// The shared call runs on its own context, so one caller leaving does not fail the
	// others; each caller still stops waiting when its own context ends. Only the caller
	// whose function runs sets paid.
	paid := false
	ch := c.calls.DoChan(name, func() (any, error) {
		paid = true
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), SharedCallTimeout)
		defer cancel()
		ans, err := c.inner.Classify(sctx, redactedText)
		if err != nil {
			return Answer{}, fmt.Errorf("llm provider: %w", err)
		}
		if err := c.store(name, ans); err != nil {
			// The error names only the hashed file, never the text.
			slog.WarnContext(ctx, "llm cache write failed", "err", err)
		}
		return ans, nil
	})
	var res singleflight.Result
	select {
	case res = <-ch:
	case <-ctx.Done():
		return Answer{}, fmt.Errorf("llm cache wait: %w", ctx.Err())
	}
	ans, _ := res.Val.(Answer)
	if res.Err != nil {
		return Answer{}, fmt.Errorf("llm cache: %w", res.Err)
	}
	if !paid {
		return c.free(ans), nil
	}
	return ans, nil
}

// free marks an answer this caller did not pay for: no cost or latency. The token counts
// still describe the answer, so an eval can price it.
func (c *Cache) free(ans Answer) Answer {
	ans.Cached = true
	ans.CostUSD, ans.LatencyMs = 0, 0
	return ans
}

// usable reports whether a cached answer may be served: an invalid answer always may; a
// valid one needs a non-empty intent and action that the provider still allows.
func (c *Cache) usable(ans Answer) bool {
	if !ans.Valid {
		return ans.Intent == "" && ans.Action == ""
	}
	if ans.Intent == "" || ans.Action == "" {
		return false
	}
	return c.check == nil || c.check.Allows(ans.Intent, ans.Action)
}

// store writes the answer atomically: a new private temp file, then a rename.
func (c *Cache) store(name string, ans Answer) (err error) {
	data, err := json.Marshal(ans)
	if err != nil {
		return fmt.Errorf("encode llm cache entry: %w", err)
	}
	tmp := ".tmp-" + rand.Text()
	f, err := c.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create llm cache entry: %w", err)
	}
	defer func() {
		// After a successful rename the temp name is gone; only clean up on failure.
		if err != nil {
			err = errors.Join(err, ignoreNotExist(c.root.Remove(tmp)))
		}
	}()
	if _, err = f.Write(data); err != nil {
		return errors.Join(fmt.Errorf("write llm cache entry: %w", err), f.Close())
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("close llm cache entry: %w", err)
	}
	if err = c.root.Rename(tmp, name); err != nil {
		return fmt.Errorf("store llm cache entry: %w", err)
	}
	return nil
}

func ignoreNotExist(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
