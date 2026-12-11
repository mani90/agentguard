package validate

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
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

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/privacy"
	"github.com/mani90/agentguard/internal/telemetry"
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
	if len(t.ErrorSignatureHashes) > 0 {
		for _, hash := range t.ErrorSignatureHashes {
			keys["err:"+hash] = true
		}
	} else {
		for _, e := range t.ErrorSignatures {
			keys["err:"+e] = true
		}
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
	Type    string          `json:"type"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
	Text    string          `json:"text"`
	IsError bool            `json:"is_error"`
}

type claudeLine struct {
	Type      string          `json:"type"`
	Timestamp time.Time       `json:"timestamp"`
	SessionID string          `json:"sessionId"`
	UUID      string          `json:"uuid"`
	Content   json.RawMessage `json:"content"`
	System    json.RawMessage `json:"system"`
	Message   *struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Usage   claudeUsage     `json:"usage"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

const (
	maxClaudeLineBytes = 8 << 20
	maxClaudeTextBytes = 2 << 20
)

// DiscoverClaudeLogs finds local Claude Code JSONL transcripts without
// following symlinks. Paths are sorted for deterministic imports.
func DiscoverClaudeLogs() (paths []string, searched []string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, fmt.Errorf("find home directory: %w", err)
	}
	root := filepath.Join(home, ".claude", "projects")
	searched = []string{root}
	info, statErr := os.Lstat(root)
	if statErr != nil {
		if os.IsNotExist(statErr) {
			return nil, searched, nil
		}
		return nil, searched, fmt.Errorf("inspect %s: %w", root, statErr)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, searched, fmt.Errorf("Claude projects path is not a regular directory: %s", root)
	}
	paths, err = discoverClaudeJSONL(root)
	if err != nil {
		return nil, searched, fmt.Errorf("discover Claude logs under %s: %w", root, err)
	}
	return paths, searched, nil
}

// ImportClaudeLogs converts one Claude Code JSONL transcript into turn records.
// Malformed and oversize lines are skipped; see ImportClaudeLogsWithOptions
// when the caller needs the skip count or filters.
func ImportClaudeLogs(path string) ([]telemetry.TurnRecord, error) {
	turns, _, err := ImportClaudeLogsWithOptions([]string{path}, time.Time{}, time.Time{}, "")
	return turns, err
}

// ImportClaudeLogsWithOptions imports one or more Claude JSONL paths. Secret
// events are deduplicated by pattern and fingerprint per session and attributed
// to the next assistant turn. Error signatures are redacted before storage.
func ImportClaudeLogsWithOptions(paths []string, since, until time.Time, project string) ([]telemetry.TurnRecord, int, error) {
	var turns []telemetry.TurnRecord
	skipped, err := importClaudeLogsTo(paths, since, until, project, func(turn telemetry.TurnRecord) error {
		if len(turns) >= maxImportMessageKeys {
			return fmt.Errorf("import exceeds the bounded limit of %d returned turns; use AnalyzeClaudeLogs or narrow the import", maxImportMessageKeys)
		}
		turns = append(turns, turn)
		return nil
	})
	if err != nil {
		return nil, skipped, err
	}
	return turns, skipped, nil
}

