package validate

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/telemetry"
)

const (
	maxImportSessions           = 10000
	maxImportFiles              = 10000
	maxImportWalkEntries        = 100000
	maxImportPathBytes          = 4096
	maxImportFileBytes          = 512 << 20
	maxImportTotalBytes         = 1 << 30
	maxImportLines              = 10000000
	maxImportLoopSignals        = 100000
	maxImportSequenceKeys       = 100000
	maxImportSecretFingerprints = 100000
	maxImportMessageKeys        = 100000
	maxPendingErrorSignatures   = 1000
	maxImportUnknownModels      = 10000
	maxImportToolInputBytes     = 64 << 10
	maxImportSessionIDBytes     = 1024
	maxImportModelBytes         = 256
	maxImportToolNameBytes      = 256
	maxImportMessageIDBytes     = 1024
	maxImportToolsPerTurn       = 1024
)

type importSessionState struct {
	lastTimestamp time.Time
	activeSignals map[string]bool
	loops         *loopSessionState
}

type streamingScorecard struct {
	card             *Scorecard
	unknown          map[string]bool
	sessions         map[string]*importSessionState
	sequence         map[string]bool
	signalKeys       int
	errorSignalCount int
	first, last      time.Time
}

func newStreamingScorecard() *streamingScorecard {
	return &streamingScorecard{
		card:     &Scorecard{SchemaVersion: 1, ThresholdPct: 20},
		unknown:  map[string]bool{},
		sessions: map[string]*importSessionState{},
		sequence: map[string]bool{},
	}
}

func (a *streamingScorecard) finalizeTurn(turn *loopTurnSummary) {
	if turn.wasted {
		a.card.LoopWasteUSD += turn.costUSD
		return
	}
	if turn.routingEligible {
		a.card.ReadOnlyOnFrontier++
		a.card.SmartRoutingSaveUSD += turn.routingSaveUSD
	}
}

func (a *streamingScorecard) add(t telemetry.TurnRecord) error {
	errorCount := len(t.ErrorSignatureHashes)
	if errorCount == 0 {
		errorCount = len(t.ErrorSignatures)
	}
	if errorCount > maxImportLoopSignals-a.errorSignalCount {
		return fmt.Errorf("import exceeds the bounded limit of %d error signatures analyzed; narrow the import with --path, --since, or --project", maxImportLoopSignals)
	}

	sid := strings.TrimSpace(t.SessionID)
	var state *importSessionState
	if sid != "" {
		state = a.sessions[sid]
		if state == nil {
			if len(a.sessions) >= maxImportSessions {
				return fmt.Errorf("import exceeds the bounded limit of %d sessions; narrow the import with --path, --since, or --project", maxImportSessions)
			}
			state = &importSessionState{activeSignals: map[string]bool{}, loops: newLoopSessionState()}
			a.sessions[sid] = state
		}
		if !t.Timestamp.IsZero() && !state.lastTimestamp.IsZero() && t.Timestamp.Before(state.lastTimestamp) {
			return fmt.Errorf("transcript turns for session %q are not chronological; import one session file at a time or narrow the import with --path", sid)
		}
		if t.Timestamp.After(state.lastTimestamp) {
			state.lastTimestamp = t.Timestamp
		}
	}
	if !t.Timestamp.IsZero() {
		if a.first.IsZero() || t.Timestamp.Before(a.first) {
			a.first = t.Timestamp
		}
		if t.Timestamp.After(a.last) {
			a.last = t.Timestamp
		}
	}
	a.errorSignalCount += errorCount

	a.card.TotalTurns++
	a.card.TotalSpendUSD += t.CostUSD
	a.card.InputTokens += t.InputTokens
	a.card.CacheReadTokens += t.CacheReadTokens
	a.card.CacheWriteTokens += t.CacheWriteTokens
	a.card.OutputTokens += t.OutputTokens
	if secretCount(t.SecretPatternHits) > 0 {
		a.card.SecretExposureTurns++
	}
	if t.CostSource == "upstream" {
		a.card.UpstreamCostTurns++
	}
	if _, ok := config.LookupPricing(t.Model); !ok && strings.TrimSpace(t.Model) != "" {
		if t.CostSource != "upstream" || t.CostUSD <= 0 {
			if !a.unknown[t.Model] && len(a.unknown) >= maxImportUnknownModels {
				return fmt.Errorf("import exceeds the bounded limit of %d unknown model names; narrow the import with --path, --since, or --project", maxImportUnknownModels)
			}
			a.unknown[t.Model] = true
		}
	}

	routeEligible := t.IsReadOnly && telemetry.IsFrontierModel(t.Model)
	var routeSaveUSD float64
	if routeEligible {
		// Provider-matched counterfactual (A8): OpenAI turns price against the
		// mini class, Anthropic against haiku.
		var cheap string
		switch {
		case strings.HasPrefix(strings.ToLower(t.Model), "gpt-"), strings.HasPrefix(strings.ToLower(t.Model), "o"):
			cheap = "gpt-4o-mini"
		default:
			cheap = "claude-haiku-4"
		}
		alt := config.CostUSD(cheap, t.InputTokens, t.CacheReadTokens, t.CacheWriteTokens, t.OutputTokens)
		if delta := t.CostUSD - alt; delta > 0 {
			routeSaveUSD = delta
		}
	}

	if state == nil {
		if routeEligible {
			a.card.ReadOnlyOnFrontier++
			a.card.SmartRoutingSaveUSD += routeSaveUSD
		}
		return nil
	}

	current := signalKeys(t)
	for key := range state.activeSignals {
		if !current[key] {
			delete(state.activeSignals, key)
			a.signalKeys--
		}
	}
	for key := range current {
		if !state.activeSignals[key] {
			if a.signalKeys >= maxImportLoopSignals {
				return fmt.Errorf("import exceeds the bounded limit of %d active loop signals; narrow the import with --path, --since, or --project", maxImportLoopSignals)
			}
			a.signalKeys++
			state.activeSignals[key] = true
		}
	}

	_, finalized, sequences := state.loops.add(a.card.TotalTurns-1, t, routeEligible, routeSaveUSD)
	for _, key := range sequences {
		if !a.sequence[key] {
			if len(a.sequence) >= maxImportSequenceKeys {
				return fmt.Errorf("import exceeds the bounded limit of %d loop sequence keys; narrow the import with --path, --since, or --project", maxImportSequenceKeys)
			}
			a.sequence[key] = true
		}
	}
	for _, turn := range finalized {
		a.finalizeTurn(turn)
	}
	return nil
}

