package validate

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/telemetry"
)

func sample(t *testing.T) *Scorecard {
	t.Helper()
	sc, err := AnalyzeFile(filepath.Join("..", "..", "testdata", "sample_validation.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func TestAnalyzeSample(t *testing.T) {
	sc := sample(t)
	if sc.TotalTurns != 8 {
		t.Fatalf("turns: %d", sc.TotalTurns)
	}
	if sc.TotalSessions != 3 {
		t.Fatalf("sessions: %d", sc.TotalSessions)
	}
	if sc.FirstTurn == "" || sc.LastTurn == "" {
		t.Fatalf("date range not set: %q %q", sc.FirstTurn, sc.LastTurn)
	}
	if math.Abs(sc.TotalSpendUSD-0.995475) > 1e-6 {
		t.Fatalf("spend: %v", sc.TotalSpendUSD)
	}
	if sc.InputTokens != 229200 || sc.CacheReadTokens != 50000 || sc.CacheWriteTokens != 1300 || sc.OutputTokens != 4355 {
		t.Fatalf("tokens: %+v", sc)
	}
	if sc.LoopSequences != 2 {
		t.Fatalf("loop sequences: %d", sc.LoopSequences)
	}
	// sess-1: 3 identical Bash+error turns = confirmed tool + error loops;
	// waste = repeat turns after the first (turns 2 and 3).
	if math.Abs(sc.LoopWasteUSD-0.29955) > 1e-6 {
		t.Fatalf("loop waste: %v", sc.LoopWasteUSD)
	}
	if sc.ReadOnlyOnFrontier != 3 {
		t.Fatalf("read-only frontier: %d", sc.ReadOnlyOnFrontier)
	}
	if math.Abs(sc.SmartRoutingSaveUSD-0.292085) > 1e-6 {
		t.Fatalf("routing save: %v", sc.SmartRoutingSaveUSD)
	}
	if sc.SecretExposureTurns != 1 {
		t.Fatalf("secret turns: %d", sc.SecretExposureTurns)
	}
	if sc.PreventableUSD != sc.LoopWasteUSD+sc.SmartRoutingSaveUSD {
		t.Fatalf("preventable usd mismatch: %v", sc.PreventableUSD)
	}
	// 8 turns < 50 sample floor -> INSUFFICIENT DATA even though pct is high.
	if sc.GoNoGo != "INSUFFICIENT DATA" {
		t.Fatalf("verdict: %s", sc.GoNoGo)
	}
	if len(sc.UnknownModels) != 0 || sc.SkippedLines != 0 {
		t.Fatalf("unexpected unknowns/skips: %+v", sc)
	}
}

func TestUpstreamZeroCostKeepsUnknownModelWarning(t *testing.T) {
	tr := mkTurn("s", time.Now().UTC(), 0, false, nil, nil, nil)
	tr.Model = "free"
	tr.CostSource = "upstream"
	sc := AnalyzeTurns([]telemetry.TurnRecord{tr})
	if sc.UpstreamCostTurns != 1 {
		t.Fatalf("upstream cost count: %d", sc.UpstreamCostTurns)
	}
	if len(sc.UnknownModels) != 1 || sc.UnknownModels[0] != "free" {
		t.Fatalf("zero may mean free or unpriced; expected warning, got %v", sc.UnknownModels)
	}
}

func TestApplyThreshold(t *testing.T) {
	// Sample scorecard: 8 turns, below the 50-turn sample floor -> INSUFFICIENT DATA.
	sc := sample(t)
	sc.ApplyThreshold(45)
	if sc.GoNoGo != "INSUFFICIENT DATA" {
		t.Fatalf("small sample must be INSUFFICIENT DATA: %s", sc.GoNoGo)
	}
	sc.ApplyThreshold(0)
	if sc.ThresholdPct != 20 {
		t.Fatalf("zero threshold must default to 20, got %v", sc.ThresholdPct)
	}

	// Above the sample floor: GO only when both % and absolute floor hold.
	big := func(sid string, cost float64) telemetry.TurnRecord {
		return mkTurn(sid, time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), cost, false, []string{"Bash"}, []string{"a"}, nil)
	}
	var turns []telemetry.TurnRecord
	for i := 0; i < 50; i++ {
		turns = append(turns, big(sessionOf(i), 0.2))
	}
	sc = AnalyzeTurns(turns)
	// 50 turns * $0.2 = $10 preventable on $10 total = 100%, above floor -> GO.
	sc.ApplyThreshold(20)
	if sc.GoNoGo != "GO" {
		t.Fatalf("large fixture over threshold should GO: %s", sc.GoNoGo)
	}
	// Blank IDs do not satisfy the nonblank-session sample floor.
	blankOnly := make([]telemetry.TurnRecord, 50)
	for i := range blankOnly {
		blankOnly[i] = big("", 0.2)
	}
	blankCard := AnalyzeTurns(blankOnly)
	blankCard.ApplyThreshold(20)
	if blankCard.TotalSessions != 0 || blankCard.GoNoGo != "INSUFFICIENT DATA" {
		t.Fatalf("blank sessions incorrectly satisfied sample floor: %+v", blankCard)
	}

	// Under threshold -> NO-GO (not GO).
	sc2 := AnalyzeTurns(turns)
	sc2.ApplyThreshold(100)
	if sc2.GoNoGo != "NO-GO" {
		t.Fatalf("large fixture under threshold should NO-GO: %s", sc2.GoNoGo)
	}

	// Percentage high but absolute amount below $5 floor -> NO-GO.
	var small []telemetry.TurnRecord
	for i := 0; i < 50; i++ {
		small = append(small, big(sessionOf(i), 0.01))
	}
	sc3 := AnalyzeTurns(small)
	sc3.ApplyThreshold(20)
	if sc3.GoNoGo != "NO-GO" {
		t.Fatalf("below dollar floor should NO-GO: %s", sc3.GoNoGo)
	}

	// GO never forced by loop sequences alone (no dollars).
	loopOnly := []telemetry.TurnRecord{
		mkTurn("s", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), 0, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC), 0, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", time.Date(2026, 12, 1, 10, 0, 2, 0, time.UTC), 0, false, []string{"Bash"}, []string{"a"}, nil),
	}
	sc4 := AnalyzeTurns(loopOnly)
	sc4.ApplyThreshold(20)
	if sc4.GoNoGo != "INSUFFICIENT DATA" {
		t.Fatalf("zero-cost loop must not force GO: %s", sc4.GoNoGo)
	}
}

