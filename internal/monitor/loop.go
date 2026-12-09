package monitor

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// The Phase 1 monitor observes two of the three guard signals. The third
// (edit-distance novelty) needs file contents and arrives with the Phase 2
// guard, so these are the roadmap weights renormalized over the observed pair.
const (
	cycleWeight = 0.35
	errorWeight = 0.25
)

// maxFindingsPerSession bounds the navigable event list held per session.
// Findings are kept newest-last; the inspector shows the newest first.
const maxFindingsPerSession = 32

// LoopDetail splits a session's repeat risk into its observable components,
// so the inspector can say which signal fired instead of only that one did.
type LoopDetail struct {
	// Cycle is the strongest repeated tool+target run, normalized to 0..1.
	Cycle float64
	// Error is the strongest repeated error-signature run, 0..1.
	Error float64
	// Score is the weighted composite of the observed signals, 0..1.
	Score float64
	// CycleRun and ErrorRun are the raw turn counts behind the scores.
	CycleRun int
	ErrorRun int
	// CycleKey and ErrorKey name the repeated signal, when one fired.
	CycleKey string
	ErrorKey string
}

// FindingKind labels one navigable capture event.
type FindingKind string

const (
	// FindingSecurity is a turn whose text matched a credential pattern.
	FindingSecurity FindingKind = "SECURITY"
	// FindingError is a tool result that reported a failure.
	FindingError FindingKind = "ERROR"
)

// Finding is one security or error event captured on a session. Only pattern
// names, counts, and already-sanitized signatures are held; raw values never
// reach the monitor.
type Finding struct {
	Kind FindingKind
	At   time.Time
	Text string
}

// repeatScore maps a consecutive repeat count to a 0..1 sub-score: one turn
// is not a repeat, two is half the way to the three-turn loop threshold.
func repeatScore(run int) float64 {
	switch {
	case run <= 1:
		return 0
	case run == 2:
		return 0.5
	}
	return 1
}

// loopScore combines the observed sub-scores. The weights sum to less than a
// full composite because the edit-distance signal is not measurable yet.
func loopScore(d LoopDetail) float64 {
	return (cycleWeight*d.Cycle + errorWeight*d.Error) / (cycleWeight + errorWeight)
}

// addFinding appends one event and keeps the list bounded.
func (g *Session) addFinding(f Finding) {
	g.Findings = append(g.Findings, f)
	if len(g.Findings) > maxFindingsPerSession {
		g.Findings = append([]Finding(nil), g.Findings[len(g.Findings)-maxFindingsPerSession:]...)
	}
}

// secretText summarizes a turn's secret hits as pattern names and a count.
// The raw matched text is never recorded, so this is all that can be shown.
func secretText(hits map[string]int) string {
	names := make([]string, 0, len(hits))
	total := 0
	for name, count := range hits {
		if count <= 0 {
			continue
		}
		names = append(names, name)
		total += count
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	text := strings.Join(names, ", ")
	if total > 1 {
		text += " ×" + strconv.Itoa(total)
	}
	return text
}

// cycleLabel renders a repeated tool signal for display.
func cycleLabel(key string) string {
	return strings.TrimSpace(strings.ReplaceAll(key, "\x00", " "))
}

// Summary is the one-line sub-score readout: composite plus the two signals
// the monitor can score.
func (d LoopDetail) Summary() string {
	return "L " + percent(d.Score) + "  cycle " + percent(d.Cycle) + "  err " + percent(d.Error)
}

// Details names the signals that actually repeated, for the inspector.
func (d LoopDetail) Details() []string {
	var out []string
	if d.CycleRun >= 2 {
		out = append(out, "cycle "+percent(d.Cycle)+" "+cycleLabel(d.CycleKey)+" ×"+strconv.Itoa(d.CycleRun))
	}
	if d.ErrorRun >= 2 {
		out = append(out, "err   "+percent(d.Error)+" "+d.ErrorKey)
	}
	return out
}

func percent(v float64) string {
	if v <= 0 {
		return "0%"
	}
	return strconv.Itoa(int(v*100+0.5)) + "%"
}

// observe records one more turn in a signal's run. The tool and error signal
// classes are tracked separately because they carry different weights.
func (d *LoopDetail) observe(key string, run int) {
	switch {
	case strings.HasPrefix(key, "err:"):
		if run > d.ErrorRun {
			d.ErrorRun = run
			d.ErrorKey = sanitizeTerminal(strings.TrimPrefix(key, "err:"))
		}
	case strings.HasPrefix(key, "tool:"):
		if run > d.CycleRun {
			d.CycleRun = run
			d.CycleKey = strings.TrimPrefix(key, "tool:")
		}
	}
}

// newestFindings returns up to n findings, newest first.
func newestFindings(all []Finding, n int) []Finding {
	if n <= 0 || len(all) == 0 {
		return nil
	}
	if n > len(all) {
		n = len(all)
	}
	out := make([]Finding, 0, n)
	for i := len(all) - 1; i >= 0 && len(out) < n; i-- {
		out = append(out, all[i])
	}
	return out
}

// findingCode is the ANSI color hint for a finding kind.
func findingCode(kind FindingKind) string {
	if kind == FindingSecurity {
		return "33;1"
	}
	return "31;1"
}
