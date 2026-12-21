package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodConfig = `llm:
  provider: anthropic
  model: claude-opus-5-5
  price_per_mtok_in: 4.0
  price_per_mtok_out: 20.0
  prompt_version: v1
serving:
  daily_usd_cap: 1.0
  per_ip_per_min: 10
`

const goodPolicy = `intent_actions:
  "card_arrival": answer_faq
  "lost_or_stolen_card": handoff_human
`

func writeFiles(t *testing.T, cfg, pol string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	c, p := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "policy.yaml")
	if err := os.WriteFile(c, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(pol), 0o600); err != nil {
		t.Fatal(err)
	}
	return c, p
}

func TestLoadConfig(t *testing.T) {
	c, p := writeFiles(t, goodConfig, goodPolicy)
	cfg, err := loadConfig(c, p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Model != "claude-opus-5-5" || cfg.DailyUSDCap != 1.0 || cfg.PerIPPerMin != 10 || cfg.Prices.OutPerMTok != 20 {
		t.Fatalf("got %+v", cfg)
	}
	if strings.Join(cfg.Intents, ",") != "card_arrival,lost_or_stolen_card" {
		t.Fatalf("intents %v", cfg.Intents)
	}
}

func TestRepoConfigLoads(t *testing.T) {
	cfg, err := loadConfig("../../../config.yaml", "../../../policy/policy.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Intents) != 77 {
		t.Fatalf("policy has %d intents, want 77", len(cfg.Intents))
	}
}

func TestBadConfigIsRefused(t *testing.T) {
	cases := map[string]string{
		"no model":       strings.Replace(goodConfig, "claude-opus-5-5", `""`, 1),
		"negative price": strings.Replace(goodConfig, "price_per_mtok_in: 4.0", "price_per_mtok_in: -1", 1),
		"no provider":    strings.Replace(goodConfig, "provider: anthropic", "", 1),
		"bad provider":   strings.Replace(goodConfig, "provider: anthropic", "provider: magic", 1),
		"free anthropic": strings.Replace(goodConfig, "price_per_mtok_in: 4.0", "price_per_mtok_in: 0", 1),
		"NaN price":      strings.Replace(goodConfig, "price_per_mtok_out: 20.0", "price_per_mtok_out: .nan", 1),
		"infinite price": strings.Replace(goodConfig, "price_per_mtok_out: 20.0", "price_per_mtok_out: .inf", 1),
		"negative cap":   strings.Replace(goodConfig, "daily_usd_cap: 1.0", "daily_usd_cap: -1", 1),
		"infinite cap":   strings.Replace(goodConfig, "daily_usd_cap: 1.0", "daily_usd_cap: .inf", 1),
		"cap too high":   strings.Replace(goodConfig, "daily_usd_cap: 1.0", "daily_usd_cap: 500", 1),
		"zero rate":      strings.Replace(goodConfig, "per_ip_per_min: 10", "per_ip_per_min: 0", 1),
		"huge rate":      strings.Replace(goodConfig, "per_ip_per_min: 10", "per_ip_per_min: 100000", 1),
	}
	for name, cfg := range cases {
		c, p := writeFiles(t, cfg, goodPolicy)
		if _, err := loadConfig(c, p); !errors.Is(err, errBadConfig) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	c, p := writeFiles(t, goodConfig, "intent_actions: {}\n")
	if _, err := loadConfig(c, p); !errors.Is(err, errBadConfig) {
		t.Errorf("empty policy: got %v", err)
	}
	c, p = writeFiles(t, "llm: [unclosed", goodPolicy)
	if _, err := loadConfig(c, p); err == nil {
		t.Error("malformed yaml accepted")
	}
	c, p = writeFiles(t, goodConfig+"#"+strings.Repeat("x", maxConfigBytes), goodPolicy)
	if _, err := loadConfig(c, p); !errors.Is(err, errBadConfig) {
		t.Errorf("oversized file: got %v", err)
	}
}

func TestSelfHostedProviderLoads(t *testing.T) {
	self := `llm:
  provider: openai_compatible
  base_url: http://127.0.0.1:11434/v1
  api_key_env: ORG_LLM_KEY
  model: qwen2.5:7b
  price_per_mtok_in: 0
  price_per_mtok_out: 0
  prompt_version: v1
serving:
  daily_usd_cap: 1.0
  per_ip_per_min: 10
`
	c, p := writeFiles(t, self, goodPolicy)
	cfg, err := loadConfig(c, p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider != "openai_compatible" || cfg.BaseURL != "http://127.0.0.1:11434/v1" || cfg.APIKeyEnv != "ORG_LLM_KEY" ||
		cfg.Prices.InPerMTok != 0 || cfg.Prices.OutPerMTok != 0 {
		t.Fatalf("got %+v", cfg)
	}
	remote := strings.Replace(self, "http://127.0.0.1:11434/v1", "https://api.example.com/v1", 1)
	c2, p2 := writeFiles(t, remote, goodPolicy)
	if _, err := loadConfig(c2, p2); !errors.Is(err, errBadConfig) {
		t.Fatalf("free remote endpoint: got %v", err)
	}
	t.Setenv("CG_LLM_MODEL", "llama3.2:3b")
	if cfg, err = loadConfig(c, p); err != nil || cfg.Model != "llama3.2:3b" {
		t.Fatalf("model override: %+v, %v", cfg, err)
	}
}

func TestEnvironmentOverrides(t *testing.T) {
	c, p := writeFiles(t, goodConfig, goodPolicy)
	t.Setenv("CG_DAILY_USD_CAP", "100")
	t.Setenv("CG_PER_IP_PER_MIN", "600")
	cfg, err := loadConfig(c, p)
	if err != nil || cfg.DailyUSDCap != 100 || cfg.PerIPPerMin != 600 {
		t.Fatalf("got %+v, %v", cfg, err)
	}
	for name, env := range map[string][2]string{
		"cap not a number": {"CG_DAILY_USD_CAP", "lots"},
		"negative cap":     {"CG_DAILY_USD_CAP", "-1"},
		"NaN cap":          {"CG_DAILY_USD_CAP", "NaN"},
		"cap over ceiling": {"CG_DAILY_USD_CAP", "100.01"},
		"huge cap":         {"CG_DAILY_USD_CAP", "1e9"},
		"rate not whole":   {"CG_PER_IP_PER_MIN", "1.5"},
		"rate too high":    {"CG_PER_IP_PER_MIN", "20000"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CG_DAILY_USD_CAP", "")
			t.Setenv("CG_PER_IP_PER_MIN", "")
			t.Setenv(env[0], env[1])
			if _, err := loadConfig(c, p); !errors.Is(err, errBadConfig) {
				t.Fatalf("got %v", err)
			}
		})
	}
}
