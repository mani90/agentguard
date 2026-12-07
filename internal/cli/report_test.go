package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/epnmanikandan/agentguard/internal/validate"
)

func TestPrintScorecardJSON(t *testing.T) {
	card := &validate.Scorecard{TotalTurns: 1, TotalSpendUSD: 0.1, PreventablePct: 30, ThresholdPct: 20, GoNoGo: "GO"}
	var buf bytes.Buffer
	if err := printScorecard(&buf, card, true); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, buf.String())
	}
	if got["go_no_go"] != "GO" {
		t.Fatalf("verdict: %v", got["go_no_go"])
	}
	if turns, _ := got["total_turns"].(float64); turns != 1 {
		t.Fatalf("turns: %v", got["total_turns"])
	}
}

func TestPrintScorecardText(t *testing.T) {
	card := &validate.Scorecard{TotalTurns: 8, TotalSpendUSD: 0.995475, PreventablePct: 44.53, ThresholdPct: 20, GoNoGo: "GO"}
	var buf bytes.Buffer
	if err := printScorecard(&buf, card, false); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"◆  agentguard / report  VALIDATION SCORECARD",
		"PREVENTABLE SPEND  44.53%",
		"THRESHOLD          20%",
		"● GO",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("text scorecard missing %q: %s", want, out)
		}
	}
}

func TestReportMissingFile(t *testing.T) {
	cmd := newReportCmd()
	cmd.SetArgs([]string{"--file", filepath.Join(t.TempDir(), "missing.jsonl")})
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "no trace file") {
		t.Fatalf("expected missing-file error, got %v", err)
	}
}

func TestTopOnceRendersTrace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "validation.jsonl")
	line := `{"timestamp":"2026-12-07T12:00:00Z","session_id":"s1","model":"claude-sonnet-5","input_tokens":10,"output_tokens":2,"cost_usd":0.01}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := newTopCmd()
	cmd.SetArgs([]string{"--file", path, "--once"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"agentguard / top", "TURNS  1", "s1", "claude-sonnet-5"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("top output missing %q: %s", want, out.String())
		}
	}
}

func TestReportJSONFlag(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "validation.jsonl")
	if err := os.WriteFile(path, []byte(`{"session_id":"s","model":"claude-sonnet-4","cost_usd":0.003}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := newReportCmd()
	cmd.SetArgs([]string{"--file", path, "--json"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	err := cmd.Execute()
	if err != nil {
		t.Fatal(err)
	}
	var card map[string]any
	if err := json.Unmarshal(out.Bytes(), &card); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if turns, _ := card["total_turns"].(float64); turns != 1 {
		t.Fatalf("turns: %v", card["total_turns"])
	}
}
