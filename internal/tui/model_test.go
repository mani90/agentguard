package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mani90/agentguard/internal/monitor"
	"github.com/mani90/agentguard/internal/telemetry"
)

type fakeController struct {
	active    []ActiveStream
	cancelled []string
	err       error
}

func (f *fakeController) Active(context.Context) ([]ActiveStream, error) {
	return f.active, f.err
}

func (f *fakeController) Cancel(_ context.Context, session string) (int, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.cancelled = append(f.cancelled, session)
	return 1, nil
}

func tracePath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "trace.jsonl")
}

func newTestModel(t *testing.T, ctrl Controller) (Model, string) {
	t.Helper()
	path := tracePath(t)
	data := recordOne + "\n" + recordTwo + "\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	tailer, err := monitor.OpenTailer(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tailer.Close() })
	m := NewModel(tailer, ctrl, time.Second, false, nil)
	m.width = 120
	m.height = 34
	return m, path
}

func appendTraceLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func press(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func apply(m Model, msg tea.Msg) Model {
	next, _ := m.Update(msg)
	return next.(Model)
}

const recordOne = `{"timestamp":"2026-12-07T12:00:00Z","session_id":"alpha","model":"claude-sonnet-4","input_tokens":1000,"cache_read_tokens":2000,"cache_write_tokens":100,"output_tokens":50,"cost_usd":0.25,"secret_pattern_hits":{"api_key":1},"error_signatures":["tool failed"]}`
const recordTwo = `{"timestamp":"2026-12-07T12:01:00Z","session_id":"beta","model":"gpt-5","input_tokens":3000,"cache_read_tokens":10,"cache_write_tokens":20,"output_tokens":80,"cost_usd":0.5}`
const recordThree = `{"timestamp":"2026-12-07T12:02:00Z","session_id":"gamma","model":"gpt-5","input_tokens":1,"output_tokens":1,"cost_usd":0.01}`
const recordRouting = `{"timestamp":"2026-12-07T12:03:00Z","session_id":"gamma","model":"claude-haiku-4","input_tokens":190000,"output_tokens":5000,"cost_usd":0.1,"baseline_model":"claude-sonnet-4","saved_usd":0.42}`

func TestTreeToggleShowsAgentPane(t *testing.T) {
	m, _ := newTestModel(t, &fakeController{})
	m.tree = func() monitor.TreeOptions {
		return monitor.TreeOptions{
			Sessions: []monitor.Session{{ID: "alpha", AgentKey: "dir:/work/repo", Turns: 2}},
			Anchors:  map[string]telemetry.Anchor{"dir:/work/repo": {Key: "dir:/work/repo", Name: "repo"}},
		}
	}
	m.showTree = true
	m.refreshTree()
	view := m.View()
	for _, want := range []string{"AGENT TREE", "repo", "t tree"} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	hidden := apply(m, press("t"))
	if hidden.showTree {
		t.Fatal("t should hide the tree pane")
	}
	if strings.Contains(hidden.View(), "AGENT TREE") {
		t.Fatal("hidden tree still rendered")
	}
	if hidden.status != "Agent tree hidden" {
		t.Fatalf("status = %q", hidden.status)
	}
}

func TestTreeKeyReportsUnavailableProvider(t *testing.T) {
	m, _ := newTestModel(t, &fakeController{})
	if m.tree != nil {
		t.Fatal("test model should start without a tree provider")
	}
	next := apply(m, press("t"))
	if !strings.Contains(next.status, "Agent tree unavailable") {
		t.Fatalf("status = %q", next.status)
	}
}

func TestModelViewRendersFullScreenDashboard(t *testing.T) {
	m, _ := newTestModel(t, &fakeController{})
	view := m.View()
	for _, want := range []string{
		"agentguard", "/ top", "LIVE AGENT CONSOLE",
		"SESSIONS", "INSPECTOR", "alpha", "beta",
		"STREAM CONTROL", "NAVIGATE", "q", "K", "SPEND",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "\x1b[") {
		t.Fatalf("color-disabled view contains ANSI: %q", view)
	}
	if got := len(strings.Split(view, "\n")); got != 34 {
		t.Fatalf("view height = %d, want 34", got)
	}
}

func TestModelNavigationSortAndPause(t *testing.T) {
	m, path := newTestModel(t, &fakeController{})
	if m.selected != 0 {
		t.Fatalf("initial selection = %d", m.selected)
	}
	m = apply(m, press("j"))
	if m.selected != 1 {
		t.Fatalf("selection after j = %d", m.selected)
	}
	m = apply(m, press("1"))
	if m.selected != 0 {
		t.Fatalf("selection after 1 = %d", m.selected)
	}
	m = apply(m, press("m"))
	if !m.sortSpend {
		t.Fatal("m did not enable spend sort")
	}
	m = apply(m, press("p"))
	if !m.paused {
		t.Fatal("p did not pause refresh")
	}
	before := m.snapshot.Turns
	appendTraceLine(t, path, recordThree)
	m = apply(m, tickMsg(time.Now()))
	if m.snapshot.Turns != before {
		t.Fatalf("paused tick changed turns from %d to %d", before, m.snapshot.Turns)
	}
	m = apply(m, press("p"))
	if m.paused {
		t.Fatal("p did not resume refresh")
	}
	if m.snapshot.Turns != before+1 {
		t.Fatalf("resume turns = %d, want %d", m.snapshot.Turns, before+1)
	}
}

func TestModelCancelSelectedStream(t *testing.T) {
	ctrl := &fakeController{}
	m, _ := newTestModel(t, ctrl)
	want := m.selectedSessionID()
	next, cmd := m.handleKey(press("K"))
	m = next.(Model)
	if cmd == nil {
		t.Fatal("K returned no cancel command")
	}
	msg, ok := cmd().(cancelMsg)
	if !ok {
		t.Fatal("K command did not return cancelMsg")
	}
	if msg.cancelled != 1 || len(ctrl.cancelled) != 1 || ctrl.cancelled[0] != want {
		t.Fatalf("cancel = %+v, fake = %+v, want session %q", msg, ctrl.cancelled, want)
	}
	m = apply(m, msg)
	if !strings.Contains(m.status, "Cancelled 1 active stream") {
		t.Fatalf("status = %q", m.status)
	}
}

func TestModelShowsActiveOnlySessions(t *testing.T) {
	m, _ := newTestModel(t, &fakeController{})
	m.applyActive([]ActiveStream{{
		SessionID: "live-only",
		Model:     "claude-haiku-4",
		StartedAt: time.Now().Add(-time.Second),
	}}, nil)
	if got := len(m.rows()); got != 3 {
		t.Fatalf("rows = %d, want 3", got)
	}
	if !strings.Contains(m.View(), "live-only") || !strings.Contains(m.View(), "LIVE") {
		t.Fatalf("active-only session missing:\n%s", m.View())
	}
}

func TestModelCompactView(t *testing.T) {
	m, _ := newTestModel(t, &fakeController{})
	m.width = 60
	m.height = 16
	view := m.View()
	if !strings.Contains(view, "agentguard") || !strings.Contains(view, "NAVIGATE") {
		t.Fatalf("compact view missing brand or keys:\n%s", view)
	}
}

func TestInspectorShowsContextAndRoutingSavings(t *testing.T) {
	path := tracePath(t)
	if err := os.WriteFile(path, []byte(recordRouting+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tailer, err := monitor.OpenTailer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tailer.Close()
	m := NewModel(tailer, nil, time.Second, false, nil)
	m.width = 140
	m.height = 40
	view := m.View()
	for _, want := range []string{
		"CONTEXT",
		"195,000 / 200,000 (98%) critical",
		"SAVED",
		"$0.4200",
		"CTX 98%",
		"SAVED $0.4200",
	} {
		if !strings.Contains(view, want) {
			t.Fatalf("inspector missing %q: %s", want, view)
		}
	}
}

func TestShortInspectorKeepsContextPressure(t *testing.T) {
	path := tracePath(t)
	if err := os.WriteFile(path, []byte(recordRouting+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tailer, err := monitor.OpenTailer(path)
	if err != nil {
		t.Fatal(err)
	}
	defer tailer.Close()
	m := NewModel(tailer, nil, time.Second, false, nil)
	m.width = 100
	m.height = 24
	view := m.View()
	if !strings.Contains(view, "CONTEXT") || !strings.Contains(view, "98%") {
		t.Fatalf("short pane dropped context pressure:\n%s", view)
	}
	if strings.Count(view, "LAST SEEN") != 1 {
		t.Fatalf("pane should stay within its height:\n%s", view)
	}
	if lines := strings.Count(strings.TrimRight(view, "\n"), "\n") + 1; lines > m.height {
		t.Fatalf("view is %d lines tall, want <= %d", lines, m.height)
	}
}

func TestFormatCount(t *testing.T) {
	for input, want := range map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567"} {
		if got := formatCount(input); got != want {
			t.Fatalf("formatCount(%d) = %q, want %q", input, got, want)
		}
	}
}

func TestModelErrorClearsStaleActiveStreams(t *testing.T) {
	m, _ := newTestModel(t, &fakeController{})
	m.applyActive([]ActiveStream{{SessionID: "stale", Model: "m"}}, nil)
	m.applyActive(nil, context.Canceled)
	if len(m.active) != 0 {
		t.Fatalf("stale active sessions retained: %+v", m.active)
	}
	if m.controlOK {
		t.Fatal("control should be marked offline")
	}
}

func newModelFromTrace(t *testing.T, lines ...string) Model {
	t.Helper()
	path := tracePath(t)
	data := ""
	for _, line := range lines {
		data += line + "\n"
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	tailer, err := monitor.OpenTailer(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tailer.Close() })
	m := NewModel(tailer, nil, time.Second, false, nil)
	m.width = 120
	m.height = 34
	return m
}

const loopTraceTurn1 = `{"timestamp":"2026-12-07T12:00:00Z","session_id":"loopy","model":"claude-sonnet-4","input_tokens":100,"cost_usd":0.1,"tool_names_invoked":["Read"],"tool_target_paths":["main.go"],"secret_pattern_hits":{"env_file":1}}`
const loopTraceTurn2 = `{"timestamp":"2026-12-07T12:00:01Z","session_id":"loopy","model":"claude-sonnet-4","input_tokens":100,"cost_usd":0.1,"tool_names_invoked":["Read"],"tool_target_paths":["main.go"]}`
const loopTraceTurn3 = `{"timestamp":"2026-12-07T12:00:02Z","session_id":"loopy","model":"claude-sonnet-4","input_tokens":100,"cost_usd":0.1,"tool_names_invoked":["Read"],"tool_target_paths":["main.go"],"error_signatures":["build failed"]}`

func TestInspectorShowsLoopSubScoresAndFindings(t *testing.T) {
	m := newModelFromTrace(t, loopTraceTurn1, loopTraceTurn2, loopTraceTurn3)
	view := m.View()
	for _, want := range []string{"LOOP", "cycle 100%", "cycle 100% Read main.go ×3", "FINDINGS 2", "⏎ browse"} {
		if !strings.Contains(view, want) {
			t.Fatalf("inspector missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "esc close") {
		t.Fatalf("findings should not be focused before tab:\n%s", view)
	}
}

func TestFindingsFocusNavigatesEvents(t *testing.T) {
	m := newModelFromTrace(t, loopTraceTurn1, loopTraceTurn2, loopTraceTurn3)
	if m.focus != focusSessions || m.findingSel != 0 {
		t.Fatalf("initial focus = %v sel = %d", m.focus, m.findingSel)
	}
	focused := apply(m, press("\t"))
	if focused.focus != focusFindings {
		t.Fatal("tab should focus the findings list")
	}
	if !strings.Contains(focused.View(), "esc close") {
		t.Fatal("focused pane should advertise esc close")
	}
	if !strings.Contains(focused.View(), "→ build failed") {
		t.Fatalf("selected finding detail missing:\n%s", focused.View())
	}
	moved := apply(focused, press("j"))
	if moved.findingSel != 1 {
		t.Fatalf("j moved finding selection to %d, want 1", moved.findingSel)
	}
	if moved.selected != focused.selected {
		t.Fatal("browsing findings must not change the selected session")
	}
	if !strings.Contains(moved.View(), "→ env_file") {
		t.Fatalf("second finding detail missing:\n%s", moved.View())
	}
	clamped := apply(apply(moved, press("j")), press("j"))
	if clamped.findingSel != 1 {
		t.Fatalf("finding selection escaped the list: %d", clamped.findingSel)
	}
	back := apply(clamped, press("esc"))
	if back.focus != focusSessions {
		t.Fatal("esc should return j/k to the session list")
	}
	if back.status != "Findings closed" {
		t.Fatalf("status = %q", back.status)
	}
	if _, cmd := back.Update(press("q")); cmd == nil {
		t.Fatal("q should still quit after leaving the findings list")
	}
}

func TestFindingsFocusRefusesEmptySession(t *testing.T) {
	m := newModelFromTrace(t, loopTraceTurn1, recordTwo)
	// The newest session is beta, which has no captured findings.
	if got := m.selectedSessionID(); got != "beta" {
		t.Fatalf("selected session = %q, want beta", got)
	}
	next := apply(m, press("\t"))
	if next.focus != focusSessions {
		t.Fatal("empty findings list must not take focus")
	}
	if !strings.Contains(next.status, "No security or error events") {
		t.Fatalf("status = %q", next.status)
	}
}

func TestFindingsSelectionResetsWithSession(t *testing.T) {
	m := newModelFromTrace(t, loopTraceTurn1, loopTraceTurn2, loopTraceTurn3, recordTwo)
	// beta is the newest session, so walk down to the looping one.
	m = apply(m, press("j"))
	if got := m.selectedSessionID(); got != "loopy" {
		t.Fatalf("selected session = %q, want loopy", got)
	}
	focused := apply(m, press("\t"))
	if focused.focus != focusFindings {
		t.Fatal("tab should focus findings")
	}
	moved := apply(focused, press("j"))
	if moved.findingSel != 1 {
		t.Fatalf("finding selection = %d, want 1", moved.findingSel)
	}
	// A number key still switches sessions and resets the finding cursor.
	switched := apply(moved, press("1"))
	if got := switched.selectedSessionID(); got != "beta" {
		t.Fatalf("selected session = %q, want beta", got)
	}
	if switched.findingSel != 0 {
		t.Fatalf("finding selection should reset on session change: %d", switched.findingSel)
	}
	if switched.focus != focusSessions {
		t.Fatal("a session without findings must drop the findings focus")
	}
}