// sessionOf cycles turns across 3 sessions to satisfy the A7 sample floor.
func sessionOf(i int) string {
	switch i % 3 {
	case 0:
		return "sess-a"
	case 1:
		return "sess-b"
	default:
		return "sess-c"
	}
}

func mkTurn(sid string, at time.Time, cost float64, readOnly bool, tools, paths, errs []string) telemetry.TurnRecord {
	return telemetry.TurnRecord{
		Timestamp:        at,
		SessionID:        sid,
		Provider:         "anthropic",
		Model:            "claude-sonnet-4",
		CostUSD:          cost,
		IsReadOnly:       readOnly,
		ToolNamesInvoked: tools,
		ToolTargetPaths:  paths,
		ErrorSignatures:  errs,
	}
}

func TestLoopDetectionConsecutive(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	turns := []telemetry.TurnRecord{
		mkTurn("s", base, 0.1, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", base.Add(time.Second), 0.2, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", base.Add(2*time.Second), 0.3, false, []string{"Bash"}, []string{"a"}, nil),
	}
	sc := AnalyzeTurns(turns)
	if sc.LoopSequences != 1 {
		t.Fatalf("sequences: %d", sc.LoopSequences)
	}
	// 3 repeats of a pure tool signal is a possible loop only; not charged.
	if math.Abs(sc.LoopWasteUSD-0) > 1e-9 {
		t.Fatalf("waste: %v (possible loop not waste)", sc.LoopWasteUSD)
	}
}