func (a *streamingScorecard) finish(skipped int, threshold float64) *Scorecard {
	for _, session := range a.sessions {
		for _, turn := range session.loops.flush() {
			a.finalizeTurn(turn)
		}
	}
	for model := range a.unknown {
		a.card.UnknownModels = append(a.card.UnknownModels, model)
	}
	sort.Strings(a.card.UnknownModels)
	a.card.LoopSequences = len(a.sequence)
	a.card.SkippedLines = skipped
	a.card.TotalSessions = len(a.sessions)
	if !a.first.IsZero() {
		a.card.FirstTurn = a.first.UTC().Format(time.RFC3339)
	}
	if !a.last.IsZero() {
		a.card.LastTurn = a.last.UTC().Format(time.RFC3339)
	}
	if a.card.TotalTurns == 0 {
		a.card.ApplyThreshold(threshold)
		return a.card
	}
	a.card.PreventableUSD = a.card.LoopWasteUSD + a.card.SmartRoutingSaveUSD
	preventableForPct := a.card.PreventableUSD
	if preventableForPct > a.card.TotalSpendUSD {
		preventableForPct = a.card.TotalSpendUSD
	}
	if a.card.TotalSpendUSD > 0 {
		a.card.PreventablePct = round2(preventableForPct / a.card.TotalSpendUSD * 100)
	}
	a.card.ApplyThreshold(threshold)
	return a.card
}

// AnalyzeClaudeLogs parses transcripts directly into a bounded scorecard
// analyzer. Unlike ImportClaudeLogsWithOptions, it never builds a slice of all
// imported turns. Deduplication/index state has explicit ceilings and returns
// an error rather than silently truncating results.
func AnalyzeClaudeLogs(paths []string, since, until time.Time, project string, threshold float64) (*Scorecard, error) {
	analyzer := newStreamingScorecard()
	skipped, err := importClaudeLogsTo(paths, since, until, project, analyzer.add)
	if err != nil {
		return nil, err
	}
	return analyzer.finish(skipped, threshold), nil
}
