package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"go.yaml.in/yaml/v3"

	"github.com/Kishor-git22/Cascade-Guard/go/internal/metrics"
)

// maxDailyUSDCap is the highest daily cap the config file or CG_DAILY_USD_CAP may set,
// so the server-side backstop cannot be raised without a code change.
const maxDailyUSDCap = 100.0

// maxConfigBytes bounds the config and policy files read at startup.
const maxConfigBytes = 1 << 20

// errBadConfig reports a missing or out-of-range setting.
var errBadConfig = errors.New("invalid gateway config")

// config is what the gateway needs from config.yaml and policy.yaml.
type config struct {
	Model         string
	PromptVersion string
	Prices        metrics.Prices
	DailyUSDCap   float64
	PerIPPerMin   int
	Intents       []string
}

type configFile struct {
	LLM struct {
		Model         string  `yaml:"model"`
		PriceIn       float64 `yaml:"price_per_mtok_in"`
		PriceOut      float64 `yaml:"price_per_mtok_out"`
		PromptVersion string  `yaml:"prompt_version"`
	} `yaml:"llm"`
	Serving struct {
		DailyUSDCap float64 `yaml:"daily_usd_cap"`
		PerIPPerMin int     `yaml:"per_ip_per_min"`
	} `yaml:"serving"`
}

type policyFile struct {
	IntentActions map[string]string `yaml:"intent_actions"`
}

func readYAML(path string, out any) error {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	if len(data) > maxConfigBytes {
		return fmt.Errorf("%s is larger than %d bytes: %w", filepath.Base(path), maxConfigBytes, errBadConfig)
	}
	if err := yaml.Unmarshal(data, out); err != nil {
		return fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return nil
}

func positive(v float64) bool { return v > 0 && !math.IsInf(v, 0) }

// loadConfig reads and checks both files. The intent list is the policy's intents, sorted.
func loadConfig(configPath, policyPath string) (config, error) {
	var cf configFile
	if err := readYAML(configPath, &cf); err != nil {
		return config{}, err
	}
	var pf policyFile
	if err := readYAML(policyPath, &pf); err != nil {
		return config{}, err
	}
	c := config{
		Model:         cf.LLM.Model,
		PromptVersion: cf.LLM.PromptVersion,
		Prices:        metrics.Prices{InPerMTok: cf.LLM.PriceIn, OutPerMTok: cf.LLM.PriceOut},
		DailyUSDCap:   cf.Serving.DailyUSDCap,
		PerIPPerMin:   cf.Serving.PerIPPerMin,
	}
	for intent := range pf.IntentActions {
		c.Intents = append(c.Intents, intent)
	}
	slices.Sort(c.Intents)
	if err := applyOverrides(&c); err != nil {
		return config{}, err
	}
	switch {
	case c.Model == "" || c.PromptVersion == "":
		return config{}, fmt.Errorf("llm.model and llm.prompt_version are required: %w", errBadConfig)
	case !positive(c.Prices.InPerMTok) || !positive(c.Prices.OutPerMTok):
		return config{}, fmt.Errorf("llm prices must be positive: %w", errBadConfig)
	case !positive(c.DailyUSDCap) || c.DailyUSDCap > maxDailyUSDCap:
		return config{}, fmt.Errorf("serving.daily_usd_cap must be above 0 and at most %v: %w", maxDailyUSDCap, errBadConfig)
	case c.PerIPPerMin <= 0 || c.PerIPPerMin > 10_000:
		return config{}, fmt.Errorf("serving.per_ip_per_min must be 1 to 10000: %w", errBadConfig)
	case len(c.Intents) == 0:
		return config{}, fmt.Errorf("policy has no intents: %w", errBadConfig)
	}
	return c, nil
}

// applyOverrides reads CG_DAILY_USD_CAP and CG_PER_IP_PER_MIN when set, so an eval run can
// use a cap the owner approved without editing config.yaml. They pass the same range checks.
func applyOverrides(c *config) error {
	if v := os.Getenv("CG_DAILY_USD_CAP"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			return fmt.Errorf("CG_DAILY_USD_CAP is not a number: %w", errBadConfig)
		}
		c.DailyUSDCap = f
	}
	if v := os.Getenv("CG_PER_IP_PER_MIN"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("CG_PER_IP_PER_MIN is not a whole number: %w", errBadConfig)
		}
		c.PerIPPerMin = n
	}
	return nil
}
