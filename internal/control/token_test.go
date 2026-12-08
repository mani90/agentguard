package control

import (
	"os"
	"strings"
	"testing"
)

func TestLoadOrCreateTokenIsStableAndOwnerOnly(t *testing.T) {
	dir := t.TempDir()
	token, err := LoadOrCreateToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 64 || strings.TrimSpace(token) != token {
		t.Fatalf("unexpected token %q", token)
	}
	info, err := os.Stat(TokenPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("token mode = %o, want 600", info.Mode().Perm())
	}
	again, err := LoadOrCreateToken(dir)
	if err != nil {
		t.Fatal(err)
	}
	if again != token {
		t.Fatalf("token changed: %q != %q", again, token)
	}
	loaded, err := LoadToken(dir)
	if err != nil || loaded != token {
		t.Fatalf("LoadToken = %q, %v", loaded, err)
	}
}
