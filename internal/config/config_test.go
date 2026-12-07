package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, home, body string) {
	t.Helper()
	dir := filepath.Join(home, DefaultConfigDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != DefaultListenAddr || !cfg.FailOpen || cfg.MaxBodyBytes != DefaultMaxBody {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.AnthropicUpstreamURL != DefaultAnthropicUpstreamURL || cfg.OpenAIUpstreamURL != DefaultOpenAIUpstreamURL {
		t.Fatalf("unexpected upstream defaults: anthropic=%q openai=%q", cfg.AnthropicUpstreamURL, cfg.OpenAIUpstreamURL)
	}
	if filepath.Dir(cfg.JSONLPath) != cfg.DataDir {
		t.Fatalf("jsonl path not derived from data dir: %s", cfg.JSONLPath)
	}
}

func TestLoadCustomDataDirDerivesJSONL(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	custom := filepath.Join(home, "custom-data")
	writeConfig(t, home, "data_dir: "+custom+"\nverbose: true\n")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DataDir != custom || cfg.JSONLPath != filepath.Join(custom, DefaultJSONLName) {
		t.Fatalf("derivation failed: %+v", cfg)
	}
	if !cfg.Verbose {
		t.Fatal("verbose not applied")
	}
}

func TestLoadCustomUpstreamsAndEnvOverrides(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(EnvAnthropicUpstreamURL, "")
	t.Setenv(EnvOpenAIUpstreamURL, "https://env-openai.example/v1")
	writeConfig(t, home, "anthropic_upstream_url: http://127.0.0.1:8888\nopenai_upstream_url: https://yaml-openai.example/v1\n")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AnthropicUpstreamURL != "http://127.0.0.1:8888" {
		t.Fatalf("Anthropic config not applied: %q", cfg.AnthropicUpstreamURL)
	}
	if cfg.OpenAIUpstreamURL != "https://env-openai.example/v1" {
		t.Fatalf("environment override not applied: %q", cfg.OpenAIUpstreamURL)
	}
}

func TestLoadUpstreamEnvWithoutConfigFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv(EnvAnthropicUpstreamURL, "http://127.0.0.1:9000")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AnthropicUpstreamURL != "http://127.0.0.1:9000" {
		t.Fatalf("environment override not applied without config file: %q", cfg.AnthropicUpstreamURL)
	}
}

func TestValidateRejectsInvalidUpstreamURLs(t *testing.T) {
	for _, tc := range []struct {
		name string
		url  string
	}{
		{name: "relative", url: "/v1"},
		{name: "unsupported scheme", url: "ftp://api.example.com"},
		{name: "credentials", url: "https://user:secret@api.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.AnthropicUpstreamURL = tc.url
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected invalid upstream URL %q to fail validation", tc.url)
			}
		})
	}
}

func TestLoadRejectsUnknownKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, "totally_unknown: true\n")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "field totally_unknown") {
		t.Fatalf("expected strict YAML error, got %v", err)
	}
}

func TestLoadRejectsNonLoopbackByDefault(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, "listen_addr: 0.0.0.0:4000\n")
	if _, err := Load(); err == nil {
		t.Fatal("non-loopback bind must be rejected")
	}
}

func TestLoadAllowsNonLoopbackOptIn(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, "listen_addr: 0.0.0.0:4000\nallow_non_loopback: true\n")
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRejectsFailOpenFalse(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeConfig(t, home, "fail_open: false\n")
	if _, err := Load(); err == nil {
		t.Fatal("fail_open=false is unsupported in Phase 0")
	}
}

func TestValidateRejectsBadPort(t *testing.T) {
	cfg := DefaultConfig()
	cfg.ListenAddr = "127.0.0.1:notaport"
	if err := cfg.Validate(); err == nil {
		t.Fatal("invalid port must be rejected")
	}
}

func TestEnsureDataDirPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "data")
	cfg := DefaultConfig()
	cfg.DataDir = dir
	if err := cfg.EnsureDataDir(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("perm: %o", perm)
	}
}
