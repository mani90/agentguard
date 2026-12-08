package control

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// Prefix is the reserved local control API path.
	Prefix = "/__agentguard/control"
	// ActivePath lists cancellable requests.
	ActivePath = Prefix + "/active"
	// CancelPath asks the proxy to cancel a session's active requests.
	CancelPath = Prefix + "/cancel"
	// TokenFile is the owner-only control token stored beside the trace data.
	TokenFile = "control.token"
)

// TokenPath returns the control-token path for a data directory.
func TokenPath(dataDir string) string {
	return filepath.Join(dataDir, TokenFile)
}

// LoadToken reads an existing control token.
func LoadToken(dataDir string) (string, error) {
	b, err := os.ReadFile(TokenPath(dataDir))
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("control token %s is empty", TokenPath(dataDir))
	}
	return token, nil
}

// LoadOrCreateToken loads the owner-only token, creating a random one on first
// use. The control plane is never exposed without a token.
func LoadOrCreateToken(dataDir string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", fmt.Errorf("control token: data_dir is empty")
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", fmt.Errorf("control token: create data dir: %w", err)
	}
	path := TokenPath(dataDir)
	if token, err := LoadToken(dataDir); err == nil {
		_ = os.Chmod(path, 0o600)
		return token, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}

	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("control token: random: %w", err)
	}
	token := hex.EncodeToString(raw[:])
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return LoadToken(dataDir)
		}
		return "", fmt.Errorf("control token: create %s: %w", path, err)
	}
	if _, err := f.WriteString(token + "\n"); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("control token: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("control token: close %s: %w", path, err)
	}
	_ = os.Chmod(path, 0o600)
	return token, nil
}
