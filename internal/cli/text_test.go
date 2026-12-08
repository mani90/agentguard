package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionOutput(t *testing.T) {
	var out bytes.Buffer
	printVersion(&out, "0.2.0-phase1", "abc123")
	for _, want := range []string{
		"agentguard / version  BUILD INFO",
		"PHASE 1  ·  LIVE MONITOR",
		"VERSION   0.2.0-phase1",
		"COMMIT    abc123",
		"BUILD     CGO_ENABLED=0 (pure Go)",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("version output missing %q: %s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "\x1b[") {
		t.Fatalf("buffer output unexpectedly contained ANSI: %q", out.String())
	}
}

func TestValidateStartupOutput(t *testing.T) {
	var out bytes.Buffer
	printValidateStartup(&out, "127.0.0.1:4000", "/tmp/validation.jsonl", "https://api.anthropic.com", "https://api.openai.com/v1", true)
	for _, want := range []string{
		"agentguard / validate  PASSIVE PROXY",
		"PHASE 0  ·  LOCAL CAPTURE",
		"LISTENING   http://127.0.0.1:4000",
		"RECORDING   /tmp/validation.jsonl",
		"ANTHROPIC   https://api.anthropic.com",
		"OPENAI      https://api.openai.com/v1",
		"CONTROL     http://127.0.0.1:4000/__agentguard/control",
		"FAIL-OPEN   enabled",
		"● Ready.  Press Ctrl-C to stop.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("startup output missing %q: %s", want, out.String())
		}
	}
}

func TestValidateStoppedOutput(t *testing.T) {
	var out bytes.Buffer
	printValidateStopped(&out, "/tmp/validation.jsonl")
	if !strings.Contains(out.String(), "● Capture stopped.") || !strings.Contains(out.String(), "Trace saved to /tmp/validation.jsonl") {
		t.Fatalf("unexpected stopped output: %s", out.String())
	}
}
