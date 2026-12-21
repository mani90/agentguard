package config

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"
)

// ModelPricing holds per-1M token prices in USD and the model's context
// window. Context is optional in a custom pricing file; a zero value means
// the window is unknown and context pressure is reported as unavailable.
//
// Prices checked against provider list rates on 2026-12-09 and date-stamped
// here so the table is not mistaken for a live quote. Unknown models are
// unpriced: CostUSD returns 0 and LookupPricing returns ok=false. Callers
// must not silently substitute a fallback rate.
type ModelPricing struct {
	Input      float64 `yaml:"input"`
	Output     float64 `yaml:"output"`
	CacheRead  float64 `yaml:"cache_read"`
	CacheWrite float64 `yaml:"cache_write"`
	Context    int     `yaml:"context"`
}

var defaultPricing = map[string]ModelPricing{
	// Anthropic Claude list rates (USD per MTok). Cache-write uses the
	// published 5-minute rate; aggregate usage fields do not distinguish
	// 5-minute from 1-hour cache writes for Anthropic, or GPT-5 cached reads
	// from cache writes for OpenAI. OpenAI cache writes here use base input rates.
	"claude-sonnet-5":   {Input: 2.00, Output: 10.00, CacheRead: 0.20, CacheWrite: 2.50, Context: 200_000},
	"claude-opus-4":     {Input: 15.00, Output: 75.00, CacheRead: 1.50, CacheWrite: 18.75, Context: 200_000},
	"claude-sonnet-4":   {Input: 3.00, Output: 15.00, CacheRead: 0.30, CacheWrite: 3.75, Context: 200_000},
	"claude-haiku-4":    {Input: 0.80, Output: 4.00, CacheRead: 0.08, CacheWrite: 1.00, Context: 200_000},
	"claude-3-5-sonnet": {Input: 3.00, Output: 15.00, CacheRead: 0.30, CacheWrite: 3.75, Context: 200_000},
	"claude-3-5-haiku":  {Input: 0.80, Output: 4.00, CacheRead: 0.08, CacheWrite: 1.00, Context: 200_000},
	"claude-3-opus":     {Input: 15.00, Output: 75.00, CacheRead: 1.50, CacheWrite: 18.75, Context: 200_000},
	// OpenAI list rates (USD per MTok).
	"gpt-5":       {Input: 1.25, Output: 10.00, CacheRead: 0.125, CacheWrite: 1.25, Context: 400_000},
	"gpt-5-mini":  {Input: 0.25, Output: 2.00, CacheRead: 0.025, CacheWrite: 0.25, Context: 400_000},
	"gpt-4o":      {Input: 2.50, Output: 10.00, CacheRead: 1.25, CacheWrite: 2.50, Context: 128_000},
	"gpt-4o-mini": {Input: 0.15, Output: 0.60, CacheRead: 0.075, CacheWrite: 0.15, Context: 128_000},
	"o3":          {Input: 10.00, Output: 40.00, CacheRead: 2.50, CacheWrite: 10.00, Context: 200_000},
	"o3-mini":     {Input: 1.10, Output: 4.40, CacheRead: 0.275, CacheWrite: 1.10, Context: 200_000},
	"o4-mini":     {Input: 1.10, Output: 4.40, CacheRead: 0.275, CacheWrite: 1.10, Context: 200_000},
	"ollama":      {Input: 0.00, Output: 0.00, CacheRead: 0.00, CacheWrite: 0.00, Context: 131_072},
}

var (
	pricingMu sync.RWMutex
	pricing   = clonePricing(defaultPricing)
	order     []string // longest key first, so prefix lookup is deterministic
)

func init() {
	rebuildOrder()
}

func clonePricing(in map[string]ModelPricing) map[string]ModelPricing {
	out := make(map[string]ModelPricing, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// rebuildOrder must be called with pricingMu held for writing.
func rebuildOrder() {
	order = order[:0]
	for k := range pricing {
		order = append(order, k)
	}
	sort.Slice(order, func(i, j int) bool {
		if len(order[i]) != len(order[j]) {
			return len(order[i]) > len(order[j])
		}
		return order[i] < order[j]
	})
}

// prefixBoundary reports whether model matches pricing key k at a separator
// boundary: model == k, or model starts with k + "-". This prevents
// gpt-5-mini being priced as gpt-5 and o3-mini as o3.
func prefixBoundary(model, key string) bool {
	return model == key || strings.HasPrefix(model, key+"-")
}

// LookupPricing returns the pricing for a model, using exact match first
// and then the longest matching prefix at a separator boundary. Mini/haiku
// variants must have their own rows or be reported as unpriced, never priced
// as the frontier model. Order is deterministic.
func LookupPricing(model string) (ModelPricing, bool) {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return ModelPricing{}, false
	}
	pricingMu.RLock()
	defer pricingMu.RUnlock()
	if p, ok := pricing[m]; ok {
		return p, true
	}
	for _, k := range order {
		if prefixBoundary(m, k) {
			return pricing[k], true
		}
	}
	return ModelPricing{}, false
}

// ContextWindow returns a model's context window in tokens. A model whose
// window is not configured reports unknown rather than a guessed limit.
func ContextWindow(model string) (int, bool) {
	p, ok := LookupPricing(model)
	if !ok || p.Context <= 0 {
		return 0, false
	}
	return p.Context, true
}

// CostUSD estimates the dollar cost of a turn. Unpriced models return 0;
// callers must not silently invent a price.
func CostUSD(model string, input, cacheRead, cacheWrite, output int) float64 {
	p, ok := LookupPricing(model)
	if !ok {
		return 0
	}
	return (float64(input)*p.Input +
		float64(cacheRead)*p.CacheRead +
		float64(cacheWrite)*p.CacheWrite +
		float64(output)*p.Output) / 1_000_000.0
}

// LoadPricingFile merges user-supplied prices into the built-in table.
// It validates values so a bad file fails loudly instead of skewing costs.
func LoadPricingFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read pricing file: %w", err)
	}
	var extra map[string]ModelPricing
	if err := yaml.Unmarshal(data, &extra); err != nil {
		return fmt.Errorf("parse pricing file: %w", err)
	}
	if len(extra) == 0 {
		return fmt.Errorf("pricing file %s defines no models", path)
	}
	pricingMu.Lock()
	defer pricingMu.Unlock()
	for name, p := range extra {
		if p.Input < 0 || p.Output < 0 || p.CacheRead < 0 || p.CacheWrite < 0 {
			return fmt.Errorf("pricing file %s: model %q has a negative price", path, name)
		}
		if p.Context < 0 {
			return fmt.Errorf("pricing file %s: model %q has a negative context window", path, name)
		}
		key := strings.ToLower(strings.TrimSpace(name))
		// A price-only override keeps the built-in context window.
		if existing, ok := pricing[key]; ok && p.Context == 0 {
			p.Context = existing.Context
		}
		pricing[key] = p
	}
	rebuildOrder()
	return nil
}
