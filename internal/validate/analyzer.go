package validate

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/epnmanikandan/agentguard/internal/config"
	"github.com/epnmanikandan/agentguard/internal/telemetry"
)

// Scorecard is the offline Phase 0 validation output.
type Scorecard struct {
	TotalTurns          int      `json:"total_turns"`
	TotalSpendUSD       float64  `json:"total_spend_usd"`
	InputTokens         int      `json:"input_tokens"`
	CacheReadTokens     int      `json:"cache_read_tokens"`
	CacheWriteTokens    int      `json:"cache_write_tokens"`
	OutputTokens        int      `json:"output_tokens"`
	LoopSequences       int      `json:"loop_sequences"`
	LoopWasteUSD        float64  `json:"loop_waste_usd"`
	ReadOnlyOnFrontier  int      `json:"read_only_on_frontier"`
	SmartRoutingSaveUSD float64  `json:"smart_routing_save_usd"`
	SecretExposureTurns int      `json:"secret_exposure_turns"`
	PreventablePct      float64  `json:"preventable_pct"`
	ThresholdPct        float64  `json:"threshold_pct"`
	GoNoGo              string   `json:"go_no_go"`
	SkippedLines        int      `json:"skipped_lines"`
	UpstreamCostTurns   int      `json:"upstream_cost_turns"`
	UnknownModels       []string `json:"unknown_models,omitempty"`
}

// AnalyzeFile reads a JSONL trace and produces a scorecard.
// Malformed lines are skipped and counted, never silently ignored.
func AnalyzeFile(path string) (*Scorecard, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	var turns []telemetry.TurnRecord
	skipped := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var tr telemetry.TurnRecord
		if err := json.Unmarshal([]byte(line), &tr); err != nil {
			skipped++
			continue
		}
		// Claude Sonnet 5 was added after the previous release, whose fallback
		// rate was stored in legacy rows. Reprice only this newly-known family;
		// preserve recorded costs for existing known models and custom rates.
		if tr.CostSource == "" && strings.HasPrefix(strings.ToLower(tr.Model), "claude-sonnet-5") {
			tr.CostUSD = config.CostUSD(tr.Model, tr.InputTokens, tr.CacheReadTokens, tr.CacheWriteTokens, tr.OutputTokens)
			tr.CostSource = "pricing_table"
		}
		turns = append(turns, tr)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	card := AnalyzeTurns(turns)
	card.SkippedLines = skipped
	return card, nil
}

// AnalyzeTurns computes the scorecard from in-memory turn records.
func AnalyzeTurns(turns []telemetry.TurnRecord) *Scorecard {
	sc := &Scorecard{TotalTurns: len(turns), ThresholdPct: 20}
	if len(turns) == 0 {
		sc.GoNoGo = "HOLD (no data)"
		return sc
	}

	unknown := map[string]bool{}
	for _, t := range turns {
		sc.TotalSpendUSD += t.CostUSD
		sc.InputTokens += t.InputTokens
		sc.CacheReadTokens += t.CacheReadTokens
		sc.CacheWriteTokens += t.CacheWriteTokens
		sc.OutputTokens += t.OutputTokens
		if secretCount(t.SecretPatternHits) > 0 {
			sc.SecretExposureTurns++
		}
		if t.CostSource == "upstream" {
			sc.UpstreamCostTurns++
		}
		if _, ok := config.LookupPricing(t.Model); !ok && strings.TrimSpace(t.Model) != "" {
			// A positive gateway-reported cost prices dynamic aliases for the
			// actual routed provider. Zero may mean either free or unpriced.
			if t.CostSource != "upstream" || t.CostUSD <= 0 {
				unknown[t.Model] = true
			}
		}
	}
	for m := range unknown {
		sc.UnknownModels = append(sc.UnknownModels, m)
	}
	sort.Strings(sc.UnknownModels)

	wasted, wasteUSD, sequences := analyzeLoops(turns)
	sc.LoopWasteUSD = wasteUSD
	sc.LoopSequences = sequences
	sc.ReadOnlyOnFrontier, sc.SmartRoutingSaveUSD = analyzeRouting(turns, wasted)

	preventable := sc.LoopWasteUSD + sc.SmartRoutingSaveUSD
	if preventable > sc.TotalSpendUSD {
		preventable = sc.TotalSpendUSD
	}
	if sc.TotalSpendUSD > 0 {
		sc.PreventablePct = round2(preventable / sc.TotalSpendUSD * 100)
	}
	sc.ApplyThreshold(sc.ThresholdPct)
	return sc
}