// importClaudeLogsTo streams parsed turns to emit and limits dedupe state.
func importClaudeLogsTo(paths []string, since, until time.Time, project string, emit func(telemetry.TurnRecord) error) (int, error) {
	skipped := 0
	seenMessages := map[string]bool{}
	seenMessageCount := 0
	seenSecretCount := 0
	pendingHits := map[string]map[string]int{}
	pendingErrors := map[string][]string{}
	pendingErrorCount := 0
	secretFingerprintsBySession := map[string]map[string]bool{}
	fileCount := 0
	lineCount := 0
	var totalBytes int64
	for _, path := range paths {
		files, err := expandClaudeInput(path)
		if err != nil {
			return skipped, err
		}
		if len(files) > maxImportFiles-fileCount {
			return skipped, fmt.Errorf("import exceeds the bounded limit of %d files; narrow the import with --path or --project", maxImportFiles)
		}
		for _, file := range files {
			if len(file) > maxImportPathBytes {
				return skipped, fmt.Errorf("transcript path exceeds the bounded limit of %d bytes; narrow the import", maxImportPathBytes)
			}
		}
		fileCount += len(files)
		for _, file := range files {
			if project != "" && !strings.Contains(strings.ToLower(file), strings.ToLower(project)) {
				continue
			}
			info, err := os.Stat(file)
			if err != nil {
				return skipped, fmt.Errorf("inspect %s: %w", file, err)
			}
			if !info.Mode().IsRegular() {
				return skipped, fmt.Errorf("transcript is not a regular file: %s", file)
			}
			if info.Size() > maxImportFileBytes || info.Size() > maxImportTotalBytes-totalBytes {
				return skipped, fmt.Errorf("import exceeds the bounded limit of %d bytes total or %d bytes per file; narrow the import with --path, --since, or --project", maxImportTotalBytes, maxImportFileBytes)
			}
			f, err := os.Open(file)
			if err != nil {
				return skipped, fmt.Errorf("open %s: %w", file, err)
			}
			base := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
			r := bufio.NewReaderSize(f, 64*1024)
			var fileBytes int64
			for {
				line, oversize, bytesRead, readErr := readBoundedLine(r, maxClaudeLineBytes)
				if bytesRead > 0 {
					lineCount++
					if lineCount > maxImportLines {
						_ = f.Close()
						return skipped, fmt.Errorf("import exceeds the bounded limit of %d lines; narrow the import with --path, --since, or --project", maxImportLines)
					}
				}
				fileBytes += bytesRead
				totalBytes += bytesRead
				if fileBytes > maxImportFileBytes || totalBytes > maxImportTotalBytes {
					_ = f.Close()
					return skipped, fmt.Errorf("import exceeds the bounded limit of %d bytes total or %d bytes per file; narrow the import with --path, --since, or --project", maxImportTotalBytes, maxImportFileBytes)
				}
				if oversize {
					skipped++
				} else if len(bytesTrimSpace(line)) > 0 {
					var raw claudeLine
					if json.Unmarshal(line, &raw) != nil {
						skipped++
					} else {
						lineTime := raw.Timestamp.UTC()
						if ((!since.IsZero() || !until.IsZero()) && lineTime.IsZero()) || (!since.IsZero() && lineTime.Before(since)) || (!until.IsZero() && lineTime.After(until)) {
							goto nextLine
						}
						sid := strings.TrimSpace(raw.SessionID)
						if sid == "" {
							sid = base
						}
						if len(sid) > maxImportSessionIDBytes {
							_ = f.Close()
							return skipped, fmt.Errorf("session identifier exceeds the bounded limit of %d bytes; narrow or sanitize the transcript", maxImportSessionIDBytes)
						}
						if secretFingerprintsBySession[sid] == nil {
							if len(secretFingerprintsBySession) >= maxImportSessions {
								_ = f.Close()
								return skipped, fmt.Errorf("import exceeds the bounded limit of %d sessions; narrow the import with --path, --since, or --project", maxImportSessions)
							}
							secretFingerprintsBySession[sid] = map[string]bool{}
						}
						if pendingHits[sid] == nil {
							pendingHits[sid] = map[string]int{}
						}
						if pendingErrors[sid] == nil {
							pendingErrors[sid] = []string{}
						}
						contentRaw := raw.Content
						if raw.Message != nil {
							contentRaw = raw.Message.Content
						}
						content, contentErr := claudeContentTextBounded(contentRaw, maxClaudeTextBytes)
						if contentErr != nil {
							_ = f.Close()
							return skipped, contentErr
						}
						systemText, systemErr := claudeContentTextBounded(raw.System, maxClaudeTextBytes-len(content))
						if systemErr != nil {
							_ = f.Close()
							return skipped, systemErr
						}
						content += systemText
						if raw.Type != "assistant" {
							if err := addImportSecretFingerprints(content, sid, secretFingerprintsBySession[sid], pendingHits, &seenSecretCount); err != nil {
								_ = f.Close()
								return skipped, err
							}
							var errorLimitHit bool
							errorScanComplete := claudeImportErrorsEach(contentRaw, func(sig string) bool {
								if hasString(pendingErrors[sid], sig) {
									return true
								}
								if pendingErrorCount >= maxPendingErrorSignatures {
									errorLimitHit = true
									return false
								}
								pendingErrors[sid] = append(pendingErrors[sid], sig)
								pendingErrorCount++
								return true
							})
							if errorLimitHit {
								_ = f.Close()
								return skipped, fmt.Errorf("import exceeds the bounded limit of %d pending error signatures; narrow the import with --path, --since, or --project", maxPendingErrorSignatures)
							}
							if !errorScanComplete {
								_ = f.Close()
								return skipped, fmt.Errorf("tool error content exceeds the bounded limit of %d bytes; narrow or sanitize the transcript", maxClaudeTextBytes)
							}
						}
						if err := addImportSecretFingerprints(systemText, sid, secretFingerprintsBySession[sid], pendingHits, &seenSecretCount); err != nil {
							_ = f.Close()
							return skipped, err
						}
						if raw.Type == "assistant" && raw.Message != nil && raw.Message.Model != "" {
							if len(raw.Message.Model) > maxImportModelBytes {
								_ = f.Close()
								return skipped, fmt.Errorf("model name exceeds the bounded limit of %d bytes; narrow or sanitize the transcript", maxImportModelBytes)
							}
							u := raw.Message.Usage
							if u.InputTokens != 0 || u.OutputTokens != 0 || u.CacheReadInputTokens != 0 || u.CacheCreationInputTokens != 0 {
								ts := raw.Timestamp.UTC()
								if (!since.IsZero() && (ts.IsZero() || ts.Before(since))) || (!until.IsZero() && ts.After(until)) {
									goto nextLine
								}
								id := strings.TrimSpace(raw.Message.ID)
								if id == "" {
									id = strings.TrimSpace(raw.UUID)
								}
								if len(id) > maxImportMessageIDBytes {
									_ = f.Close()
									return skipped, fmt.Errorf("message identifier exceeds the bounded limit of %d bytes; narrow or sanitize the transcript", maxImportMessageIDBytes)
								}
								key := claudeTurnKey(sid, id, ts, u)
								if !seenMessages[key] {
									if seenMessageCount >= maxImportMessageKeys {
										_ = f.Close()
										return skipped, fmt.Errorf("import exceeds the bounded limit of %d message dedupe keys; narrow the import with --path, --since, or --project", maxImportMessageKeys)
									}
									seenMessageCount++
									seenMessages[key] = true
									var blocks []claudeBlock
									_ = json.Unmarshal(raw.Message.Content, &blocks)
									if len(blocks) > maxImportToolsPerTurn {
										_ = f.Close()
										return skipped, fmt.Errorf("turn exceeds the bounded limit of %d content blocks; narrow or sanitize the transcript", maxImportToolsPerTurn)
									}
									names := make([]string, 0, len(blocks))
									paths := make([]string, 0, len(blocks))
									for _, b := range blocks {
										if b.Type != "tool_use" || b.Name == "" {
											continue
										}
										if len(b.Name) > maxImportToolNameBytes {
											_ = f.Close()
											return skipped, fmt.Errorf("tool name exceeds the bounded limit of %d bytes; narrow or sanitize the transcript", maxImportToolNameBytes)
										}
										if len(b.Input) > maxImportToolInputBytes {
											_ = f.Close()
											return skipped, fmt.Errorf("tool input exceeds the bounded limit of %d bytes; narrow or sanitize the transcript", maxImportToolInputBytes)
										}
										names = append(names, b.Name)
										paths = append(paths, hashToolPath(telemetry.ToolPathFromJSON(b.Input)))
									}
									tr := telemetry.TurnRecord{Timestamp: ts, SessionID: sid, Provider: "anthropic", Model: raw.Message.Model, InputTokens: u.InputTokens, CacheReadTokens: u.CacheReadInputTokens, CacheWriteTokens: u.CacheCreationInputTokens, OutputTokens: u.OutputTokens, ToolNamesInvoked: names, ToolTargetPaths: paths, IsReadOnly: telemetry.IsReadOnlyTools(names), SecretPatternHits: cloneHits(pendingHits[sid]), ErrorSignatures: append([]string(nil), pendingErrors[sid]...)}
									for _, sig := range tr.ErrorSignatures {
										if h := privacy.SignatureHash(sig); h != "" {
											tr.ErrorSignatureHashes = appendUniqueString(tr.ErrorSignatureHashes, h)
										}
									}
									tr.CostUSD = config.CostUSD(tr.Model, tr.InputTokens, tr.CacheReadTokens, tr.CacheWriteTokens, tr.OutputTokens)
									tr.CostSource = "fallback"
									if _, ok := config.LookupPricing(tr.Model); ok {
										tr.CostSource = "pricing_table"
									}
									if emit != nil {
										if err := emit(tr); err != nil {
											_ = f.Close()
											return skipped, err
										}
									}
									pendingHits[sid] = map[string]int{}
									pendingErrorCount -= len(pendingErrors[sid])
									pendingErrors[sid] = nil
								}
							}
						}
					}
				}
			nextLine:
				if readErr != nil {
					if readErr != io.EOF {
						_ = f.Close()
						return skipped, fmt.Errorf("read %s: %w", file, readErr)
					}
					break
				}
			}
			if err := f.Close(); err != nil {
				return skipped, fmt.Errorf("close %s: %w", file, err)
			}
		}
	}
	return skipped, nil
}

