package monitor

import (
	"bytes"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mani90/agentguard/internal/telemetry"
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

func TestSnapshotTracksContextPressureAndRoutingSavings(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	// Legacy haiku row: no routing fields, so the monitor derives the
	// counterfactual from the pricing table.
	state.Add(telemetry.TurnRecord{Timestamp: now.Add(-2 * time.Second), SessionID: "s", Model: "claude-haiku-4", InputTokens: 1_000_000, CostUSD: 0.80})
	// Latest turn on Sonnet: 60k input + 20k cache read + 20k output = 100k.
	state.Add(telemetry.TurnRecord{Timestamp: now, SessionID: "s", Model: "claude-sonnet-4", InputTokens: 60_000, CacheReadTokens: 20_000, OutputTokens: 20_000, CostUSD: 0.50})

	got := state.Snapshot(now)
	if len(got.Sessions) != 1 {
		t.Fatalf("sessions: %+v", got.Sessions)
	}
	session := got.Sessions[0]
	if session.ContextTokens != 100_000 || session.ContextLimit != 200_000 || session.ContextPct != 50 {
		t.Fatalf("context: tokens=%d limit=%d pct=%v", session.ContextTokens, session.ContextLimit, session.ContextPct)
	}
	if got.ContextPct != 50 {
		t.Fatalf("snapshot context pressure = %v", got.ContextPct)
	}
	// The 1M-input haiku turn displaces Sonnet: 3.00 - 0.80 = 2.20.
	if math.Abs(session.SavedUSD-2.20) > 1e-6 || math.Abs(got.SavedUSD-2.20) > 1e-6 {
		t.Fatalf("saved: session=%v snapshot=%v", session.SavedUSD, got.SavedUSD)
	}
}

func TestSnapshotPrefersCapturedRoutingOutcome(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	state.Add(telemetry.TurnRecord{
		Timestamp: now, SessionID: "s", Model: "claude-haiku-4", InputTokens: 1_000_000, CostUSD: 0.90,
		BaselineModel: "claude-sonnet-4", SavedUSD: 0.25,
	})
	got := state.Snapshot(now)
	if math.Abs(got.SavedUSD-0.25) > 1e-9 {
		t.Fatalf("captured outcome ignored: %v", got.SavedUSD)
	}
}

func TestSnapshotContextPressureUnavailableForUnknownModel(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	state.Add(telemetry.TurnRecord{Timestamp: now, SessionID: "s", Model: "totally-unknown", InputTokens: 4_000})
	got := state.Snapshot(now)
	if got.Sessions[0].ContextTokens != 4_000 || got.Sessions[0].ContextLimit != 0 || got.Sessions[0].ContextPct != 0 {
		t.Fatalf("unknown model context: %+v", got.Sessions[0])
	}
	if got.ContextPct != 0 {
		t.Fatalf("snapshot pressure = %v", got.ContextPct)
	}
	var out bytes.Buffer
	if err := Render(&out, got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "4,000 tokens (window unknown)") {
		t.Fatalf("unknown window should still show tokens: %s", out.String())
	}
}

func TestRenderShowsContextPressureAndRoutingSavings(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	snapshot := Snapshot{
		UpdatedAt:  now,
		ContextPct: 82,
		SavedUSD:   0.1234,
		Sessions: []Session{{
			ID: "s", Model: "claude-sonnet-4", Turns: 2,
			ContextTokens: 164_000, ContextLimit: 200_000, ContextPct: 82, SavedUSD: 0.1234,
		}},
	}
	var out bytes.Buffer
	if err := Render(&out, snapshot); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"CONTEXT",
		"164,000 / 200,000 tokens (82%) — high",
		"SAVED",
		"$0.1234",
		"Context pressure:",
		"worst 82% across sessions — high",
		"Routing saved:",
		"estimated vs frontier baseline",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("render missing %q: %s", want, out.String())
		}
	}
}

func TestRenderLabelsUnavailableData(t *testing.T) {
	var out bytes.Buffer
	err := Render(&out, Snapshot{UpdatedAt: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"agentguard / top", "LIVE TRACE MONITOR", "Context pressure: unavailable", "no cheaper-tier routing captured", "Agent tree: session IDs only", "No turns captured yet."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("render missing %q: %s", want, out.String())
		}
	}
}