func secretCount(hits map[string]int) int {
	n := 0
	for _, v := range hits {
		n += v
	}
	return n
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

// analyzeLoops flags a turn when the same (tool,path) or error signature
// occurs in three consecutive turns of the same session. Each wasted turn
// is counted once, regardless of how many signals fire on it.
func analyzeLoops(turns []telemetry.TurnRecord) (wasted []bool, wasteUSD float64, sequences int) {
	wasted = make([]bool, len(turns))
	groups := map[string][]int{}
	for i, t := range turns {
		sid := strings.TrimSpace(t.SessionID)
		if sid == "" {
			continue
		}
		groups[sid] = append(groups[sid], i)
	}
	seqKeys := map[string]bool{}
	for _, idxs := range groups {
		sort.SliceStable(idxs, func(a, b int) bool {
			return turns[idxs[a]].Timestamp.Before(turns[idxs[b]].Timestamp)
		})
		run := map[string]int{}
		for _, i := range idxs {
			cur := signalKeys(turns[i])
			for k := range run {
				if !cur[k] {
					delete(run, k)
				}
			}
			for k := range cur {
				run[k]++
				if run[k] >= 3 {
					wasted[i] = true
					seqKeys[k] = true
				}
			}
		}
	}
	for i, t := range turns {
		if wasted[i] {
			wasteUSD += t.CostUSD
		}
	}
	return wasted, wasteUSD, len(seqKeys)
}

func signalKeys(t telemetry.TurnRecord) map[string]bool {
	keys := map[string]bool{}
	for i, name := range t.ToolNamesInvoked {
		path := ""
		if i < len(t.ToolTargetPaths) {
			path = t.ToolTargetPaths[i]
		}
		keys["tool:"+name+"\x00"+path] = true
	}
	for _, e := range t.ErrorSignatures {
		keys["err:"+e] = true
	}
	return keys
}

// analyzeRouting counts read-only frontier turns and the savings from
// routing them to the cheap tier. Wasted turns are excluded so the two
// components never overlap.
func analyzeRouting(turns []telemetry.TurnRecord, wasted []bool) (int, float64) {
	count := 0
	var save float64
	for i, t := range turns {
		if wasted[i] || !t.IsReadOnly || !telemetry.IsFrontierModel(t.Model) {
			continue
		}
		count++
		haiku := config.CostUSD("claude-haiku-4", t.InputTokens, t.CacheReadTokens, t.CacheWriteTokens, t.OutputTokens)
		if d := t.CostUSD - haiku; d > 0 {
			save += d
		}
	}
	return count, save
}

// ApplyThreshold recomputes the GO/HOLD verdict for a given threshold.
// Secret exposure is reported as risk, never used to force a GO.
func (s *Scorecard) ApplyThreshold(pct float64) {
	if pct <= 0 {
		pct = 20
	}
	s.ThresholdPct = pct
	s.GoNoGo = "HOLD"
	if s.PreventablePct >= pct || s.LoopSequences >= 3 {
		s.GoNoGo = "GO"
	}
}

// PrintScorecard renders a colorized human-readable scorecard.
func PrintScorecard(w io.Writer, s *Scorecard) {
	color := scorecardColorEnabled(w)
	cell := func(text string, width int, code string) string {
		return scorecardPaint(fmt.Sprintf("%-*s", width, text), code, color)
	}
	label := func(text string) string { return scorecardPaint(text, "2", color) }
	rule := func() {
		fmt.Fprintln(w, scorecardPaint(strings.Repeat("─", 88), "2", color))
	}
	section := func(text string) {
		fmt.Fprintln(w, scorecardPaint(text, "36;1", color))
	}
	row := func(l1, v1, c1, l2, v2, c2 string) {
		fmt.Fprintf(w, "  %s %s  %s %s\n",
			cell(l1, 18, "2"), cell(v1, 18, c1), cell(l2, 18, "2"), scorecardPaint(v2, c2, color))
	}

	fmt.Fprintf(w, "%s  %s\n", scorecardPaint("◆", "36;1", color),
		scorecardPaint("agentguard", "1", color)+scorecardPaint(" / report", "36;1", color)+scorecardPaint("  VALIDATION SCORECARD", "2", color))
	fmt.Fprintln(w, label("PHASE 0  ·  OFFLINE TRACE ANALYSIS"))
	rule()

	section("CAPTURE")
	row("TURNS", formatCount(s.TotalTurns), "37", "TOTAL SPEND", fmt.Sprintf("$%.4f", s.TotalSpendUSD), "32;1")
	fmt.Fprintf(w, "  %s input %s   cache read %s   cache write %s   output %s\n",
		cell("TOKENS", 18, "2"),
		scorecardPaint(formatCount(s.InputTokens), "37", color),
		scorecardPaint(formatCount(s.CacheReadTokens), "36", color),
		scorecardPaint(formatCount(s.CacheWriteTokens), "35", color),
		scorecardPaint(formatCount(s.OutputTokens), "37", color))
	rule()

	section("FINDINGS")
	loopCode := "37"
	if s.LoopSequences > 0 {
		loopCode = "33;1"
	}
	wasteCode := "32"
	if s.LoopWasteUSD > 0 {
		wasteCode = "33;1"
	}
	row("LOOP SEQUENCES", formatCount(s.LoopSequences), loopCode, "LOOP WASTE", fmt.Sprintf("$%.4f", s.LoopWasteUSD), wasteCode)
	row("FRONTIER READ", formatCount(s.ReadOnlyOnFrontier), "37", "ROUTING SAVE", fmt.Sprintf("$%.4f", s.SmartRoutingSaveUSD), "32")
	secretCode := "32"
	if s.SecretExposureTurns > 0 {
		secretCode = "31;1"
	}
	costHeaders := "none"
	headerCode := "2"
	if s.UpstreamCostTurns > 0 {
		costHeaders = fmt.Sprintf("%d turns", s.UpstreamCostTurns)
		headerCode = "37"
	}
	row("SECRET TURNS", formatCount(s.SecretExposureTurns), secretCode, "COST HEADERS", costHeaders, headerCode)
	rule()

	section("DECISION")
	pctCode := "33;1"
	if s.PreventablePct >= s.ThresholdPct {
		pctCode = "32;1"
	}
	row("PREVENTABLE SPEND", fmt.Sprintf("%.2f%%", s.PreventablePct), pctCode, "THRESHOLD", fmt.Sprintf("%.0f%%", s.ThresholdPct), "37")
	verdict := s.GoNoGo
	if verdict == "" {
		verdict = "HOLD"
	}
	verdictCode := "33;1"
	if strings.HasPrefix(verdict, "GO") {
		verdictCode = "32;1"
	}
	fmt.Fprintf(w, "  %s %s\n", cell("VERDICT", 18, "2"), scorecardPaint("● "+verdict, verdictCode, color))
	if s.SecretExposureTurns > 0 {
		fmt.Fprintf(w, "  %s %s\n", cell("RISK FLAG", 18, "2"),
			scorecardPaint("secret exposure detected; inspect sanitized counts", "31;1", color))
	}

	if len(s.UnknownModels) > 0 || s.SkippedLines > 0 {
		rule()
		if len(s.UnknownModels) > 0 {
			fmt.Fprintf(w, "  %s %s\n", cell("UNPRICED MODELS", 18, "2"),
				scorecardPaint(strings.Join(s.UnknownModels, ", "), "33;1", color))
			fmt.Fprintf(w, "  %s\n", label("Unknown costs use fallback rates; a zero OmniRoute cost can mean free or unpriced."))
		}
		if s.SkippedLines > 0 {
			fmt.Fprintf(w, "  %s %s\n", cell("SKIPPED LINES", 18, "2"),
				scorecardPaint(formatCount(s.SkippedLines), "33;1", color))
		}
	}
}

func scorecardColorEnabled(w io.Writer) bool {
	if _, disabled := os.LookupEnv("NO_COLOR"); disabled || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func scorecardPaint(text, code string, enabled bool) string {
	if !enabled || code == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

func formatCount(n int) string {
	if n < 0 {
		return "-" + formatCount(-n)
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return b.String()
}

type claudeUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

type claudeBlock struct {
	Type  string          `json:"type"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type claudeLine struct {
	Type      string    `json:"type"`
	Timestamp time.Time `json:"timestamp"`
	SessionID string    `json:"sessionId"`
	Message   *struct {
		Model   string        `json:"model"`
		Usage   claudeUsage   `json:"usage"`
		Content []claudeBlock `json:"content"`
	} `json:"message"`
}

// ImportClaudeLogs converts a Claude Code JSONL transcript into turn records.
// Model, usage, and content live under the nested "message" object.
func ImportClaudeLogs(path string) ([]telemetry.TurnRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()

	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	var out []telemetry.TurnRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var raw claudeLine
		if json.Unmarshal([]byte(line), &raw) != nil || raw.Message == nil || raw.Message.Model == "" {
			continue
		}
		u := raw.Message.Usage
		if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadInputTokens == 0 && u.CacheCreationInputTokens == 0 {
			continue
		}
		sid := strings.TrimSpace(raw.SessionID)
		if sid == "" {
			sid = base
		}
		ts := raw.Timestamp
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		names := make([]string, 0, len(raw.Message.Content))
		paths := make([]string, 0, len(raw.Message.Content))
		for _, b := range raw.Message.Content {
			if b.Type != "tool_use" || b.Name == "" {
				continue
			}
			names = append(names, b.Name)
			paths = append(paths, telemetry.ToolPathFromJSON(b.Input))
		}
		tr := telemetry.TurnRecord{
			Timestamp:        ts.UTC(),
			SessionID:        sid,
			Provider:         "anthropic",
			Model:            raw.Message.Model,
			InputTokens:      u.InputTokens,
			CacheReadTokens:  u.CacheReadInputTokens,
			CacheWriteTokens: u.CacheCreationInputTokens,
			OutputTokens:     u.OutputTokens,
			ToolNamesInvoked: names,
			ToolTargetPaths:  paths,
			IsReadOnly:       telemetry.IsReadOnlyTools(names),
		}
		tr.CostUSD = config.CostUSD(tr.Model, tr.InputTokens, tr.CacheReadTokens, tr.CacheWriteTokens, tr.OutputTokens)
		tr.CostSource = "fallback"
		if _, ok := config.LookupPricing(tr.Model); ok {
			tr.CostSource = "pricing_table"
		}
		out = append(out, tr)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return out, nil
}
