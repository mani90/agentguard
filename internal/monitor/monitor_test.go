package monitor

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/epnmanikandan/agentguard/internal/telemetry"
)

func TestSnapshotAggregatesSessionsAndBurn(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	state := &State{}
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-30 * time.Second), SessionID: "s1", Model: "model-a", InputTokens: 10, CacheReadTokens: 2, CacheWriteTokens: 1, OutputTokens: 3, CostUSD: .02, ToolNamesInvoked: []string{"Read"}, ToolTargetPaths: []string{"main.go"}, SecretPatternHits: map[string]int{"env_file": 1}})
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-20 * time.Second), SessionID: "s1", Model: "model-a", InputTokens: 20, CostUSD: .03, ToolNamesInvoked: []string{"Read"}, ToolTargetPaths: []string{"main.go"}})
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-10 * time.Second), SessionID: "s1", Model: "model-a", InputTokens: 30, CostUSD: .04, ToolNamesInvoked: []string{"Read"}, ToolTargetPaths: []string{"main.go"}, ErrorSignatures: []string{"test failed: expected ok"}})
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-5 * time.Second), SessionID: "s2", Model: "model-b", CostUSD: .01})

	got := state.Snapshot(now)
	if got.Turns != 4 || len(got.Sessions) != 2 {
		t.Fatalf("snapshot counts: %+v", got)
	}
	if got.SpendUSD < .099 || got.SpendUSD > .101 {
		t.Fatalf("spend = %f", got.SpendUSD)
	}
	if got.BurnPerMin <= 0 {
		t.Fatalf("burn rate = %f", got.BurnPerMin)
	}
	if got.Sessions[0].ID != "s2" || got.Sessions[1].ID != "s1" {
		t.Fatalf("session order: %+v", got.Sessions)
	}
	if !got.Sessions[1].LoopRisk {
		t.Fatal("expected repeated tool signal loop risk")
	}
	if got.Sessions[1].LastTool != "Read" || got.Sessions[1].Turns != 3 || got.Sessions[1].Input != 60 || got.Sessions[1].CacheRead != 2 || got.Sessions[1].CacheWrite != 1 || got.Sessions[1].Output != 3 || got.Sessions[1].SecretHits != 1 || got.Sessions[1].LastError != "test failed: expected ok" {
		t.Fatalf("session details: %+v", got.Sessions[1])
	}
}

func TestSnapshotMergesLegacySerializedSessionIDs(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-time.Second), SessionID: `session_id":"same-session"}`, Model: "model-a", CostUSD: .1})
	state.Add(telemetry.TurnRecord{Timestamp: now, SessionID: `session_id":"same-session","fallback_check":1}`, Model: "model-b", CostUSD: .2})
	got := state.Snapshot(now)
	if len(got.Sessions) != 1 || got.Sessions[0].ID != "same-session" || got.Sessions[0].Turns != 2 {
		t.Fatalf("legacy records were not grouped: %+v", got.Sessions)
	}
}

func TestSnapshotIgnoresOldSpendForBurnAndTracksErrorLoop(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-time.Hour), SessionID: "s", CostUSD: 5, ErrorSignatures: []string{"same"}})
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-20 * time.Second), SessionID: "s", CostUSD: .1, ErrorSignatures: []string{"same"}})
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-10 * time.Second), SessionID: "s", CostUSD: .2, ErrorSignatures: []string{"same"}})
	got := state.Snapshot(now)
	if got.BurnPerMin > 2 {
		t.Fatalf("old spend leaked into burn rate: %f", got.BurnPerMin)
	}
	if !got.Sessions[0].LoopRisk {
		t.Fatal("expected repeated error loop risk")
	}
	if got.LoopWaste <= 0 {
		t.Fatal("expected estimated loop waste")
	}
}

func TestRenderLabelsUnavailableData(t *testing.T) {
	var out bytes.Buffer
	err := Render(&out, Snapshot{UpdatedAt: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"agentguard / top", "LIVE TRACE MONITOR", "Context pressure: unavailable", "Agent tree: session IDs only", "No turns captured yet."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("render missing %q: %s", want, out.String())
		}
	}
}

func TestRenderShowsInspectorDetails(t *testing.T) {
	var out bytes.Buffer
	snapshot := Snapshot{UpdatedAt: time.Now(), Sessions: []Session{{ID: "session-1", Model: "model-a", Turns: 2, Input: 120, CacheRead: 40, CacheWrite: 10, Output: 20, LastTool: "Read", LoopRisk: true, SecretHits: 2, LastError: "compiler: build failed"}}}
	if err := Render(&out, snapshot); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"TOKENS  input 120   cache read 40   cache write 10   output 20", "SECURITY  2 pattern hit(s) — review indicators", "LAST ERROR  compiler: build failed"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q from output:\n%s", want, out.String())
		}
	}
}

