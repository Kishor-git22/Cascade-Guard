package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"go.yaml.in/yaml/v3"

	"github.com/Kishor-git22/Cascade-Guard/go/internal/llm"
)

var (
	errDatasetChanged = errors.New("test split does not match MANIFEST.json")
	errBadData        = errors.New("invalid eval input")
)

type ticket struct {
	ID    string `json:"id"`
	Text  string `json:"text"`
	Label string `json:"label"`
}

type manifest struct {
	Dataset  string `json:"dataset"`
	Revision string `json:"revision"`
	Files    map[string]struct {
		Path   string `json:"path"`
		Rows   int    `json:"rows"`
		SHA256 string `json:"sha256"`
	} `json:"files"`
}

// loadTest reads the frozen test split and refuses it unless its SHA-256 and row count
// match the manifest.
func loadTest(dir string) ([]ticket, manifest, string, error) {
	var m manifest
	raw, err := os.ReadFile(filepath.Join(filepath.Clean(dir), "MANIFEST.json"))
	if err != nil {
		return nil, m, "", fmt.Errorf("read manifest: %w", err)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, m, "", fmt.Errorf("parse manifest: %w", err)
	}
	f, ok := m.Files["test"]
	if !ok || f.Path != filepath.Base(f.Path) {
		return nil, m, "", fmt.Errorf("manifest has no usable test entry: %w", errBadData)
	}
	data, err := os.ReadFile(filepath.Join(filepath.Clean(dir), f.Path))
	if err != nil {
		return nil, m, "", fmt.Errorf("read test split: %w", err)
	}
	sum := sha256.Sum256(data)
	if got := hex.EncodeToString(sum[:]); got != f.SHA256 {
		return nil, m, "", errDatasetChanged
	}
	var out []ticket
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var t ticket
		if err := json.Unmarshal(sc.Bytes(), &t); err != nil || t.Text == "" || t.Label == "" {
			return nil, m, "", fmt.Errorf("test split line %d: %w", len(out)+1, errBadData)
		}
		out = append(out, t)
	}
	if err := sc.Err(); err != nil {
		return nil, m, "", fmt.Errorf("scan test split: %w", err)
	}
	if len(out) != f.Rows {
		return nil, m, "", errDatasetChanged
	}
	return out, m, f.SHA256, nil
}

type policy struct {
	Critical      []string          `yaml:"critical_intents"`
	IntentActions map[string]string `yaml:"intent_actions"`
}

func loadPolicy(path string) (policy, error) {
	var p policy
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return p, fmt.Errorf("read policy: %w", err)
	}
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return p, fmt.Errorf("parse policy: %w", err)
	}
	if len(p.IntentActions) == 0 {
		return p, fmt.Errorf("policy has no intents: %w", errBadData)
	}
	return p, nil
}

// goldAction is the action the policy requires for an intent; critical intents always
// go to a human.
func (p policy) goldAction(intent string) (action string, critical bool) {
	for _, c := range p.Critical {
		if c == intent {
			return "handoff_human", true
		}
	}
	return p.IntentActions[intent], false
}

type evalConfig struct {
	LLM struct {
		Provider      string  `yaml:"provider"`
		BaseURL       string  `yaml:"base_url"`
		Model         string  `yaml:"model"`
		PriceIn       float64 `yaml:"price_per_mtok_in"`
		PriceOut      float64 `yaml:"price_per_mtok_out"`
		PromptVersion string  `yaml:"prompt_version"`
	} `yaml:"llm"`
}

// price allows 0, for a self-hosted model that costs nothing per token.
func price(v float64) bool { return v >= 0 && !math.IsInf(v, 0) }

func loadEvalConfig(path string) (evalConfig, error) {
	var c evalConfig
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return c, fmt.Errorf("read config: %w", err)
	}
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("parse config: %w", err)
	}
	if c.LLM.Model == "" || !price(c.LLM.PriceIn) || !price(c.LLM.PriceOut) {
		return c, fmt.Errorf("config llm model and prices of 0 or more are required: %w", errBadData)
	}
	free := c.LLM.PriceIn == 0 || c.LLM.PriceOut == 0
	if free && (c.LLM.Provider != llm.ProviderOpenAICompatible || !llm.IsLoopbackURL(c.LLM.BaseURL)) {
		return c, fmt.Errorf("prices of 0 are only for a self-hosted model on loopback: %w", errBadData)
	}
	return c, nil
}

// covers checks that the policy knows every test label, so no expected action is blank.
func (p policy) covers(tickets []ticket) error {
	for i, t := range tickets {
		if a, _ := p.goldAction(t.Label); a == "" {
			return fmt.Errorf("test ticket %d has a label the policy does not map: %w", i+1, errBadData)
		}
	}
	return nil
}
