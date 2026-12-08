package proxy

import (
	"math"
	"testing"
	"time"
)

func TestToRecordCapturesRoutingOutcome(t *testing.T) {
	meta := &turnMeta{provider: "anthropic", model: "claude-haiku-4", sessionID: "s"}
	rec := meta.toRecord(tokenUsage{input: 1_000_000}, 200, time.Second)
	if rec.BaselineModel != "claude-sonnet-4" {
		t.Fatalf("baseline = %q", rec.BaselineModel)
	}
	if math.Abs(rec.CostUSD-0.80) > 1e-9 {
		t.Fatalf("cost = %v", rec.CostUSD)
	}
	if math.Abs(rec.SavedUSD-2.20) > 1e-9 {
		t.Fatalf("saved = %v", rec.SavedUSD)
	}
}

func TestToRecordLeavesFrontierTurnUnrouted(t *testing.T) {
	meta := &turnMeta{provider: "anthropic", model: "claude-sonnet-4", sessionID: "s"}
	rec := meta.toRecord(tokenUsage{input: 1_000}, 200, time.Second)
	if rec.BaselineModel != "" || rec.SavedUSD != 0 {
		t.Fatalf("frontier turn must not claim savings: baseline=%q saved=%v", rec.BaselineModel, rec.SavedUSD)
	}
}
