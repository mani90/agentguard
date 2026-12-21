package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mani90/agentguard/internal/validate"
)

func TestPrintScorecardJSON(t *testing.T) {
	card := &validate.Scorecard{TotalTurns: 60, TotalSessions: 4, TotalSpendUSD: 0.1, PreventablePct: 30, ThresholdPct: 20, GoNoGo: "GO"}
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
	if turns, _ := got["total_turns"].(float64); turns != 60 {
		t.Fatalf("turns: %v", got["total_turns"])
	}
}

func TestPrintScorecardText(t *testing.T) {
	card := &validate.Scorecard{TotalTurns: 60, TotalSessions: 4, TotalSpendUSD: 0.995475, PreventablePct: 44.53, ThresholdPct: 20, GoNoGo: "GO"}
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

func TestReportNoArgsAutoDiscoversClaudeLogs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".claude", "projects", "project")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":2},"content":[]}}`
	if err := os.WriteFile(filepath.Join(root, "session.jsonl"), []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := newReportCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "TURNS") || !strings.Contains(out.String(), "1") {
		t.Fatalf("expected discovered scorecard, got: %s", out.String())
	}
}

func TestReportNoArgsMissingLogsIsHelpful(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cmd := newReportCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("no logs should be a helpful success: %v", err)
	}
	if !strings.Contains(out.String(), filepath.Join(os.Getenv("HOME"), ".claude", "projects")) || !strings.Contains(out.String(), "--path") {
		t.Fatalf("missing searched path/help: %s", out.String())
	}
}

func TestReportPathFileAndLegacyImportFlag(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".claude", "projects", "p")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":2},"content":[]}}`
	path := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--path", path, "--json"}, {"--import-claude-logs", "--json"}} {
		cmd := newReportCmd()
		cmd.SetArgs(args)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("args %v: %v", args, err)
		}
		var card map[string]any
		if err := json.Unmarshal(out.Bytes(), &card); err != nil {
			t.Fatalf("args %v: invalid output %q: %v", args, out.String(), err)
		}
		if got := card["total_turns"].(float64); got != 1 {
			t.Fatalf("args %v: turns %v", args, got)
		}
	}
}

func TestReportPathAndFilters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	lines := []string{
		`{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":2},"content":[]}}`,
		`{"type":"assistant","timestamp":"2026-12-03T10:00:00Z","sessionId":"s","message":{"model":"claude-sonnet-4","usage":{"input_tokens":20,"output_tokens":3},"content":[]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := newReportCmd()
	cmd.SetArgs([]string{"--path", dir, "--agent", "claude", "--since", "2026-12-02", "--until", "2026-12-03", "--json"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	var card map[string]any
	if err := json.Unmarshal(out.Bytes(), &card); err != nil {
		t.Fatalf("invalid JSON %q: %v", out.String(), err)
	}
	if got := card["total_turns"].(float64); got != 1 {
		t.Fatalf("filtered turns = %v", got)
	}
}

func TestReportShareRedactsSyntheticFixture(t *testing.T) {
	projectName := "project-super-private-xyz"
	sessionID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	fakeSecret := "sk-ant-aaaaaaaaaaaaaaaaaaaaaaaa"
	fakeToken := "ghp_abcdefghijklmnopqrstuvwxyz123456"
	privateHome := "/Users/fakealice/private/project"
	privatePath := "/tmp/fake-project/secret.txt"

	dir := t.TempDir()
	projectDir := filepath.Join(dir, projectName)
	if err := os.MkdirAll(projectDir, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"user","sessionId":"` + sessionID + `","message":{"content":[{"type":"text","text":"` + fakeSecret + ` in ` + projectName + `"},{"type":"tool_result","is_error":true,"content":"Error: failed at ` + privateHome + ` with ` + fakeToken + `"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"` + sessionID + `","message":{"id":"m1","model":"unknown-local-model","usage":{"input_tokens":100,"output_tokens":10},"content":[{"type":"tool_use","name":"Read","input":{"file_path":"` + privatePath + `"}}]}}`,
	}
	path := filepath.Join(projectDir, sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	forbidden := []string{fakeSecret, fakeToken, privateHome, privatePath, sessionID, projectName, "fakealice", "Error: failed"}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"text", []string{"--path", projectDir, "--share"}},
		{"json", []string{"--path", projectDir, "--share", "--json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := newReportCmd()
			cmd.SetArgs(tc.args)
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetErr(io.Discard)
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			got := out.String()
			for _, bad := range forbidden {
				if strings.Contains(got, bad) {
					t.Fatalf("share output retained %q: %s", bad, got)
				}
			}
			if tc.name == "json" {
				var card map[string]any
				if err := json.Unmarshal(out.Bytes(), &card); err != nil {
					t.Fatalf("invalid share JSON %q: %v", got, err)
				}
				if turns, _ := card["total_turns"].(float64); turns != 1 {
					t.Fatalf("share turns = %v", card["total_turns"])
				}
			} else {
				if strings.Contains(got, "\x1b[") {
					t.Fatalf("share text contains ANSI escapes: %q", got)
				}
				if !strings.Contains(got, "SHARE-SAFE") {
					t.Fatalf("share text missing notice: %s", got)
				}
			}
		})
	}
}

func TestReportShareScrubsFileModeModelNames(t *testing.T) {
	fakeSecret := "sk-ant-aaaaaaaaaaaaaaaaaaaaaaaa"
	path := filepath.Join(t.TempDir(), "validation.jsonl")
	line := `{"timestamp":"2026-12-01T10:00:00Z","session_id":"` + "session_private_abc123" + `","model":"` + fakeSecret + `","input_tokens":10,"output_tokens":2,"cost_usd":0.01}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := newReportCmd()
	cmd.SetArgs([]string{"--file", path, "--share", "--json"})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Contains(got, fakeSecret) || strings.Contains(got, "session_private_abc123") {
		t.Fatalf("share output retained private value: %s", got)
	}
	var card map[string]any
	if err := json.Unmarshal(out.Bytes(), &card); err != nil {
		t.Fatalf("invalid share JSON %q: %v", got, err)
	}
	models, _ := card["unknown_models"].([]any)
	if len(models) != 1 || !strings.Contains(models[0].(string), "<redacted:") {
		t.Fatalf("unknown model not scrubbed: %v", models)
	}
}

func TestReportShareErrorsOmitLocalPaths(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home-super-private")
	t.Setenv("HOME", home)
	privateMissing := filepath.Join(home, "secret-project", "missing.jsonl")
	for _, args := range [][]string{
		{"--file", privateMissing, "--share"},
		{"--path", filepath.Join(home, "secret-project"), "--share"},
		{"--share", "--since", privateMissing},
	} {
		cmd := newReportCmd()
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		err := cmd.Execute()
		if err == nil {
			t.Fatalf("args %v: expected error", args)
		}
		if strings.Contains(err.Error(), home) || strings.Contains(err.Error(), "secret-project") {
			t.Fatalf("args %v leaked path in share error: %v", args, err)
		}
	}
}

func TestReportShareNoLogsOmitsSearchedPath(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home-super-private")
	t.Setenv("HOME", home)
	for _, args := range [][]string{{"--share"}, {"--share", "--json"}} {
		cmd := newReportCmd()
		cmd.SetArgs(args)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), home) {
			t.Fatalf("args %v leaked searched path: %s", args, out.String())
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
