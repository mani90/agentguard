package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	DefaultListenAddr           = "127.0.0.1:4000"
	DefaultConfigDir            = ".agentguard"
	DefaultJSONLName            = "validation.jsonl"
	DefaultMaxBody              = 8 << 20 // 8 MiB
	DefaultAnthropicUpstreamURL = "https://api.anthropic.com"
	DefaultOpenAIUpstreamURL    = "https://api.openai.com"
	EnvAnthropicUpstreamURL     = "AGENT_FUSE_ANTHROPIC_UPSTREAM_URL"
	EnvOpenAIUpstreamURL        = "AGENT_FUSE_OPENAI_UPSTREAM_URL"
)

// Config holds runtime configuration for Phase 0.
type Config struct {
	ListenAddr           string `yaml:"listen_addr"`
	DataDir              string `yaml:"data_dir"`
	JSONLPath            string `yaml:"jsonl_path"`
	Verbose              bool   `yaml:"verbose"`
	FailOpen             bool   `yaml:"fail_open"` // always true in Phase 0
	AllowNonLoopback     bool   `yaml:"allow_non_loopback"`
	PricingFile          string `yaml:"pricing_file,omitempty"`
	MaxBodyBytes         int64  `yaml:"max_body_bytes"`
	AnthropicUpstreamURL string `yaml:"anthropic_upstream_url"`
	OpenAIUpstreamURL    string `yaml:"openai_upstream_url"`
}

// fileConfig uses pointers so we can tell an absent key from a zero value.
type fileConfig struct {
	ListenAddr           *string `yaml:"listen_addr"`
	DataDir              *string `yaml:"data_dir"`
	JSONLPath            *string `yaml:"jsonl_path"`
	Verbose              *bool   `yaml:"verbose"`
	FailOpen             *bool   `yaml:"fail_open"`
	AllowNonLoopback     *bool   `yaml:"allow_non_loopback"`
	PricingFile          *string `yaml:"pricing_file"`
	MaxBodyBytes         *int64  `yaml:"max_body_bytes"`
	AnthropicUpstreamURL *string `yaml:"anthropic_upstream_url"`
	OpenAIUpstreamURL    *string `yaml:"openai_upstream_url"`
}

func DefaultConfig() *Config {
	home, _ := os.UserHomeDir()
	dataDir := filepath.Join(home, DefaultConfigDir)
	return &Config{
		ListenAddr:           DefaultListenAddr,
		DataDir:              dataDir,
		JSONLPath:            filepath.Join(dataDir, DefaultJSONLName),
		Verbose:              false,
		FailOpen:             true,
		MaxBodyBytes:         DefaultMaxBody,
		AnthropicUpstreamURL: DefaultAnthropicUpstreamURL,
		OpenAIUpstreamURL:    DefaultOpenAIUpstreamURL,
	}
}

// Load reads ~/.agentguard/config.yaml if present and merges it with defaults.
func Load() (*Config, error) {
	cfg := DefaultConfig()
	path := filepath.Join(cfg.DataDir, "config.yaml")
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			applyUpstreamEnv(cfg)
			return cfg, cfg.Validate()
		}
		return nil, fmt.Errorf("read config: %w", err)
	}
	defer f.Close()

	var fc fileConfig
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(&fc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if fc.ListenAddr != nil {
		cfg.ListenAddr = *fc.ListenAddr
	}
	if fc.DataDir != nil {
		cfg.DataDir = *fc.DataDir
	}
	if fc.JSONLPath != nil {
		cfg.JSONLPath = *fc.JSONLPath
	} else if fc.DataDir != nil {
		cfg.JSONLPath = filepath.Join(cfg.DataDir, DefaultJSONLName)
	}
	if fc.Verbose != nil {
		cfg.Verbose = *fc.Verbose
	}
	if fc.FailOpen != nil {
		cfg.FailOpen = *fc.FailOpen
	}
	if fc.AllowNonLoopback != nil {
		cfg.AllowNonLoopback = *fc.AllowNonLoopback
	}
	if fc.PricingFile != nil {
		cfg.PricingFile = *fc.PricingFile
	}
	if fc.MaxBodyBytes != nil {
		cfg.MaxBodyBytes = *fc.MaxBodyBytes
	}
	if fc.AnthropicUpstreamURL != nil {
		cfg.AnthropicUpstreamURL = *fc.AnthropicUpstreamURL
	}
	if fc.OpenAIUpstreamURL != nil {
		cfg.OpenAIUpstreamURL = *fc.OpenAIUpstreamURL
	}
	applyUpstreamEnv(cfg)

	if cfg.JSONLPath == "" {
		cfg.JSONLPath = filepath.Join(cfg.DataDir, DefaultJSONLName)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.PricingFile != "" {
		if err := LoadPricingFile(cfg.PricingFile); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// Validate rejects unsafe or unusable configuration.
func (c *Config) Validate() error {
	host, port, err := net.SplitHostPort(c.ListenAddr)
	if err != nil {
		return fmt.Errorf("listen_addr %q: %w", c.ListenAddr, err)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p <= 0 || p > 65535 {
		return fmt.Errorf("listen_addr %q: invalid port %q", c.ListenAddr, port)
	}
	if !c.AllowNonLoopback {
		if host == "" {
			return fmt.Errorf("listen_addr %q binds all interfaces; set allow_non_loopback: true to opt in", c.ListenAddr)
		}
		if !isLoopbackHost(host) {
			return fmt.Errorf("listen_addr %q is not loopback; set allow_non_loopback: true to opt in", c.ListenAddr)
		}
	}
	if !c.FailOpen {
		return fmt.Errorf("fail_open=false is not supported in Phase 0")
	}
	if strings.TrimSpace(c.DataDir) == "" {
		return fmt.Errorf("data_dir must not be empty")
	}
	if c.MaxBodyBytes <= 0 {
		return fmt.Errorf("max_body_bytes must be positive")
	}
	if err := validateUpstreamURL("anthropic_upstream_url", c.AnthropicUpstreamURL); err != nil {
		return err
	}
	if err := validateUpstreamURL("openai_upstream_url", c.OpenAIUpstreamURL); err != nil {
		return err
	}
	return nil
}

func applyUpstreamEnv(c *Config) {
	if v := strings.TrimSpace(os.Getenv(EnvAnthropicUpstreamURL)); v != "" {
		c.AnthropicUpstreamURL = v
	}
	if v := strings.TrimSpace(os.Getenv(EnvOpenAIUpstreamURL)); v != "" {
		c.OpenAIUpstreamURL = v
	}
}

func validateUpstreamURL(name, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s must be an absolute http(s) base URL with a hostname and no credentials, query, or fragment", name)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// EnsureDataDir creates the data directory with owner-only permissions.
func (c *Config) EnsureDataDir() error {
	return os.MkdirAll(c.DataDir, 0o700)
}
