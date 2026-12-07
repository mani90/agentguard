package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestTopInteractiveFlag(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	path := t.TempDir() + "/trace.jsonl"
	if err := os.WriteFile(path, []byte(`{"timestamp":"2026-12-07T12:00:00Z","session_id":"s","model":"m","cost_usd":0.2}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := newTopCmd()
	cmd.SetArgs([]string{"--file", path, "--interactive"})
	cmd.SetIn(strings.NewReader("q\n"))
	var out bytes.Buffer
	cmd.SetOut(&out)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "SESSION INSPECTOR") {
		t.Fatalf("unexpected output: %s", out.String())
	}
}

func TestTopRejectsInteractiveOnceCombination(t *testing.T) {
	cmd := newTopCmd()
	cmd.SetArgs([]string{"--file", "missing.jsonl", "--interactive", "--once"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("expected flag combination error, got %v", err)
	}
}
