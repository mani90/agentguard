package monitor

import (
	"math"
	"testing"
	"time"

	"github.com/mani90/agentguard/internal/telemetry"
)

func TestLoopDetailScoresRepeatedSignals(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	for i := 0; i < 3; i++ {
		state.Add(telemetry.TurnRecord{
			Timestamp:        now.Add(time.Duration(i) * time.Second),
			SessionID:        "loop",
			Model:            "model-a",
			CostUSD:          0.1,
			ToolNamesInvoked: []string{"Read"},
			ToolTargetPaths:  []string{"main.go"},
			ErrorSignatures:  []string{"same failure"},
		})
	}
	got := state.Snapshot(now)
	detail := got.Sessions[0].Loop
	if !got.Sessions[0].LoopRisk {
		t.Fatal("expected loop risk from repeated tool and error signals")
	}
	if detail.CycleRun != 3 || detail.ErrorRun != 3 {
		t.Fatalf("runs = cycle %d err %d, want 3 and 3", detail.CycleRun, detail.ErrorRun)
	}
	if detail.Cycle != 1 || detail.Error != 1 || math.Abs(detail.Score-1) > 1e-9 {
		t.Fatalf("scores = cycle %v err %v total %v, want 1/1/1", detail.Cycle, detail.Error, detail.Score)
	}
	if detail.CycleKey != "Read\x00main.go" {
		t.Fatalf("cycle key = %q", detail.CycleKey)
	}
}

func TestLoopDetailHalfScoreForTwoTurnRun(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	for i := 0; i < 2; i++ {
		state.Add(telemetry.TurnRecord{
			Timestamp:        now.Add(time.Duration(i) * time.Second),
			SessionID:        "pair",
			ToolNamesInvoked: []string{"Grep"},
			ToolTargetPaths:  []string{"src"},
		})
	}
	detail := state.Snapshot(now).Sessions[0].Loop
	if detail.CycleRun != 2 || detail.Cycle != 0.5 {
		t.Fatalf("cycle run = %d score = %v, want 2 and 0.5", detail.CycleRun, detail.Cycle)
	}
	if detail.CycleRun == 3 || state.Snapshot(now).Sessions[0].LoopRisk {
		t.Fatalf("two turns should not be a loop risk: %+v", detail)
	}
}

func TestSnapshotRecordsNavigableFindings(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	state.Add(telemetry.TurnRecord{
		Timestamp:         now.Add(-3 * time.Second),
		SessionID:         "events",
		SecretPatternHits: map[string]int{"env_file": 2, "b": 1},
	})
	state.Add(telemetry.TurnRecord{
		Timestamp:       now.Add(-2 * time.Second),
		SessionID:       "events",
		ErrorSignatures: []string{"compile failed"},
	})
	state.Add(telemetry.TurnRecord{
		Timestamp:       now.Add(-time.Second),
		SessionID:       "events",
		ErrorSignatures: []string{"compile\n failed\x1b[31m"},
	})
	findings := state.Snapshot(now).Sessions[0].Findings
	if len(findings) != 3 {
		t.Fatalf("findings = %d, want 3", len(findings))
	}
	if findings[0].Kind != FindingSecurity || findings[0].Text != "b, env_file ×3" {
		t.Fatalf("security finding = %+v", findings[0])
	}
	if findings[1].Kind != FindingError || findings[1].Text != "compile failed" {
		t.Fatalf("first error finding = %+v", findings[1])
	}
	if findings[2].Text != "compile failed[31m" {
		t.Fatalf("error finding was not sanitized: %q", findings[2].Text)
	}
	if findings[0].At.IsZero() {
		t.Fatal("finding timestamp missing")
	}
}

func TestSessionFindingsAreBounded(t *testing.T) {
	now := time.Now().UTC()
	state := &State{}
	for i := 0; i < maxFindingsPerSession+5; i++ {
		state.Add(telemetry.TurnRecord{Timestamp: now.Add(time.Duration(i) * time.Second), SessionID: "many", ErrorSignatures: []string{"boom"}})
	}
	findings := state.Snapshot(now).Sessions[0].Findings
	if len(findings) != maxFindingsPerSession {
		t.Fatalf("findings = %d, want the %d newest", len(findings), maxFindingsPerSession)
	}
	if !findings[len(findings)-1].At.Equal(now.Add(time.Duration(maxFindingsPerSession+4) * time.Second)) {
		t.Fatal("the newest finding was dropped")
	}
}

func TestLoopSummaryAndDetailsText(t *testing.T) {
	detail := LoopDetail{Score: 0.79, Cycle: 1, Error: 0.5, CycleRun: 5, ErrorRun: 2, CycleKey: "Read\x00main.go", ErrorKey: "boom"}
	if got := detail.Summary(); got != "L 79%  cycle 100%  err 50%" {
		t.Fatalf("summary = %q", got)
	}
	details := detail.Details()
	if len(details) != 2 || details[0] != "cycle 100% Read main.go ×5" || details[1] != "err   50% boom" {
		t.Fatalf("details = %q", details)
	}
}
