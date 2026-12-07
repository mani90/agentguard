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
	p, ok = LookupPricing("ollama/llama3")
	if !ok || p.Input != 0 {
		t.Fatalf("ollama should be free")
	}
	if _, ok := LookupPricing("totally-unknown"); ok {
		t.Fatal("unknown model must not resolve")
	}
}

func TestClaudeSonnet5Pricing(t *testing.T) {
	p, ok := LookupPricing("claude-sonnet-5")
	if !ok || p.Input != 2.00 || p.Output != 10.00 || p.CacheRead != 0.20 || p.CacheWrite != 2.50 {
		t.Fatalf("unexpected Claude Sonnet 5 price: %+v ok=%v", p, ok)
	}
}

func TestCostUSD(t *testing.T) {
	c := CostUSD("claude-sonnet-4", 1_000_000, 0, 0, 0)
	if c < 2.99 || c > 3.01 {
		t.Fatalf("got %v", c)
	}
	if CostUSD("totally-unknown", 1_000_000, 0, 0, 0) <= 0 {
		t.Fatal("unknown models must use a documented fallback, not zero")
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
	data := []byte("test-model-zzz:\n  input: 1.5\n  output: 2.5\n  cache_read: 0.5\n  cache_write: 1.0\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadPricingFile(path); err != nil {
		t.Fatal(err)
	}
	p, ok := LookupPricing("test-model-zzz")
	if !ok || p.Input != 1.5 || p.CacheRead != 0.5 {
		t.Fatalf("pricing not merged: %+v ok=%v", p, ok)
	}
	bad := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(bad, []byte("x:\n  input: -1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadPricingFile(bad); err == nil {
		t.Fatal("negative prices must be rejected")
	}
}
