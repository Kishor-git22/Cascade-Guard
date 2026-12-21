package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

type report struct {
	Date          string                      `json:"date"`
	Commit        string                      `json:"commit"`
	Mode          string                      `json:"mode"`
	Model         string                      `json:"model"`
	PromptVersion string                      `json:"prompt_version"`
	Dataset       string                      `json:"dataset"`
	Revision      string                      `json:"revision"`
	SplitSHA256   string                      `json:"split_sha256"`
	Tickets       int                         `json:"tickets"`
	Errors        int                         `json:"errors"`
	CacheHits     int                         `json:"cache_hits"`
	StoppedByCap  bool                        `json:"stopped_by_cap"`
	Partial       bool                        `json:"partial"`
	Resamples     int                         `json:"resamples"`
	Seed          uint64                      `json:"seed"`
	Metrics       map[string]metrics.Interval `json:"metrics"`
	Audit         auditResult                 `json:"audit"`
}

// measures lists the reported measures in table order.
var measures = []struct{ key, label, unit string }{
	{"accuracy", "Intent accuracy", "%"},
	{"macro_f1", "Macro-F1", "%"},
	{"action_accuracy", "Action accuracy", "%"},
	{"critical_recall", "Critical-intent recall", "%"},
	{"cost_per_1k_usd", "Cost per 1,000 tickets", "$"},
	{"latency_p50_ms", "Latency p50", "ms"},
	{"latency_p95_ms", "Latency p95", "ms"},
}

func buildReport(o options, cfg evalConfig, m manifest, sum string, out []metrics.Outcome, st runStats, audit auditResult, prices metrics.Prices) report {
	stats := map[string]metrics.Stat{
		"accuracy":        metrics.Accuracy,
		"macro_f1":        metrics.MacroF1,
		"action_accuracy": metrics.ActionAccuracy,
		"critical_recall": metrics.CriticalRecall,
		"cost_per_1k_usd": metrics.CostPer1k(prices),
		"latency_p50_ms":  metrics.LatencyPercentile(50),
		"latency_p95_ms":  metrics.LatencyPercentile(95),
	}
	r := report{
		Date: time.Now().UTC().Format(time.DateOnly), Commit: o.commit, Mode: "llm_only",
		Model: cfg.LLM.Model, PromptVersion: cfg.LLM.PromptVersion,
		Dataset: m.Dataset + " test", Revision: m.Revision, SplitSHA256: sum,
		Tickets: len(out), Errors: st.errors, CacheHits: st.cacheHits, StoppedByCap: st.stoppedByCap,
		Partial:   st.stoppedByCap || st.interrupted || audit.Unchecked,
		Resamples: o.resamples, Seed: o.seed, Metrics: map[string]metrics.Interval{}, Audit: audit,
	}
	for i, k := range measures {
		r.Metrics[k.key] = metrics.Bootstrap(out, stats[k.key], o.resamples, o.seed+uint64(i))
	}
	return r
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9]`)

func writeReport(dir string, r report) ([2]string, error) {
	commit := unsafeName.ReplaceAllString(r.Commit, "")
	if commit == "" {
		commit = "unknown"
	}
	name := r.Date + "_" + commit + "_" + r.Mode
	if r.Partial {
		name += "_partial"
	}
	base := filepath.Join(filepath.Clean(dir), name)
	paths := [2]string{base + ".json", base + ".md"}
	if err := os.MkdirAll(filepath.Clean(dir), 0o750); err != nil {
		return paths, fmt.Errorf("create results dir: %w", err)
	}
	js, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return paths, fmt.Errorf("encode results: %w", err)
	}
	if err := writeNew(paths[0], append(js, '\n')); err != nil {
		return paths, err
	}
	if err := writeNew(paths[1], []byte(markdown(r))); err != nil {
		return paths, err
	}
	return paths, nil
}

// writeNew creates path and refuses to overwrite an earlier result.
func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(path), err)
	}
	if _, err := f.Write(data); err != nil {
		return errors.Join(fmt.Errorf("write %s: %w", filepath.Base(path), err), f.Close())
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close %s: %w", filepath.Base(path), err)
	}
	return nil
}

func format(v float64, unit string) string {
	switch unit {
	case "%":
		return fmt.Sprintf("%.1f%%", v*100)
	case "$":
		return fmt.Sprintf("$%.2f", v)
	}
	return fmt.Sprintf("%.0f ms", v)
}

func markdown(r report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s results: %s\n\n", r.Mode, r.Dataset)
	fmt.Fprintf(&b, "- Date: %s, commit `%s`\n- Model: `%s`, prompt `%s`\n", r.Date, r.Commit, r.Model, r.PromptVersion)
	fmt.Fprintf(&b, "- Data: %s at revision `%s`, split SHA-256 `%s`\n", r.Dataset, r.Revision, r.SplitSHA256)
	fmt.Fprintf(&b, "- Tickets scored: %d (errors %d, answers from the cache %d)", r.Tickets, r.Errors, r.CacheHits)
	if r.StoppedByCap {
		b.WriteString(", **stopped early by the daily cap**")
	} else if r.Partial {
		b.WriteString(", **interrupted: partial run**")
	}
	switch {
	case r.Audit.Unchecked:
		b.WriteString("\n- Audit chain: **not checked (core unreachable)**\n\n")
	case r.Audit.OK:
		fmt.Fprintf(&b, "\n- Audit chain: verifies, %d rows\n\n", r.Audit.Rows)
	default:
		fmt.Fprintf(&b, "\n- Audit chain: **broken**, %d rows\n\n", r.Audit.Rows)
	}
	fmt.Fprintf(&b, "| Measure | Value | 95%% CI |\n|---|---|---|\n")
	for _, m := range measures {
		iv := r.Metrics[m.key]
		if !iv.Defined {
			fmt.Fprintf(&b, "| %s | n/a | n/a |\n", m.label)
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %s to %s |\n", m.label, format(iv.Value, m.unit), format(iv.Lo, m.unit), format(iv.Hi, m.unit))
	}
	fmt.Fprintf(&b, "\nIntervals: percentile bootstrap, %d resamples, seed %d. Cost is notional: each answer's tokens × the list prices in `config.yaml`, answers from the cache included, averaged over answered tickets, so it is not the money spent in this run. Latency is end to end at the client for the attempt that succeeded; rate-limit waits are excluded. Macro-F1 averages over the intents present in the gold labels.\n", r.Resamples, r.Seed)
	return b.String()
}
