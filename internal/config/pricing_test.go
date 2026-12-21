package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupPricing(t *testing.T) {
	p, ok := LookupPricing("claude-sonnet-4")
	if !ok || p.Input != 3.00 {
		t.Fatalf("expected 3.00, got %v ok=%v", p.Input, ok)
	}
	p, ok = LookupPricing("claude-3-5-sonnet-20241022")
	if !ok || p.Input != 3.00 {
		t.Fatalf("prefix match failed: %v ok=%v", p.Input, ok)
	}
	if _, ok := LookupPricing("ollama/llama3"); ok {
		t.Fatal("ollama/llama3 must be unpriced under separator-boundary matching")
	}
	if _, ok := LookupPricing("totally-unknown"); ok {
		t.Fatal("unknown model must not resolve")
	}
}

// TestMiniModelsNeverFrontierPriced enforces A8: mini/haiku variants must
// have their own rows or be unpriced, never priced as the frontier model.
func TestMiniModelsNeverFrontierPriced(t *testing.T) {
	// gpt-5-mini must resolve to its own current row, not gpt-5.
	p, ok := LookupPricing("gpt-5-mini")
	if !ok || p.Input != 0.25 {
		t.Fatalf("gpt-5-mini should price at 0.25, got %v ok=%v", p.Input, ok)
	}
	// dated mini variants price as their base mini row, never as the
	// frontier model (A8).
	p, ok = LookupPricing("gpt-5-mini-2024-07-18")
	if !ok || p.Input != 0.25 {
		t.Fatalf("gpt-5-mini-2024-07-18 should price as gpt-5-mini (0.25), got %v ok=%v", p.Input, ok)
	}
	// o3-mini must resolve to its own row, not o3.
	p, ok = LookupPricing("o3-mini")
	if !ok || p.Input != 1.10 {
		t.Fatalf("o3-mini should price at 1.10, got %v ok=%v", p.Input, ok)
	}
	p, ok = LookupPricing("o3-mini-2024-07-18")
	if !ok || p.Input != 1.10 {
		t.Fatalf("o3-mini-2024-07-18 should price as o3-mini (1.10), got %v ok=%v", p.Input, ok)
	}
}

// TestUnknownModelUnpriced enforces A8: unknown models are unpriced, never
// silently given a fallback rate.
func TestUnknownModelUnpriced(t *testing.T) {
	if _, ok := LookupPricing("weird-new-model"); ok {
		t.Fatal("unknown model must be unpriced")
	}
	if CostUSD("weird-new-model", 1_000_000, 0, 0, 0) != 0 {
		t.Fatal("unknown model cost must be zero, not a fallback")
	}
	got, ok := ContextWindow("weird-new-model")
	if got != 0 || ok {
		t.Fatal("unknown model context must be unknown")
	}
}

func TestGPT5Pricing(t *testing.T) {
	cases := []struct {
		model string
		want  ModelPricing
	}{
		{"gpt-5", ModelPricing{Input: 1.25, Output: 10, CacheRead: 0.125, CacheWrite: 1.25, Context: 400_000}},
		{"gpt-5-mini", ModelPricing{Input: 0.25, Output: 2, CacheRead: 0.025, CacheWrite: 0.25, Context: 400_000}},
	}
	for _, tc := range cases {
		got, ok := LookupPricing(tc.model)
		if !ok || got != tc.want {
			t.Errorf("LookupPricing(%q) = %+v,%v; want %+v,true", tc.model, got, ok, tc.want)
		}
	}
	if got := CostUSD("gpt-5", 1_000_000, 1_000_000, 1_000_000, 1_000_000); got != 12.625 {
		t.Fatalf("gpt-5 cost including cached input and uncached writes = %v; want 12.625", got)
	}
}