func TestLoopDetectionConfirmedFourRepeats(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	turns := []telemetry.TurnRecord{
		mkTurn("s", base, 0.1, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", base.Add(time.Second), 0.2, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", base.Add(2*time.Second), 0.3, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", base.Add(3*time.Second), 0.4, false, []string{"Bash"}, []string{"a"}, nil),
	}
	sc := AnalyzeTurns(turns)
	if sc.LoopSequences != 1 {
		t.Fatalf("sequences: %d", sc.LoopSequences)
	}
	// >= 4 repeats confirms a tool-only loop; waste = repeats after the first.
	if math.Abs(sc.LoopWasteUSD-0.9) > 1e-9 {
		t.Fatalf("waste: %v (turns 2-4 wasted)", sc.LoopWasteUSD)
	}
}

func TestLoopDetectionNonConsecutive(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	turns := []telemetry.TurnRecord{
		mkTurn("s", base, 1, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", base.Add(time.Second), 1, false, []string{"Edit"}, []string{"b"}, nil),
		mkTurn("s", base.Add(2*time.Second), 1, false, []string{"Bash"}, []string{"a"}, nil),
		mkTurn("s", base.Add(3*time.Second), 1, false, []string{"Bash"}, []string{"a"}, nil),
	}
	if sc := AnalyzeTurns(turns); sc.LoopSequences != 0 || sc.LoopWasteUSD != 0 {
		t.Fatalf("non-consecutive run flagged: %+v", sc)
	}
}

func TestLoopDetectionSessionsIsolated(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	turns := []telemetry.TurnRecord{
		mkTurn("a", base, 1, false, []string{"Bash"}, []string{"x"}, nil),
		mkTurn("a", base.Add(time.Second), 1, false, []string{"Bash"}, []string{"x"}, nil),
		mkTurn("b", base.Add(2*time.Second), 1, false, []string{"Bash"}, []string{"x"}, nil),
	}
	if sc := AnalyzeTurns(turns); sc.LoopSequences != 0 {
		t.Fatalf("sessions merged: %+v", sc)
	}
}

func TestLoopDetectionIgnoresEmptySession(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	turns := []telemetry.TurnRecord{
		mkTurn("", base, 1, false, []string{"Bash"}, []string{"x"}, nil),
		mkTurn("", base.Add(time.Second), 1, false, []string{"Bash"}, []string{"x"}, nil),
		mkTurn("", base.Add(2*time.Second), 1, false, []string{"Bash"}, []string{"x"}, nil),
	}
	if sc := AnalyzeTurns(turns); sc.LoopSequences != 0 {
		t.Fatalf("anonymous session analyzed: %+v", sc)
	}
}

func TestLoopWasteCountedOncePerTurn(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	turns := []telemetry.TurnRecord{
		mkTurn("s", base, 0.1, false, []string{"Bash", "Bash"}, []string{"a", "a"}, []string{"same"}),
		mkTurn("s", base.Add(time.Second), 0.2, false, []string{"Bash", "Bash"}, []string{"a", "a"}, []string{"same"}),
		mkTurn("s", base.Add(2*time.Second), 0.3, false, []string{"Bash", "Bash"}, []string{"a", "a"}, []string{"same"}),
	}
	sc := AnalyzeTurns(turns)
	// tool+./a run of 3 = possible loop; error run of 3 = confirmed loop.
	if sc.LoopSequences != 2 {
		t.Fatalf("expected tool+error sequences, got %d", sc.LoopSequences)
	}
	// Only the confirmed error signal is charged: turns 2 and 3.
	if math.Abs(sc.LoopWasteUSD-0.5) > 1e-9 {
		t.Fatalf("waste double counted: %v", sc.LoopWasteUSD)
	}
}

func TestRoutingExcludesWastedTurns(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	var turns []telemetry.TurnRecord
	for i := 0; i < 4; i++ {
		turns = append(turns, mkTurn("s", base.Add(time.Duration(i)*time.Second), 1.0, true, []string{"Read"}, []string{"a"}, nil))
	}
	sc := AnalyzeTurns(turns)
	// 4 identical read-only turns confirm a tool loop; turns 2-4 are waste.
	if sc.LoopSequences != 1 || math.Abs(sc.LoopWasteUSD-3.0) > 1e-9 {
		t.Fatalf("loops: %+v", sc)
	}
	// Only turn 1 is counted for routing (wasted turns excluded).
	if sc.ReadOnlyOnFrontier != 1 {
		t.Fatalf("routing counted wasted turns: %d", sc.ReadOnlyOnFrontier)
	}
	if math.Abs(sc.SmartRoutingSaveUSD-1.0) > 1e-9 {
		t.Fatalf("routing save: %v", sc.SmartRoutingSaveUSD)
	}
	if sc.PreventablePct != 100 {
		t.Fatalf("preventable: %v", sc.PreventablePct)
	}
}

func TestSecretsDoNotForceGO(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tr := mkTurn("s", base, 0.001, false, []string{"Bash"}, []string{"a"}, nil)
	tr.SecretPatternHits = map[string]int{"env_file": 1}
	sc := AnalyzeTurns([]telemetry.TurnRecord{tr})
	if sc.SecretExposureTurns != 1 {
		t.Fatalf("secret turns: %d", sc.SecretExposureTurns)
	}
	// One turn is below the A7 sample floor -> INSUFFICIENT DATA; secrets are
	// reported as risk, never used to force GO/HOLD.
	if sc.GoNoGo != "INSUFFICIENT DATA" {
		t.Fatalf("secrets forced verdict: %s", sc.GoNoGo)
	}
}

func TestAnalyzeFileRepricesLegacyKnownModels(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.jsonl")
	tr := telemetry.TurnRecord{Model: "claude-sonnet-5", InputTokens: 1_000_000, CostUSD: 18.0}
	b, err := json.Marshal(tr)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	sc, err := AnalyzeFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if sc.TotalSpendUSD != 2.0 || len(sc.UnknownModels) != 0 {
		t.Fatalf("legacy Sonnet 5 was not repriced: %+v", sc)
	}
}

func TestAnalyzeFileSkipsMalformedLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "validation.jsonl")
	good, err := json.Marshal(mkTurn("s", time.Now().UTC(), 0.5, false, nil, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	body := string(good) + "\nnot json\n\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	sc, err := AnalyzeFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if sc.TotalTurns != 1 || sc.SkippedLines != 1 {
		t.Fatalf("turn/skip: %d/%d", sc.TotalTurns, sc.SkippedLines)
	}
}

func TestImportClaudeLogs(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session-xyz.jsonl")
	lines := []string{
		`{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s1","message":{"model":"claude-sonnet-4","usage":{"input_tokens":1000,"output_tokens":100,"cache_read_input_tokens":200,"cache_creation_input_tokens":50},"content":[{"type":"tool_use","name":"Bash","input":{"command":"ls","path":"./cmd"}}]}}`,
		`{"type":"user","message":{"role":"user","content":"hi"}}`,
		`{"type":"assistant","sessionId":"s1","message":{"model":"claude-sonnet-4","usage":{},"content":[]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ImportClaudeLogs(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("records: %d", len(got))
	}
	r := got[0]
	if r.SessionID != "s1" || r.Model != "claude-sonnet-4" || !r.Timestamp.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("meta: %+v", r)
	}
	if r.InputTokens != 1000 || r.CacheReadTokens != 200 || r.CacheWriteTokens != 50 || r.OutputTokens != 100 {
		t.Fatalf("usage: %+v", r)
	}
	if len(r.ToolNamesInvoked) != 1 || r.ToolNamesInvoked[0] != "Bash" || !strings.HasPrefix(r.ToolTargetPaths[0], "sha256:") {
		t.Fatalf("tools: %+v", r)
	}
	if r.IsReadOnly {
		t.Fatal("Bash must not be read-only")
	}
	if math.Abs(r.CostUSD-config.CostUSD("claude-sonnet-4", 1000, 200, 50, 100)) > 1e-12 {
		t.Fatalf("cost: %v", r.CostUSD)
	}
}

func TestImportClaudeLogsScansAndRedactsImportedContent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "privacy-session.jsonl")
	secret := "ghp_abcdefghijklmnopqrstuvwxyz123456"
	privatePath := "/Users/alice/private/credentials.txt"
	lines := []string{
		`{"type":"user","sessionId":"private-session","message":{"content":[{"type":"text","text":"please use ` + secret + `"}]}}`,
		`{"type":"user","sessionId":"private-session","message":{"content":[{"type":"tool_result","is_error":true,"content":"failed for ` + secret + ` at ` + privatePath + `"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"private-session","message":{"model":"claude-sonnet-4","usage":{"input_tokens":20,"output_tokens":5},"content":[]}}`,
		`{"type":"user","sessionId":"private-session","message":{"content":[{"type":"text","text":"repeated ` + secret + `"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:01:00Z","sessionId":"private-session","message":{"model":"claude-sonnet-4","usage":{"input_tokens":25,"output_tokens":5},"content":[]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, skipped, err := ImportClaudeLogsWithOptions([]string{path}, time.Time{}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(turns) != 2 {
		t.Fatalf("skipped=%d turns=%d", skipped, len(turns))
	}
	if turns[0].SecretPatternHits["github_token"] != 1 || len(turns[1].SecretPatternHits) != 0 {
		t.Fatalf("first-seen per-session attribution failed: %+v", turns)
	}
	if len(turns[0].ErrorSignatures) != 1 || len(turns[0].ErrorSignatureHashes) != 1 {
		t.Fatalf("error not recorded with stable hash: %+v", turns[0])
	}
	joined, _ := json.Marshal(turns)
	if strings.Contains(string(joined), secret) || strings.Contains(string(joined), privatePath) {
		t.Fatalf("import retained private content: %s", joined)
	}
	card := AnalyzeTurns(turns)
	if card.SecretExposureTurns != 1 {
		t.Fatalf("exposure turns: %d", card.SecretExposureTurns)
	}
}

func TestImportClaudeLogsMergesStreamedAssistantBlocksByMessageID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "streamed-blocks.jsonl")
	lines := []string{
		`{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"id":"m1","model":"claude-sonnet-4","usage":{"input_tokens":100,"output_tokens":10},"content":[{"type":"thinking","thinking":"plan"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:00:01Z","sessionId":"s","message":{"id":"m1","model":"claude-sonnet-4","usage":{"input_tokens":100,"output_tokens":10},"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/Users/alice/private/secret.txt"}}]}}`,
		`{"type":"user","timestamp":"2026-12-01T10:00:02Z","sessionId":"s","message":{"content":[{"type":"tool_result","is_error":true,"content":"Error: build failed"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:00:03Z","sessionId":"s","message":{"id":"m2","model":"claude-sonnet-4","usage":{"input_tokens":120,"output_tokens":12},"content":[{"type":"text","text":"recovered"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, skipped, err := ImportClaudeLogsWithOptions([]string{path}, time.Time{}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(turns) != 2 {
		t.Fatalf("skipped=%d turns=%d", skipped, len(turns))
	}
	if len(turns[0].ToolNamesInvoked) != 1 || turns[0].ToolNamesInvoked[0] != "Read" {
		t.Fatalf("streamed tool_use block was lost: %+v", turns[0].ToolNamesInvoked)
	}
	if len(turns[0].ToolTargetPaths) != 1 || !strings.HasPrefix(turns[0].ToolTargetPaths[0], "sha256:") {
		t.Fatalf("tool path not hashed: %+v", turns[0].ToolTargetPaths)
	}
	if len(turns[0].ErrorSignatures) != 0 || len(turns[1].ErrorSignatures) != 1 {
		t.Fatalf("pending errors attributed to wrong turn: first=%v second=%v", turns[0].ErrorSignatures, turns[1].ErrorSignatures)
	}
}

func TestAnalyzeClaudeLogsScopesSubagentSessionsAndAllowsDirectoryImport(t *testing.T) {
	dir := t.TempDir()
	sessionID := "shared-session"
	main := filepath.Join(dir, sessionID+".jsonl")
	subDir := filepath.Join(dir, sessionID, "subagents")
	if err := os.MkdirAll(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(subDir, "agent-child1.jsonl")
	mainLines := []string{
		`{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"shared-session","message":{"id":"m1","model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":1},"content":[{"type":"text","text":"parent early"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:05:00Z","sessionId":"shared-session","message":{"id":"m2","model":"claude-sonnet-4","usage":{"input_tokens":12,"output_tokens":1},"content":[{"type":"text","text":"parent late"}]}}`,
	}
	subLines := []string{
		`{"type":"assistant","timestamp":"2026-12-01T10:02:00Z","sessionId":"shared-session","agentId":"child1","message":{"id":"s1","model":"claude-sonnet-4","usage":{"input_tokens":11,"output_tokens":1},"content":[{"type":"text","text":"child turn"}]}}`,
	}
	if err := os.WriteFile(main, []byte(strings.Join(mainLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sub, []byte(strings.Join(subLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	card, err := AnalyzeClaudeLogs([]string{dir}, time.Time{}, time.Time{}, "", 20)
	if err != nil {
		t.Fatal(err)
	}
	if card.TotalTurns != 3 || card.TotalSessions != 2 {
		t.Fatalf("turns=%d sessions=%d", card.TotalTurns, card.TotalSessions)
	}
	turns, _, err := ImportClaudeLogsWithOptions([]string{sub}, time.Time{}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0].SessionID != "shared-session:agent:child1" {
		t.Fatalf("subagent session id: %+v", turns)
	}
}

func TestImportClaudeLogsCountsRepeatedErrorOccurrences(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "repeat-errors.jsonl")
	lines := []string{
		`{"type":"user","sessionId":"s","message":{"content":[{"type":"tool_result","is_error":true,"content":"Error: build failed"}]}}`,
		`{"type":"user","sessionId":"s","message":{"content":[{"type":"tool_result","is_error":true,"content":"Error: build failed"}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":1},"content":[]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, _, err := ImportClaudeLogsWithOptions([]string{path}, time.Time{}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || len(turns[0].ErrorSignatures) != 1 {
		t.Fatalf("expected one deduped signature: %+v", turns)
	}
	if turns[0].ErrorSignatureOccurrences[turns[0].ErrorSignatures[0]] != 2 {
		t.Fatalf("expected two occurrences: %+v", turns[0].ErrorSignatureOccurrences)
	}
}

func TestImportClaudeLogsSkipsMalformedOversizeAndTruncatedLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	good := `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":1},"content":[]}}`
	body := "bad json\n" + strings.Repeat("x", maxClaudeLineBytes+1) + "\n" + good + "\n{"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, skipped, err := ImportClaudeLogsWithOptions([]string{path}, time.Time{}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || skipped != 3 {
		t.Fatalf("turns=%d skipped=%d", len(turns), skipped)
	}
}

func TestAnalyzeClaudeLogsMatchesSliceAnalysis(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.jsonl")
	lines := []string{
		`{"type":"user","sessionId":"s","message":{"content":"ghp_abcdefghijklmnopqrstuvwxyz123456"}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"model":"claude-opus-4","usage":{"input_tokens":100,"output_tokens":20},"content":[{"type":"tool_use","name":"Bash","input":{"path":"./src"}}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:01:00Z","sessionId":"s","message":{"model":"claude-opus-4","usage":{"input_tokens":110,"output_tokens":21},"content":[{"type":"tool_use","name":"Bash","input":{"path":"./src"}}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:02:00Z","sessionId":"s","message":{"model":"claude-opus-4","usage":{"input_tokens":120,"output_tokens":22},"content":[{"type":"tool_use","name":"Bash","input":{"path":"./src"}}]}}`,
		`{"type":"assistant","timestamp":"2026-12-01T10:03:00Z","sessionId":"s","message":{"model":"claude-haiku-4","usage":{"input_tokens":130,"output_tokens":23},"content":[{"type":"tool_use","name":"Read","input":{"path":"./README.md"}}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, skipped, err := ImportClaudeLogsWithOptions([]string{path}, time.Time{}, time.Time{}, "")
	if err != nil {
		t.Fatal(err)
	}
	want := AnalyzeTurns(turns)
	want.SkippedLines = skipped
	want.ApplyThreshold(45)
	got, err := AnalyzeClaudeLogs([]string{path}, time.Time{}, time.Time{}, "", 45)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("streamed scorecard differs\n got: %s\nwant: %s", gotJSON, wantJSON)
	}
}

func TestStreamingLoopAnalysisMatchesBatch(t *testing.T) {
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	cases := map[string][]telemetry.TurnRecord{
		"tool-only confirmation excludes retroactive routing": func() []telemetry.TurnRecord {
			var turns []telemetry.TurnRecord
			for i := 0; i < 4; i++ {
				tr := mkTurn("s", base.Add(time.Duration(i)*time.Second), 0.30, true, []string{"Read"}, []string{"a"}, nil)
				tr.Model = "claude-opus-4"
				tr.InputTokens = 100_000
				turns = append(turns, tr)
			}
			return turns
		}(),
		"three repeated errors confirm": func() []telemetry.TurnRecord {
			var turns []telemetry.TurnRecord
			for i := 0; i < 3; i++ {
				tr := mkTurn("s", base.Add(time.Duration(i)*time.Second), 0.25, false, nil, nil, []string{"same error"})
				turns = append(turns, tr)
			}
			return turns
		}(),
		"runs and blank sessions stay isolated": {
			mkTurn("", base, 0.1, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s1", base.Add(time.Second), 0.2, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s2", base.Add(2*time.Second), 0.3, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s1", base.Add(3*time.Second), 0.4, false, []string{"Bash"}, []string{"a"}, nil),
		},
		"confirmed runs in separate sessions": {
			mkTurn("s1", base, 0.1, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s1", base.Add(time.Second), 0.2, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s1", base.Add(2*time.Second), 0.3, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s1", base.Add(3*time.Second), 0.4, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s2", base.Add(4*time.Second), 0.5, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s2", base.Add(5*time.Second), 0.6, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s2", base.Add(6*time.Second), 0.7, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s2", base.Add(7*time.Second), 0.8, false, []string{"Bash"}, []string{"a"}, nil),
		},
		"confirmed runs reset after a break": {
			mkTurn("s", base, 0.1, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s", base.Add(time.Second), 0.2, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s", base.Add(2*time.Second), 0.3, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s", base.Add(3*time.Second), 0.4, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s", base.Add(4*time.Second), 0.5, false, []string{"Edit"}, []string{"b"}, nil),
			mkTurn("s", base.Add(5*time.Second), 0.6, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s", base.Add(6*time.Second), 0.7, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s", base.Add(7*time.Second), 0.8, false, []string{"Bash"}, []string{"a"}, nil),
			mkTurn("s", base.Add(8*time.Second), 0.9, false, []string{"Bash"}, []string{"a"}, nil),
		},
	}

	for name, turns := range cases {
		t.Run(name, func(t *testing.T) {
			batch := AnalyzeTurns(turns)
			stream := newStreamingScorecard()
			for _, tr := range turns {
				if err := stream.add(tr); err != nil {
					t.Fatal(err)
				}
			}
			got := stream.finish(0, 20)
			want := *batch
			want.ApplyThreshold(20)
			gotJSON, _ := json.Marshal(got)
			wantJSON, _ := json.Marshal(&want)
			if string(gotJSON) != string(wantJSON) {
				t.Fatalf("streamed scorecard differs\n got: %s\nwant: %s", gotJSON, wantJSON)
			}
			if name == "confirmed runs in separate sessions" && (got.LoopSequences != 1 || got.LoopWasteUSD != 3.0) {
				t.Fatalf("same unique signal should count once and charge each run's repeats: %+v", got)
			}
		})
	}
}

func TestStreamingScorecardEnforcesSessionLimit(t *testing.T) {
	a := newStreamingScorecard()
	for i := 0; i < maxImportSessions; i++ {
		if err := a.add(mkTurn(strconv.Itoa(i), time.Time{}, 0, false, nil, nil, nil)); err != nil {
			t.Fatalf("session %d: %v", i, err)
		}
	}
	if err := a.add(mkTurn("over-limit", time.Time{}, 0, false, nil, nil, nil)); err == nil || !strings.Contains(err.Error(), "bounded limit") {
		t.Fatalf("expected bounded session error, got %v", err)
	}
}

func TestStreamingScorecardBoundsErrorSignals(t *testing.T) {
	a := newStreamingScorecard()
	a.errorSignalCount = maxImportLoopSignals
	turn := mkTurn("s", time.Time{}, 0, false, nil, nil, []string{"error"})
	if err := a.add(turn); err == nil || !strings.Contains(err.Error(), "bounded limit") {
		t.Fatalf("expected bounded error-signal error, got %v", err)
	}
}

func TestAddImportSecretFingerprintsBoundsAndNeverStoresValue(t *testing.T) {
	secret := "ghp_abcdefghijklmnopqrstuvwxyz123456"
	seen := map[string]bool{}
	pending := map[string]map[string]int{}
	count := maxImportSecretFingerprints
	err := addImportSecretFingerprints(secret, "s", seen, pending, &count)
	if err == nil || !strings.Contains(err.Error(), "bounded limit") {
		t.Fatalf("expected bounded fingerprint error, got %v", err)
	}
	for key := range seen {
		if strings.Contains(key, secret) {
			t.Fatalf("secret retained as fingerprint key: %s", key)
		}
	}
}

func TestImportClaudeLogsRejectsSymlinkAndOversizedContent(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.jsonl")
	line := `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"model":"claude-sonnet-4","usage":{"input_tokens":1,"output_tokens":1},"content":[{"type":"text","text":"` + strings.Repeat("x", maxClaudeTextBytes+1) + `"}]}}`
	if err := os.WriteFile(target, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "linked.jsonl")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ImportClaudeLogsWithOptions([]string{filepath.Join(dir, "linked.jsonl")}, time.Time{}, time.Time{}, ""); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink refusal, got %v", err)
	}
	if _, _, err := ImportClaudeLogsWithOptions([]string{target}, time.Time{}, time.Time{}, ""); err == nil || !strings.Contains(err.Error(), "bounded limit") {
		t.Fatalf("expected content-size limit, got %v", err)
	}

	toolPath := filepath.Join(dir, "tool-input.jsonl")
	toolLine := `{"type":"assistant","timestamp":"2026-12-01T10:00:00Z","sessionId":"s","message":{"model":"claude-sonnet-4","usage":{"input_tokens":1,"output_tokens":1},"content":[{"type":"tool_use","name":"Read","input":{"path":"` + strings.Repeat("x", maxImportToolInputBytes) + `"}}]}}`
	if err := os.WriteFile(toolPath, []byte(toolLine+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ImportClaudeLogsWithOptions([]string{toolPath}, time.Time{}, time.Time{}, ""); err == nil || !strings.Contains(err.Error(), "tool input") {
		t.Fatalf("expected tool-input limit, got %v", err)
	}
}

func TestStreamingScorecardRejectsOutOfOrderSession(t *testing.T) {
	a := newStreamingScorecard()
	first := mkTurn("s", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 0, false, nil, nil, nil)
	second := mkTurn("s", first.Timestamp.Add(-time.Second), 0, false, nil, nil, nil)
	if err := a.add(first); err != nil {
		t.Fatal(err)
	}
	if err := a.add(second); err == nil || !strings.Contains(err.Error(), "not chronological") {
		t.Fatalf("expected ordering error, got %v", err)
	}
}

func TestDiscoverClaudeLogs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := filepath.Join(os.Getenv("HOME"), ".claude", "projects", "p")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	paths, searched, err := DiscoverClaudeLogs()
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != path || len(searched) != 1 {
		t.Fatalf("paths=%v searched=%v", paths, searched)
	}
}

func TestImportClaudeLogsFallsBackToFilename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "fallback-session.jsonl")
	line := `{"type":"assistant","message":{"model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":1},"content":[]}}`
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ImportClaudeLogs(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].SessionID != "fallback-session" {
		t.Fatalf("fallback: %+v", got)
	}
}