func TestViewTreeToggleHidesHierarchy(t *testing.T) {
	view := &View{Tree: func(Snapshot) string { return "AGENT TREE\n  repo\n" }, ShowTree: true}
	if view.HandleCommand("t", 1) {
		t.Fatal("t must not quit")
	}
	if view.ShowTree {
		t.Fatal("t should hide the tree")
	}
	var hidden bytes.Buffer
	if err := RenderInteractive(&hidden, Snapshot{UpdatedAt: time.Now()}, view); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hidden.String(), "AGENT TREE") {
		t.Fatalf("hidden tree still rendered:\n%s", hidden.String())
	}
	view.HandleCommand("t", 1)
	if !view.ShowTree {
		t.Fatal("t should show the tree again")
	}
	var shown bytes.Buffer
	if err := RenderInteractive(&shown, Snapshot{UpdatedAt: time.Now()}, view); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(shown.String(), "AGENT TREE") {
		t.Fatalf("tree missing after toggle:\n%s", shown.String())
	}
	if !strings.Contains(shown.String(), "t tree") {
		t.Fatalf("tree key hint missing:\n%s", shown.String())
	}
}

func TestViewWithoutTreeOmitsTreeHint(t *testing.T) {
	var out bytes.Buffer
	if err := RenderInteractive(&out, Snapshot{UpdatedAt: time.Now()}, &View{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "t tree") {
		t.Fatalf("tree hint shown without a tree provider:\n%s", out.String())
	}
}

func TestRenderWithTreeShowsAgentHierarchy(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	anchors := map[string]telemetry.Anchor{
		"dir:/work/repo": {Key: "dir:/work/repo", Name: "repo"},
		"agent:a1":       {Key: "agent:a1", Name: "a1", Parent: "dir:/work/repo", Sessions: []string{"sess-agent"}},
	}
	snapshot := Snapshot{
		UpdatedAt: now,
		Sessions:  []Session{{ID: "sess-agent", Turns: 3, CostUSD: 0.5, AgentKey: "agent:a1"}},
	}
	var out bytes.Buffer
	err := RenderWithTree(&out, snapshot, TreeOptions{Sessions: snapshot.Sessions, Anchors: anchors, Costs: true})
	if err != nil {
		t.Fatal(err)
	}
	rendered := out.String()
	for _, want := range []string{"Agent tree:", "repo", "a1", "3 turn(s)", "$0.5000"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("tree missing %q from output:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "session IDs only") {
		t.Fatalf("tree should replace the placeholder:\n%s", rendered)
	}
}

func TestRenderWithTreeKeepsQuietSubagents(t *testing.T) {
	anchors := map[string]telemetry.Anchor{
		"dir:/work/repo": {Key: "dir:/work/repo", Name: "repo", Sessions: []string{"s1"}},
		"agent:quiet":    {Key: "agent:quiet", Name: "quiet", Parent: "dir:/work/repo"},
	}
	var out bytes.Buffer
	snapshot := Snapshot{UpdatedAt: time.Now(), Sessions: []Session{{ID: "s1", Turns: 1}}}
	if err := RenderWithTree(&out, snapshot, TreeOptions{Sessions: snapshot.Sessions, Anchors: anchors}); err != nil {
		t.Fatal(err)
	}
	rendered := out.String()
	if !strings.Contains(rendered, "quiet") {
		t.Fatalf("quiet subagent missing from tree:\n%s", rendered)
	}
	if strings.Contains(rendered, "session IDs only") {
		t.Fatalf("tree fell back despite anchors:\n%s", rendered)
	}
}

func TestRenderWithTreeFallsBackWithoutAnchors(t *testing.T) {
	var out bytes.Buffer
	if err := RenderWithTree(&out, Snapshot{UpdatedAt: time.Now()}, TreeOptions{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "Agent tree: session IDs only") {
		t.Fatalf("missing fallback line:\n%s", out.String())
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