func TestFormatCountGroupsThousands(t *testing.T) {
	for n, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 11602: "11,602", 1084000: "1,084,000", -1200: "-1,200"} {
		if got := formatCount(n); got != want {
			t.Fatalf("formatCount(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestDisplayIDSanitizesTerminalControls(t *testing.T) {
	got := displayID("first\nsecond\x1b[31m", 40)
	if strings.ContainsAny(got, "\n\r\x1b") {
		t.Fatalf("terminal control leaked in %q", got)
	}
	if got != "first second[31m" {
		t.Fatalf("sanitized display = %q", got)
	}
}

func TestReadKeyCommandsDoNotRequireNewline(t *testing.T) {
	commands := make(chan string, 8)
	done := make(chan struct{})
	if err := readKeyCommands(strings.NewReader("jkm2q"), commands, done); err != nil {
		t.Fatal(err)
	}
	close(commands)
	var got []string
	for command := range commands {
		got = append(got, command)
	}
	if strings.Join(got, ",") != "j,k,m,2,q" {
		t.Fatalf("commands = %v", got)
	}
}

func TestReadLineCommandsKeepPipeFallback(t *testing.T) {
	commands := make(chan string, 2)
	if err := readLineCommands(strings.NewReader("j\nq\n"), commands, make(chan struct{})); err != nil {
		t.Fatal(err)
	}
	if got := <-commands; got != "j" {
		t.Fatalf("first command = %q", got)
	}
	if got := <-commands; got != "q" {
		t.Fatalf("second command = %q", got)
	}
}

func TestInteractiveViewCommands(t *testing.T) {
	view := &View{}
	if view.HandleCommand("down", 3) || view.Selected != 1 {
		t.Fatalf("down: %+v", view)
	}
	if view.HandleCommand("3", 3) || view.Selected != 2 {
		t.Fatalf("number selection: %+v", view)
	}
	if view.HandleCommand("j", 3) || view.Selected != 2 {
		t.Fatalf("selection should clamp: %+v", view)
	}
	if view.HandleCommand("up", 3) || view.Selected != 1 {
		t.Fatalf("up: %+v", view)
	}
	if view.HandleCommand("m", 3) || !view.SortSpend || view.Selected != 0 {
		t.Fatalf("sort toggle: %+v", view)
	}
	if !view.HandleCommand("q", 3) {
		t.Fatal("q should quit the monitor")
	}
}

func TestPaintUsesANSIOnlyWhenEnabled(t *testing.T) {
	if got := paint("hello", "31", false); got != "hello" {
		t.Fatalf("disabled color = %q", got)
	}
	if got := paint("hello", "31", true); got != "\x1b[31mhello\x1b[0m" {
		t.Fatalf("enabled color = %q", got)
	}
}

func TestRenderInteractiveSortAndSelectedDetails(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	snapshot := Snapshot{Sessions: []Session{
		{ID: "recent", Model: "model-a", CostUSD: .1, Input: 10},
		{ID: "expensive", Model: "model-b", CostUSD: .9, Input: 99, LastError: "build failed"},
	}}
	view := &View{SortSpend: true}
	var out bytes.Buffer
	if err := RenderInteractive(&out, snapshot, view); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "›  1 expensive") || !strings.Contains(out.String(), "TOKENS  input 99") || !strings.Contains(out.String(), "LAST ERROR  build failed") {
		t.Fatalf("interactive view missing sorted selected session details:\n%s", out.String())
	}
}

func TestRunInteractiveQuitsOnCommand(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	path := t.TempDir() + "/trace.jsonl"
	if err := os.WriteFile(path, []byte(`{"timestamp":"2026-12-07T12:00:00Z","session_id":"s","model":"m","cost_usd":0.2}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunInteractive(path, time.Hour, strings.NewReader("q\n"), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "SESSION INSPECTOR") || !strings.Contains(out.String(), "\n  s\n") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}

func TestNormalizeSessionIDExtractsSerializedFragment(t *testing.T) {
	got := normalizeSessionID(`session_id":"457edf8c-8db2-47f8-a56b-b856b49e7658"}`)
	if got != "457edf8c-8db2-47f8-a56b-b856b49e7658" {
		t.Fatalf("normalized ID = %q", got)
	}
}

func TestDisplayIDKeepsSuffix(t *testing.T) {
	got := displayID("session_id:457edf8c-8db2-47f8-a56b-b856b49e7658", 16)
	if got != "sessio...49e7658" {
		t.Fatalf("display id = %q", got)
	}
}

func TestReadRecordSkipsMalformedAndParsesValid(t *testing.T) {
	if _, ok := ReadRecord([]byte("not-json")); ok {
		t.Fatal("malformed record accepted")
	}
	got, ok := ReadRecord([]byte(`{"session_id":"s","cost_usd":0.2}`))
	if !ok || got.SessionID != "s" || got.CostUSD != .2 {
		t.Fatalf("record: %+v ok=%v", got, ok)
	}
}