func TestClaudeSonnet5Pricing(t *testing.T) {
	p, ok := LookupPricing("claude-sonnet-5")
	if !ok || p.Input != 2.00 || p.Output != 10.00 || p.CacheRead != 0.20 || p.CacheWrite != 2.50 {
		t.Fatalf("unexpected Claude Sonnet 5 price: %+v ok=%v", p, ok)
	}
}

func TestContextWindow(t *testing.T) {
	cases := []struct {
		model string
		want  int
		ok    bool
	}{
		{"claude-sonnet-4-5", 200_000, true},
		{"claude-haiku-4-5-20251001", 200_000, true},
		{"gpt-4o-mini-2024-07-18", 128_000, true},
		{"gpt-5.1", 0, false},
		{"ollama/llama3", 0, false},
		{"totally-unknown", 0, false},
		{"", 0, false},
	}
	for _, tc := range cases {
		got, ok := ContextWindow(tc.model)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("ContextWindow(%q) = %d,%v; want %d,%v", tc.model, got, ok, tc.want, tc.ok)
		}
	}
}

func TestBaselineModel(t *testing.T) {
	cases := map[string]string{
		"claude-haiku-4-5":          "claude-sonnet-4",
		"claude-3-5-haiku-20241022": "claude-sonnet-4",
		"claude-3-haiku-20240307":   "claude-sonnet-4",
		"gpt-4o-mini-2024-07-18":    "gpt-4o",
		"o4-mini":                   "o3",
		"claude-sonnet-4":           "",
		"gpt-5":                     "",
		"totally-unknown":           "",
		"":                          "",
	}
	for model, want := range cases {
		if got := BaselineModel(model); got != want {
			t.Fatalf("BaselineModel(%q) = %q; want %q", model, got, want)
		}
	}
}

func TestCostUSD(t *testing.T) {
	c := CostUSD("claude-sonnet-4", 1_000_000, 0, 0, 0)
	if c < 2.99 || c > 3.01 {
		t.Fatalf("got %v", c)
	}
	if CostUSD("totally-unknown", 1_000_000, 0, 0, 0) != 0 {
		t.Fatal("unknown model cost must be zero, not a fallback")
	}
}

func TestPricingIsDeterministicLongestPrefix(t *testing.T) {
	for i := 0; i < 100; i++ {
		p, ok := LookupPricing("gpt-4o-mini-2024-07-18")
		if !ok || p.Input != 0.15 || p.Output != 0.60 {
			t.Fatalf("iteration %d matched wrong prefix: %+v ok=%v", i, p, ok)
		}
	}
}

func TestLoadPricingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pricing.yaml")
	data := []byte("test-model-zzz:\n  input: 1.5\n  output: 2.5\n  cache_read: 0.5\n  cache_write: 1.0\n  context: 64000\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadPricingFile(path); err != nil {
		t.Fatal(err)
	}
	p, ok := LookupPricing("test-model-zzz")
	if !ok || p.Input != 1.5 || p.CacheRead != 0.5 || p.Context != 64000 {
		t.Fatalf("pricing not merged: %+v ok=%v", p, ok)
	}
	if got, ok := ContextWindow("test-model-zzz"); !ok || got != 64000 {
		t.Fatalf("context not merged: %d ok=%v", got, ok)
	}
	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("x:\n  input: -1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadPricingFile(bad); err == nil {
		t.Fatal("negative prices must be rejected")
	}
	priceOnly := filepath.Join(dir, "price-only.yaml")
	if err := os.WriteFile(priceOnly, []byte("test-model-zzz:\n  input: 1.6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadPricingFile(priceOnly); err != nil {
		t.Fatal(err)
	}
	p, _ = LookupPricing("test-model-zzz")
	if p.Input != 1.6 || p.Context != 64000 {
		t.Fatalf("price-only override lost the context window: %+v", p)
	}
	badContext := filepath.Join(dir, "bad-context.yaml")
	if err := os.WriteFile(badContext, []byte("y:\n  input: 1\n  context: -1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadPricingFile(badContext); err == nil {
		t.Fatal("negative context windows must be rejected")
	}
}