func addImportSecretFingerprints(text, sid string, seen map[string]bool, pending map[string]map[string]int, count *int) error {
	var scanErr error
	privacy.ScanSecretFingerprintsEach(text, func(fp privacy.SecretFingerprint) bool {
		key := fp.Pattern + ":" + fp.Hash
		if seen[key] {
			return true
		}
		if *count >= maxImportSecretFingerprints {
			scanErr = fmt.Errorf("import exceeds the bounded limit of %d unique secret fingerprints; narrow the import with --path, --since, or --project", maxImportSecretFingerprints)
			return false
		}
		*count = *count + 1
		seen[key] = true
		if pending[sid] == nil {
			pending[sid] = map[string]int{}
		}
		pending[sid][fp.Pattern]++
		return true
	})
	return scanErr
}

func expandClaudeInput(path string) ([]string, error) {
	if len(path) > maxImportPathBytes {
		return nil, fmt.Errorf("transcript path exceeds the bounded limit of %d bytes; narrow the import", maxImportPathBytes)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("inspect import path %s: %w", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to import a symlink: %s", path)
	}
	if !info.IsDir() {
		return []string{path}, nil
	}
	return discoverClaudeJSONL(path)
}

const (
	maxImportDirectoryDepth = 128
	importDirectoryBatch    = 256
)

func discoverClaudeJSONL(root string) ([]string, error) {
	var files []string
	entriesSeen := 0
	var visit func(string, int) error
	visit = func(dir string, depth int) error {
		if depth > maxImportDirectoryDepth {
			return fmt.Errorf("directory depth exceeds the bounded limit of %d; narrow the import", maxImportDirectoryDepth)
		}
		f, err := os.Open(dir)
		if err != nil {
			return err
		}
		defer f.Close()
		for {
			entries, readErr := f.ReadDir(importDirectoryBatch)
			for _, entry := range entries {
				entriesSeen++
				if entriesSeen > maxImportWalkEntries {
					return fmt.Errorf("directory scan exceeds the bounded limit of %d entries; narrow the import", maxImportWalkEntries)
				}
				if entry.Type()&os.ModeSymlink != 0 {
					continue
				}
				file := filepath.Join(dir, entry.Name())
				if len(file) > maxImportPathBytes {
					return fmt.Errorf("transcript path exceeds the bounded limit of %d bytes; narrow the import", maxImportPathBytes)
				}
				if entry.IsDir() {
					if err := visit(file, depth+1); err != nil {
						return err
					}
					continue
				}
				if strings.EqualFold(filepath.Ext(entry.Name()), ".jsonl") {
					if len(files) >= maxImportFiles {
						return fmt.Errorf("import exceeds the bounded limit of %d files; narrow the import with --path or --project", maxImportFiles)
					}
					files = append(files, file)
				}
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				return readErr
			}
		}
		return nil
	}
	if err := visit(root, 0); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func readBoundedLine(r *bufio.Reader, max int) ([]byte, bool, int64, error) {
	var line []byte
	var bytesRead int64
	oversize := false
	for {
		part, err := r.ReadSlice('\n')
		bytesRead += int64(len(part))
		if !oversize {
			if len(line)+len(part) > max {
				oversize = true
				line = nil
			} else {
				line = append(line, part...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && err != io.EOF {
			return nil, oversize, bytesRead, err
		}
		return line, oversize, bytesRead, err
	}
}

func bytesTrimSpace(b []byte) []byte { return bytes.TrimSpace(b) }

func claudeContentText(raw json.RawMessage) string {
	text, _ := claudeContentTextBounded(raw, maxClaudeTextBytes)
	return text
}

func claudeContentTextBounded(raw json.RawMessage, maxBytes int) (string, error) {
	var value any
	if len(raw) > maxClaudeTextBytes {
		return "", fmt.Errorf("transcript content exceeds the bounded limit of %d bytes; narrow or sanitize the transcript", maxClaudeTextBytes)
	}
	if json.Unmarshal(raw, &value) != nil {
		return "", nil
	}
	var out strings.Builder
	var visit func(any) error
	visit = func(v any) error {
		switch x := v.(type) {
		case string:
			if len(x) > maxBytes-out.Len()-1 {
				return fmt.Errorf("transcript content exceeds the bounded limit of %d bytes; narrow or sanitize the transcript", maxBytes)
			}
			out.WriteString(x)
			out.WriteByte('\n')
		case []any:
			for _, item := range x {
				if err := visit(item); err != nil {
					return err
				}
			}
		case map[string]any:
			for k, item := range x {
				if k == "text" || k == "content" {
					if err := visit(item); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}
	if err := visit(value); err != nil {
		return "", err
	}
	return out.String(), nil
}

func claudeImportErrors(raw json.RawMessage) []string {
	var out []string
	claudeImportErrorsEach(raw, func(sig string) bool {
		out = appendUniqueString(out, sig)
		return true
	})
	return out
}

func claudeImportErrorsEach(raw json.RawMessage, visit func(string) bool) bool {
	if len(raw) > maxClaudeTextBytes {
		return false
	}
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return true
	}
	for _, block := range blocks {
		if block.Type != "tool_result" || !block.IsError {
			continue
		}
		text, err := claudeContentTextBounded(block.Content, maxClaudeTextBytes)
		if err != nil {
			return false
		}
		sig := privacy.NormalizeErrorSignature(text)
		if sig != "" && !visit(sig) {
			return false
		}
	}
	return true
}

func hasString(values []string, value string) bool {
	for _, old := range values {
		if old == value {
			return true
		}
	}
	return false
}

func appendUniqueString(values []string, value string) []string {
	for _, old := range values {
		if old == value {
			return values
		}
	}
	return append(values, value)
}

func cloneHits(hits map[string]int) map[string]int {
	out := make(map[string]int, len(hits))
	for k, v := range hits {
		if v > 0 {
			out[k] = v
		}
	}
	return out
}

func hashToolPath(path string) string {
	if path == "" {
		return ""
	}
	h := sha256.Sum256([]byte(filepath.Clean(path)))
	return "sha256:" + hex.EncodeToString(h[:])
}

func claudeTurnKey(session, id string, ts time.Time, usage claudeUsage) string {
	material := session + "|id|" + id
	if id == "" {
		material = fmt.Sprintf("%s|%s|%d|%d|%d|%d", session, ts.UTC().Format(time.RFC3339Nano), usage.InputTokens, usage.CacheReadInputTokens, usage.CacheCreationInputTokens, usage.OutputTokens)
	}
	h := sha256.Sum256([]byte(material))
	return hex.EncodeToString(h[:])
}
