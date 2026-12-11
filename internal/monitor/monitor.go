// Package monitor implements the Phase 1 live terminal monitor.
package monitor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/telemetry"
)

const (
	maxTurns   = 5000
	burnWindow = 60 * time.Second
)

var embeddedSessionID = regexp.MustCompile(`(?i)(?:^|[,{[:space:]])["']?session_id["']?\s*:\s*["']([^"'\s,}]+)`)

// Session is a session-level view of captured turns.
type Session struct {
	ID          string
	Model       string
	LastTool    string
	Turns       int
	Input       int
	CacheRead   int
	CacheWrite  int
	Output      int
	CostUSD     float64
	SecretHits  int
	LastError   string
	LastErrorAt time.Time
	LastSeen    time.Time
	LastToolAt  time.Time
	LoopRisk    bool
	// ContextTokens is the context size (prompt plus output) after the
	// session's latest turn.
	ContextTokens int
	// ContextLimit is that turn's model context window; zero when unknown.
	ContextLimit int
	// ContextPct is ContextTokens as a percentage of ContextLimit.
	ContextPct float64
	// SavedUSD is the estimated routing saving observed for this session.
	SavedUSD float64
	// contextAt orders latest-turn context accounting without exposing state.
	contextAt time.Time
	// AgentKey locates the agent instance that produced this session.
	AgentKey string
	// AgentWorkspace is the harness working directory, when recorded.
	AgentWorkspace string
	// AgentParent is the parent agent the harness reported, when recorded.
	AgentParent string
	// Loop breaks LoopRisk into the signals the monitor can observe.
	Loop LoopDetail
	// Findings holds the session's security and error events, oldest first.
	// The inspector shows the newest first and lets the user walk them.
	Findings []Finding
}

// Snapshot contains dashboard totals derived from a bounded recent window.
type Snapshot struct {
	Turns      int
	SpendUSD   float64
	BurnPerMin float64
	LoopWaste  float64
	// SavedUSD is the estimated counterfactual saving across retained turns.
	SavedUSD float64
	// ContextPct is the highest known session context pressure.
	ContextPct float64
	Sessions   []Session
	UpdatedAt  time.Time
}

// State keeps the most recent turn records for live dashboard aggregation.
type State struct {
	turns []telemetry.TurnRecord
}

// Add appends one turn to the monitor state.
func (s *State) Add(t telemetry.TurnRecord) {
	s.turns = append(s.turns, t)
	if len(s.turns) > maxTurns {
		s.turns = append([]telemetry.TurnRecord(nil), s.turns[len(s.turns)-maxTurns:]...)
	}
}

// ReadRecords loads every complete record from a JSONL trace.
func ReadRecords(path string) ([]telemetry.TurnRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open trace %s: %w", path, err)
	}
	defer f.Close()
	var out []telemetry.TurnRecord
	reader := bufio.NewReaderSize(f, 64*1024)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			if record, ok := ReadRecord(line); ok {
				out = append(out, record)
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				return out, fmt.Errorf("read trace %s: %w", path, readErr)
			}
			return out, nil
		}
	}
}

// Records returns a copy of the retained turn records.
func (s *State) Records() []telemetry.TurnRecord {
	return append([]telemetry.TurnRecord(nil), s.turns...)
}

// Snapshot aggregates current and rolling-window data.
func (s *State) Snapshot(now time.Time) Snapshot {
	out := Snapshot{Turns: len(s.turns), UpdatedAt: now}
	groups := map[string]*Session{}
	windowSpend := 0.0
	loopRuns := map[string]map[string]int{}
	loopDetails := map[string]*LoopDetail{}
	var windowStart time.Time
	for i := range s.turns {
		t := s.turns[i]
		out.SpendUSD += t.CostUSD
		if !t.Timestamp.IsZero() && !t.Timestamp.After(now) && now.Sub(t.Timestamp) <= burnWindow {
			windowSpend += t.CostUSD
			if windowStart.IsZero() || t.Timestamp.Before(windowStart) {
				windowStart = t.Timestamp
			}
		}
		id := normalizeSessionID(t.SessionID)
		g := groups[id]
		if g == nil {
			g = &Session{ID: id}
			groups[id] = g
		}
		g.Turns++
		if loopRuns[id] == nil {
			loopRuns[id] = map[string]int{}
		}
		if loopDetails[id] == nil {
			loopDetails[id] = &LoopDetail{}
		}
		keys := signalKeys(t)
		repeated := false
		for key, count := range loopRuns[id] {
			if !keys[key] {
				delete(loopRuns[id], key)
				continue
			}
			// count is the run length before this turn, so the repeat only
			// becomes a loop on the turn that reaches three.
			if count >= 2 {
				repeated = true
			}
			if detail := loopDetails[id]; detail != nil {
				detail.observe(key, count+1)
			}
		}
		if repeated {
			out.LoopWaste += t.CostUSD
		}
		for key := range keys {
			loopRuns[id][key]++
		}
		g.Input += t.InputTokens
		g.CacheRead += t.CacheReadTokens
		g.CacheWrite += t.CacheWriteTokens
		g.Output += t.OutputTokens
		g.CostUSD += t.CostUSD
		saved := savedUSD(t)
		g.SavedUSD += saved
		out.SavedUSD += saved
		if tokens := contextTokens(t); tokens > 0 && (g.contextAt.IsZero() || !t.Timestamp.Before(g.contextAt)) {
			g.contextAt = t.Timestamp
			g.ContextTokens = tokens
			if limit, ok := config.ContextWindow(t.Model); ok {
				g.ContextLimit = limit
				g.ContextPct = contextPercent(tokens, limit)
			} else {
				g.ContextLimit = 0
				g.ContextPct = 0
			}
		}
		for _, count := range t.SecretPatternHits {
			if count > 0 {
				g.SecretHits += count
			}
		}
		if text := secretText(t.SecretPatternHits); text != "" {
			g.addFinding(Finding{Kind: FindingSecurity, At: t.Timestamp, Text: text})
		}
		if len(t.ErrorSignatures) > 0 && (g.LastErrorAt.IsZero() || t.Timestamp.After(g.LastErrorAt)) {
			g.LastErrorAt = t.Timestamp
			g.LastError = t.ErrorSignatures[len(t.ErrorSignatures)-1]
		}
		for _, signature := range t.ErrorSignatures {
			if text := sanitizeTerminal(signature); text != "" {
				g.addFinding(Finding{Kind: FindingError, At: t.Timestamp, Text: text})
			}
		}
		if t.AgentKey != "" {
			g.AgentKey = t.AgentKey
		}
		if t.AgentWorkspace != "" {
			g.AgentWorkspace = t.AgentWorkspace
		}
		if t.AgentParent != "" {
			g.AgentParent = t.AgentParent
		}
		if t.Timestamp.After(g.LastSeen) {
			g.LastSeen = t.Timestamp
			if t.Model != "" {
				g.Model = t.Model
			}
		}
		if tool := lastTool(t.ToolNamesInvoked); tool != "—" && (g.LastToolAt.IsZero() || t.Timestamp.After(g.LastToolAt)) {
			g.LastTool = tool
			g.LastToolAt = t.Timestamp
		}
	}
	if !windowStart.IsZero() {
		elapsed := now.Sub(windowStart)
		if elapsed < time.Second {
			elapsed = time.Second
		}
		if elapsed > burnWindow {
			elapsed = burnWindow
		}
		out.BurnPerMin = windowSpend / elapsed.Minutes()
	}
	out.Sessions = make([]Session, 0, len(groups))
	for _, g := range groups {
		g.LoopRisk = hasRecentRepeat(s.turns, g.ID)
		if detail := loopDetails[g.ID]; detail != nil {
			detail.Cycle = repeatScore(detail.CycleRun)
			detail.Error = repeatScore(detail.ErrorRun)
			detail.Score = loopScore(*detail)
			g.Loop = *detail
		}
		if g.ContextPct > out.ContextPct {
			out.ContextPct = g.ContextPct
		}
		out.Sessions = append(out.Sessions, *g)
	}
	sort.Slice(out.Sessions, func(i, j int) bool {
		if out.Sessions[i].LastSeen.Equal(out.Sessions[j].LastSeen) {
			return out.Sessions[i].ID < out.Sessions[j].ID
		}
		return out.Sessions[i].LastSeen.After(out.Sessions[j].LastSeen)
	})
	return out
}

// contextText is the color-free description of a session's context usage.
func contextText(g Session) string {
	if g.ContextLimit <= 0 {
		if g.ContextTokens > 0 {
			return fmt.Sprintf("%s tokens (window unknown)", formatCount(g.ContextTokens))
		}
		return "unavailable (model context limit unknown)"
	}
	text := fmt.Sprintf("%s / %s tokens (%.0f%%)", formatCount(g.ContextTokens), formatCount(g.ContextLimit), g.ContextPct)
	switch {
	case g.ContextPct >= 90:
		return text + " — critical"
	case g.ContextPct >= 75:
		return text + " — high"
	}
	return text
}

// contextCell renders a session's context usage with pressure coloring.
func contextCell(g Session, color bool) string {
	text := contextText(g)
	switch {
	case g.ContextLimit <= 0:
		return paint(text, "2", color)
	case g.ContextPct >= 90:
		return paint(text, "31;1", color)
	case g.ContextPct >= 75:
		return paint(text, "33;1", color)
	}
	return paint(text, "32", color)
}

// contextSummary renders the worst known session pressure for the dashboard.
func contextSummary(s Snapshot, color bool) string {
	if s.ContextPct <= 0 {
		return paint("unavailable (context limits are not recorded)", "2", color)
	}
	code, level := "32", ""
	switch {
	case s.ContextPct >= 90:
		code, level = "31;1", " — critical"
	case s.ContextPct >= 75:
		code, level = "33;1", " — high"
	}
	return paint(fmt.Sprintf("worst %.0f%% across sessions%s", s.ContextPct, level), code, color)
}

// savedSummary renders the estimated routing saving for the dashboard.
func savedSummary(s Snapshot, color bool) string {
	if s.SavedUSD <= 0 {
		return paint("$0.0000 (no cheaper-tier routing captured)", "2", color)
	}
	return paint(fmt.Sprintf("$%.4f (estimated vs frontier baseline)", s.SavedUSD), "32;1", color)
}

func savedCell(g Session, color bool) string {
	if g.SavedUSD <= 0 {
		return paint("$0.0000", "2", color)
	}
	return paint(fmt.Sprintf("$%.4f", g.SavedUSD), "32;1", color)
}

func displayID(id string, max int) string {
	runes := []rune(sanitizeTerminal(id))
	if len(runes) <= max {
		return string(runes)
	}
	if max < 7 {
		return string(runes[:max])
	}
	left := (max - 3) / 2
	right := max - 3 - left
	return string(runes[:left]) + "..." + string(runes[len(runes)-right:])
}

func sanitizeTerminal(value string) string {
	var b strings.Builder
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			if r == '\n' || r == '\r' || r == '\t' {
				b.WriteByte(' ')
			}
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func lastTool(names []string) string {
	if len(names) == 0 {
		return "—"
	}
	return names[len(names)-1]
}

// contextTokens is the model-visible context after a turn: every prompt token
// (cached or not) plus the generated output that joins the thread.
func contextTokens(t telemetry.TurnRecord) int {
	return t.InputTokens + t.CacheReadTokens + t.CacheWriteTokens + t.OutputTokens
}

func contextPercent(tokens, limit int) float64 {
	if tokens <= 0 || limit <= 0 {
		return 0
	}
	return float64(tokens) / float64(limit) * 100
}

// savedUSD prefers the routing outcome captured on the turn and falls back to
// the pricing counterfactual for legacy rows written before routing capture.
func savedUSD(t telemetry.TurnRecord) float64 {
	if t.BaselineModel != "" {
		return t.SavedUSD
	}
	baseline := config.BaselineModel(t.Model)
	if baseline == "" {
		return 0
	}
	baselineCost := config.CostUSD(baseline, t.InputTokens, t.CacheReadTokens, t.CacheWriteTokens, t.OutputTokens)
	if baselineCost > t.CostUSD {
		return baselineCost - t.CostUSD
	}
	return 0
}

func normalizeSessionID(raw string) string {
	id := strings.TrimSpace(raw)
	if match := embeddedSessionID.FindStringSubmatch(id); len(match) == 2 {
		id = strings.TrimSpace(match[1])
	}
	if id == "" {
		return "unidentified"
	}
	return id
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
			if hash != "" {
				keys["err:"+hash] = true
			}
		}
	} else {
		for _, err := range t.ErrorSignatures {
			if err != "" {
				keys["err:"+err] = true
			}
		}
	}
	return keys
}

func hasRecentRepeat(turns []telemetry.TurnRecord, id string) bool {
	runs := map[string]int{}
	for _, t := range turns {
		sid := normalizeSessionID(t.SessionID)
		if sid != id {
			continue
		}
		keys := signalKeys(t)
		for key, n := range runs {
			if !keys[key] {
				delete(runs, key)
			} else if n >= 2 {
				return true
			}
		}
		for key := range keys {
			runs[key]++
		}
	}
	return false
}

// ReadRecord decodes one JSONL record. Empty lines and malformed records are skipped.
func ReadRecord(line []byte) (telemetry.TurnRecord, bool) {
	var t telemetry.TurnRecord
	if len(strings.TrimSpace(string(line))) == 0 || json.Unmarshal(line, &t) != nil {
		return t, false
	}
	return t, true
}

// Run tails a JSONL file and redraws the dashboard until interrupted.
func Run(path string, interval time.Duration, once bool, out io.Writer) error {
	return run(path, interval, once, false, nil, out)
}

// RunWithTree is Run with an agent hierarchy appended to the dashboard.
func RunWithTree(path string, interval time.Duration, once bool, out io.Writer, opts TreeOptions) error {
	opts.hierarchy = true
	return runWithTree(path, interval, once, false, nil, out, opts)
}

// RunInteractive runs a session inspector. On a terminal it reads single
// keystrokes; piped input falls back to one command per line.
func RunInteractive(path string, interval time.Duration, in io.Reader, out io.Writer) error {
	return run(path, interval, false, true, in, out)
}

// RunInteractiveWithTree is RunInteractive with the agent hierarchy shown.
func RunInteractiveWithTree(path string, interval time.Duration, in io.Reader, out io.Writer, opts TreeOptions) error {
	opts.hierarchy = true
	return runWithTree(path, interval, false, true, in, out, opts)
}

type View struct {
	Selected     int
	SortSpend    bool
	ColorEnabled bool
	PressEnter   bool
	// Tree, when set, adds the agent hierarchy to the inspector footer.
	Tree func(Snapshot) string
	// ShowTree hides the hierarchy without discarding it.
	ShowTree bool
}

// HandleCommand applies one interactive inspector command.
func (v *View) HandleCommand(command string, sessionCount int) (quit bool) {
	command = strings.TrimSpace(strings.ToLower(command))
	switch command {
	case "q", "quit", "exit":
		return true
	case "j", "down":
		if v.Selected+1 < sessionCount {
			v.Selected++
		}
	case "k", "up":
		if v.Selected > 0 {
			v.Selected--
		}
	case "m":
		v.SortSpend = !v.SortSpend
		v.Selected = 0
	case "t":
		if v.Tree != nil {
			v.ShowTree = !v.ShowTree
		}
	default:
		if index, err := strconv.Atoi(command); err == nil && index >= 1 && index <= sessionCount {
			v.Selected = index - 1
		}
	}
	return false
}

func run(path string, interval time.Duration, once, interactive bool, in io.Reader, out io.Writer) error {
	return runWithTree(path, interval, once, interactive, in, out, TreeOptions{})
}

func runWithTree(path string, interval time.Duration, once, interactive bool, in io.Reader, out io.Writer, opts TreeOptions) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open trace %s: %w", path, err)
	}
	defer f.Close()
	state := &State{}
	reader := bufio.NewReaderSize(f, 64*1024)
	var offset int64
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			if t, ok := ReadRecord(line); ok {
				state.Add(t)
			}
			offset += int64(len(line))
		}
		if readErr != nil {
			if readErr != io.EOF {
				return fmt.Errorf("read trace %s: %w", path, readErr)
			}
			break
		}
	}
	if interval <= 0 {
		interval = time.Second
	}
	if once {
		return render(out, state.Snapshot(time.Now()), opts)
	}
	if interactive {
		return runInteractive(f, path, interval, in, out, state, offset, opts)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		<-ticker.C
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return err
		}
		reader := bufio.NewReader(f)
		for {
			line, readErr := reader.ReadBytes('\n')
			if len(line) > 0 && line[len(line)-1] == '\n' {
				if t, ok := ReadRecord(line); ok {
					state.Add(t)
				}
				offset += int64(len(line))
			}
			if readErr != nil {
				if readErr != io.EOF {
					return readErr
				}
				break
			}
		}
		if isTerminal(out) {
			if _, err := fmt.Fprint(out, "\033[2J\033[H"); err != nil {
				return err
			}
		}
		if err := Render(out, state.Snapshot(time.Now())); err != nil {
			return err
		}
	}
}

func readLineCommands(in io.Reader, commands chan<- string, done <-chan struct{}) error {
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		select {
		case commands <- scanner.Text():
		case <-done:
			return nil
		}
	}
	return scanner.Err()
}

func readKeyCommands(in io.Reader, commands chan<- string, done <-chan struct{}) error {
	var key [1]byte
	for {
		n, err := in.Read(key[:])
		if err != nil {
			return err
		}
		if n == 0 {
			continue
		}
		command := ""
		switch key[0] {
		case 'q', 'Q', 3:
			command = "q"
		case 'j', 'J', 'B':
			command = "j"
		case 'k', 'K', 'A':
			command = "k"
		case 'm', 'M':
			command = "m"
		case '1', '2', '3', '4', '5', '6', '7', '8', '9':
			command = string(key[:])
		}
		if command == "" {
			continue
		}
		select {
		case commands <- command:
			if command == "q" {
				return nil
			}
		case <-done:
			return nil
		}
	}
}

func runInteractive(f *os.File, path string, interval time.Duration, in io.Reader, out io.Writer, state *State, offset int64, opts TreeOptions) error {
	if interval <= 0 {
		interval = time.Second
	}
	commands := make(chan string, 16)
	inputDone := make(chan error, 1)
	done := make(chan struct{})
	defer close(done)
	input, restoreTerminal, rawInput := prepareTerminalInput(in)
	defer restoreTerminal()
	go func() {
		var err error
		if rawInput {
			err = readKeyCommands(input, commands, done)
		} else {
			err = readLineCommands(input, commands, done)
		}
		inputDone <- err
		close(commands)
	}()
	view := &View{ColorEnabled: terminalColorEnabled(out), PressEnter: !rawInput}
	if opts.hierarchy {
		view.Tree = func(s Snapshot) string { return renderTreeText(s, opts) }
		view.ShowTree = true
	}
	interactiveTerminal := isTerminal(out)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	draw := func() error {
		if interactiveTerminal {
			if _, err := fmt.Fprint(out, "\033[2J\033[H"); err != nil {
				return err
			}
		}
		return RenderInteractive(out, state.Snapshot(time.Now()), view)
	}
	if err := draw(); err != nil {
		return err
	}
	for {
		select {
		case command, ok := <-commands:
			if !ok {
				return <-inputDone
			}
			snapshot := state.Snapshot(time.Now())
			if view.HandleCommand(command, len(snapshot.Sessions)) {
				return nil
			}
			if err := draw(); err != nil {
				return err
			}
		case <-ticker.C:
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				return err
			}
			reader := bufio.NewReader(f)
			for {
				line, readErr := reader.ReadBytes('\n')
				if len(line) > 0 && line[len(line)-1] == '\n' {
					if t, ok := ReadRecord(line); ok {
						state.Add(t)
					}
					offset += int64(len(line))
				}
				if readErr != nil {
					if readErr != io.EOF {
						return fmt.Errorf("read trace %s: %w", path, readErr)
					}
					break
				}
			}
			if err := draw(); err != nil {
				return err
			}
		}
	}
}

// RenderInteractive writes a colorized session list and selected-session details.
func RenderInteractive(w io.Writer, s Snapshot, view *View) error {
	sessions := append([]Session(nil), s.Sessions...)
	if view.SortSpend {
		sort.SliceStable(sessions, func(i, j int) bool { return sessions[i].CostUSD > sessions[j].CostUSD })
	}
	if view.Selected >= len(sessions) {
		view.Selected = len(sessions) - 1
	}
	if view.Selected < 0 {
		view.Selected = 0
	}
	color := view.ColorEnabled
	if _, err := fmt.Fprintf(w, "%s  %s\n", paint("◆", "36;1", color), paint("agentguard", "1", color)+paint(" / top", "36;1", color)+paint("  SESSION INSPECTOR", "2", color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s  %s  %s  %s  %s\n", paint("UPDATED", "2", color), paint(s.UpdatedAt.Format("15:04:05"), "37", color), paint("TURNS", "2", color), paint(fmt.Sprint(s.Turns), "37", color), paint("SORT: "+map[bool]string{true: "SPEND", false: "RECENT"}[view.SortSpend], "35;1", color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s  %s     %s  %s\n", paint("SESSION SPEND", "2", color), paint(fmt.Sprintf("$%.4f", s.SpendUSD), "32;1", color), paint("60s BURN", "2", color), paint(fmt.Sprintf("$%.4f/min", s.BurnPerMin), "36", color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, paint(strings.Repeat("─", 78), "2", color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s  %-22s  %-22s  %5s  %10s  %-14s  %s\n", paint("", "", color), paint("SESSION", "2", color), paint("MODEL", "2", color), paint("TURNS", "2", color), paint("SPEND", "2", color), paint("LAST TOOL", "2", color), paint("STATUS", "2", color)); err != nil {
		return err
	}
	for i, g := range sessions {
		marker, rowCode := " ", ""
		if i == view.Selected {
			marker, rowCode = "›", "36;1"
		}
		status := paint("● OK", "32", color)
		if g.LoopRisk {
			status = paint("● LOOP RISK", "31;1", color)
		}
		spend := paint(fmt.Sprintf("$%.4f", g.CostUSD), "32", color)
		if g.CostUSD > 0 {
			spend = paint(fmt.Sprintf("$%.4f", g.CostUSD), "33;1", color)
		}
		if _, err := fmt.Fprintf(w, "%s %2d %-22s  %-22s  %5d  %10s  %-14s  %s\n", paint(marker, rowCode, color), i+1, paint(displayID(g.ID, 21), rowCode, color), paint(displayID(g.Model, 21), rowCode, color), g.Turns, spend, paint(displayID(g.LastTool, 14), rowCode, color), status); err != nil {
			return err
		}
	}
	if len(sessions) == 0 {
		if _, err := fmt.Fprintf(w, "\n  %s\n", paint("No turns captured yet.", "2", color)); err != nil {
			return err
		}
	} else {
		g := sessions[view.Selected]
		if _, err := fmt.Fprintln(w, paint(strings.Repeat("─", 78), "2", color)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "%s  %s\n", paint("◉", "36;1", color), paint("SELECTED SESSION", "36;1", color)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  %s\n", paint(displayID(g.ID, 76), "1", color)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  %s  input %s   cache read %s   cache write %s   output %s\n", paint("TOKENS", "2", color), paint(fmt.Sprint(g.Input), "37", color), paint(fmt.Sprint(g.CacheRead), "36", color), paint(fmt.Sprint(g.CacheWrite), "35", color), paint(fmt.Sprint(g.Output), "37", color)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  %s        %s\n", paint("CONTEXT", "2", color), contextCell(g, color)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  %s  %s   %s\n", paint("ROUTING SAVED", "2", color), savedCell(g, color), paint("estimated vs frontier baseline", "2", color)); err != nil {
			return err
		}
		security := paint("none", "32", color)
		if g.SecretHits > 0 {
			security = paint(fmt.Sprintf("%d pattern hit(s) — review indicators", g.SecretHits), "33;1", color)
		}
		if _, err := fmt.Fprintf(w, "  %s  %s\n", paint("SECURITY", "2", color), security); err != nil {
			return err
		}
		errText := "none"
		if g.LastError != "" {
			errText = displayID(g.LastError, 150)
		}
		if _, err := fmt.Fprintf(w, "  %s  %s\n", paint("LAST ERROR", "2", color), paint(errText, "31", color)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "  %s  %s\n", paint("LOOP", "2", color), paint(g.Loop.Summary(), "37", color)); err != nil {
			return err
		}
		for _, line := range g.Loop.Details() {
			if _, err := fmt.Fprintf(w, "        %s\n", paint(line, "33", color)); err != nil {
				return err
			}
		}
		if findings := newestFindings(g.Findings, 3); len(findings) > 0 {
			if _, err := fmt.Fprintf(w, "  %s  %d event(s) — newest first\n", paint("FINDINGS", "2", color), len(g.Findings)); err != nil {
				return err
			}
			for _, f := range findings {
				if _, err := fmt.Fprintf(w, "    %s %s  %s\n", paint("●", findingCode(f.Kind), color), paint(string(f.Kind), findingCode(f.Kind), color), paint(displayID(f.Text, 96), "37", color)); err != nil {
					return err
				}
			}
		}
	}
	if _, err := fmt.Fprintln(w, paint(strings.Repeat("─", 78), "2", color)); err != nil {
		return err
	}
	if view.Tree != nil && view.ShowTree {
		if tree := strings.TrimRight(view.Tree(s), "\n"); tree != "" {
			if _, err := fmt.Fprintln(w, tree); err != nil {
				return err
			}
		}
	}
	keyHint := "press key"
	if view.PressEnter {
		keyHint = "press key + Enter"
	}
	hints := []string{
		paint("k", "36;1", color) + " " + paint("previous", "2", color),
		paint("j", "36;1", color) + " " + paint("next", "2", color),
		paint("1–9", "36;1", color) + " " + paint("select", "2", color),
		paint("m", "35;1", color) + " " + paint("sort", "2", color),
	}
	if view.Tree != nil {
		hints = append(hints, paint("t", "35;1", color)+" "+paint("tree", "2", color))
	}
	hints = append(hints, paint("q", "31;1", color)+" "+paint("quit", "2", color))
	_, err := fmt.Fprintf(w, "%s  %s  (%s)\n", paint("NAVIGATE", "2", color), strings.Join(hints, "  "), paint(keyHint, "2", color))
	return err
}

// TerminalColorEnabled reports whether ANSI color should be emitted.
func TerminalColorEnabled(w io.Writer) bool {
	return terminalColorEnabled(w)
}

func terminalColorEnabled(w io.Writer) bool {
	if _, disabled := os.LookupEnv("NO_COLOR"); disabled || os.Getenv("TERM") == "dumb" {
		return false
	}
	return isTerminal(w)
}

// IsTerminal reports whether v is a character device such as a TTY.
func IsTerminal(v any) bool {
	f, ok := v.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func isTerminal(w io.Writer) bool {
	return IsTerminal(w)
}

func paint(text, code string, enabled bool) string {
	if !enabled || code == "" {
		return text
	}
	return "\033[" + code + "m" + text + "\033[0m"
}

// TreeOptions configures the agent hierarchy shown under a snapshot.
type TreeOptions struct {
	// Sessions are the capture sessions used to recover the hierarchy.
	Sessions []Session
	// Anchors are the agent anchors resolved for those sessions.
	Anchors map[string]telemetry.Anchor

	// The presentation of one node. Name is the display label and Costs
	// reports whether per-node spend is appended.
	Name  func(telemetry.Anchor, bool) string
	Key   func(telemetry.Anchor) string
	Costs bool

	// hierarchy enables the tree; it is set by the WithTree entry points.
	hierarchy bool
}

// Render writes a colorized dashboard snapshot for the non-interactive monitor.
func Render(w io.Writer, s Snapshot) error {
	return render(w, s, TreeOptions{})
}

// RenderWithTree writes a dashboard snapshot with the agent hierarchy appended.
func RenderWithTree(w io.Writer, s Snapshot, opts TreeOptions) error {
	return render(w, s, opts)
}

func render(w io.Writer, s Snapshot, opts TreeOptions) error {
	color := terminalColorEnabled(w)
	label := func(text string) string { return paint(text, "2", color) }

	if _, err := fmt.Fprintf(w, "%s  %s\n", paint("◆", "36;1", color), paint("agentguard", "1", color)+paint(" / top", "36;1", color)+paint("  LIVE TRACE MONITOR", "2", color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s  %s   %s  %s   %s  %s\n",
		label("UPDATED"), paint(s.UpdatedAt.Format("15:04:05"), "37", color),
		label("TURNS"), paint(fmt.Sprint(s.Turns), "37", color),
		label("SESSIONS"), paint(fmt.Sprint(len(s.Sessions)), "37", color)); err != nil {
		return err
	}
	wasteCode := "32"
	if s.LoopWaste > 0 {
		wasteCode = "33;1"
	}
	if _, err := fmt.Fprintf(w, "%s  %s     %s  %s     %s  %s %s\n",
		label("SESSION SPEND"), paint(fmt.Sprintf("$%.4f", s.SpendUSD), "32;1", color),
		label("60s BURN"), paint(fmt.Sprintf("$%.4f/min", s.BurnPerMin), "36", color),
		label("LOOP WASTE"), paint(fmt.Sprintf("$%.4f", s.LoopWaste), wasteCode, color),
		paint("(estimated)", "2", color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, paint(strings.Repeat("─", 98), "2", color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(w, paint(fmt.Sprintf("  #  %-22s  %-22s  %5s  %10s  %-14s  %s", "SESSION", "MODEL", "TURNS", "SPEND", "LAST TOOL", "STATUS"), "2", color)); err != nil {
		return err
	}
	for i, g := range s.Sessions {
		spendCode := "32"
		if g.CostUSD > 0 {
			spendCode = "33;1"
		}
		status := paint("● OK", "32", color)
		if g.LoopRisk {
			status = paint("● LOOP RISK", "31;1", color)
		}
		idCell := paint(fmt.Sprintf("%-22s", displayID(g.ID, 21)), "1", color)
		modelCell := fmt.Sprintf("%-22s", displayID(g.Model, 21))
		toolCell := paint(fmt.Sprintf("%-14s", displayID(g.LastTool, 14)), "2", color)
		spendCell := paint(fmt.Sprintf("%10s", fmt.Sprintf("$%.4f", g.CostUSD)), spendCode, color)
		if _, err := fmt.Fprintf(w, " %2d  %s  %s  %5d  %s  %s  %s\n", i+1, idCell, modelCell, g.Turns, spendCell, toolCell, status); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "      %s  input %s   cache read %s   cache write %s   output %s\n",
			paint("TOKENS", "2", color),
			paint(formatCount(g.Input), "37", color),
			paint(formatCount(g.CacheRead), "36", color),
			paint(formatCount(g.CacheWrite), "35", color),
			paint(formatCount(g.Output), "37", color)); err != nil {
			return err
		}
		pad := 50 - len(contextText(g))
		if pad < 2 {
			pad = 2
		}
		if _, err := fmt.Fprintf(w, "      %s  %s%s%s  %s\n",
			paint("CONTEXT", "2", color), contextCell(g, color), strings.Repeat(" ", pad),
			paint("SAVED", "2", color), savedCell(g, color)); err != nil {
			return err
		}
		security := paint("none", "32", color)
		if g.SecretHits > 0 {
			security = paint(fmt.Sprintf("%d pattern hit(s) — review indicators", g.SecretHits), "33;1", color)
		}
		if _, err := fmt.Fprintf(w, "      %s  %s\n", paint("SECURITY", "2", color), security); err != nil {
			return err
		}
		if g.LastError != "" {
			if _, err := fmt.Fprintf(w, "      %s  %s\n", paint("LAST ERROR", "2", color), paint(displayID(g.LastError, 100), "31", color)); err != nil {
				return err
			}
		}
	}
	if len(s.Sessions) == 0 {
		if _, err := fmt.Fprintf(w, "\n  %s\n", paint("No turns captured yet.", "2", color)); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, paint(strings.Repeat("─", 98), "2", color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s %s\n", label("Context pressure:"), contextSummary(s, color)); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s %s\n", label("Routing saved:"), savedSummary(s, color)); err != nil {
		return err
	}
	if err := renderTree(w, s, opts, label); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "%s%s%s\n", paint("Press ", "2", color), paint("Ctrl-C", "31;1", color), paint(" to exit. Burn rate uses observed spend in the trailing 60 seconds.", "2", color))
	return err
}

// renderTree writes the agent hierarchy, or explains why it is unavailable.
func renderTree(w io.Writer, s Snapshot, opts TreeOptions, label func(string) string) error {
	anchors := opts.Anchors
	if len(anchors) == 0 {
		_, err := fmt.Fprintf(w, "%s %s\n", label("Agent tree:"), label("session IDs only (parent/child metadata unavailable)"))
		return err
	}
	roots, children, seen := buildHierarchy(anchors, opts.Sessions)
	if len(roots) == 0 {
		_, err := fmt.Fprintf(w, "%s %s\n", label("Agent tree:"), label("session IDs only (no agent captured yet)"))
		return err
	}
	turns, spend := sessionTotals(opts.Sessions)
	color := terminalColorEnabled(w)
	if _, err := fmt.Fprintln(w, label("Agent tree:")); err != nil {
		return err
	}
	var walk func(key string, depth int, last bool)
	walk = func(key string, depth int, last bool) {
		anchor, ok := anchors[key]
		if !ok {
			anchor = telemetry.Anchor{Key: key, Name: key}
		}
		name := anchor.Name
		if opts.Key != nil {
			if k := opts.Key(anchor); k != "" {
				name = k
			}
		}
		if opts.Name != nil {
			name = opts.Name(anchor, seen[key])
		}
		if name == "" {
			name = anchor.Name
		}
		connector := ""
		if depth > 0 {
			connector = "├─ "
			if last {
				connector = "└─ "
			}
		}
		line := "  " + strings.Repeat("  ", depth) + connector + paint(name, "1", color)
		if opts.Costs && seen[key] {
			line += fmt.Sprintf("  %s turn(s)  %s", paint(formatCount(turns[key]), "37", color), paint(fmt.Sprintf("$%.4f", spend[key]), "33;1", color))
		}
		_, _ = fmt.Fprintln(w, line)
		for i, child := range children[key] {
			walk(child, depth+1, i == len(children[key])-1)
		}
	}
	for _, root := range roots {
		walk(root, 0, true)
	}
	return nil
}

// renderTreeText renders the tree without color for the inspector footer.
func renderTreeText(s Snapshot, opts TreeOptions) string {
	var buf strings.Builder
	if err := renderTree(&buf, s, opts, func(text string) string { return text }); err != nil {
		return ""
	}
	return buf.String()
}

// buildHierarchy returns the roots and children of the anchors that own a
// captured session or hang off one, so sub-agents that have not issued their
// own request yet are still drawn.
func buildHierarchy(anchors map[string]telemetry.Anchor, sessions []Session) ([]string, map[string][]string, map[string]bool) {
	owns := make(map[string]bool, len(anchors))
	for _, session := range sessions {
		if key := session.AgentKey; key != "" {
			if _, ok := anchors[key]; ok {
				owns[key] = true
				continue
			}
		}
		if key := telemetry.MatchSession(anchors, session.ID); key != "" {
			owns[key] = true
		}
	}
	children := make(map[string][]string, len(anchors))
	for key, anchor := range anchors {
		if anchor.Parent == "" || anchor.Parent == key {
			continue
		}
		if _, ok := anchors[anchor.Parent]; ok {
			children[anchor.Parent] = append(children[anchor.Parent], key)
		}
	}
	connected := make(map[string]bool, len(anchors))
	var mark func(key string)
	mark = func(key string) {
		if connected[key] {
			return
		}
		connected[key] = true
		for _, child := range children[key] {
			mark(child)
		}
	}
	for key := range owns {
		mark(key)
		for parent := anchors[key].Parent; parent != "" && !connected[parent]; parent = anchors[parent].Parent {
			connected[parent] = true
		}
	}
	kept := make(map[string][]string, len(children))
	for parent, kids := range children {
		for _, child := range kids {
			if connected[child] {
				kept[parent] = append(kept[parent], child)
			}
		}
	}
	children = kept
	roots := make([]string, 0, len(anchors))
	for key, anchor := range anchors {
		if !connected[key] {
			continue
		}
		if anchor.Parent == "" {
			roots = append(roots, key)
			continue
		}
		if _, ok := anchors[anchor.Parent]; !ok {
			roots = append(roots, key)
		}
	}
	sort.Slice(roots, func(i, j int) bool {
		ri, rj := telemetry.StartsWithDir(anchors[roots[i]]), telemetry.StartsWithDir(anchors[roots[j]])
		if ri != rj {
			return !ri
		}
		if anchors[roots[i]].Name == anchors[roots[j]].Name {
			return roots[i] < roots[j]
		}
		return anchors[roots[i]].Name < anchors[roots[j]].Name
	})
	for key := range children {
		sort.Slice(children[key], func(i, j int) bool {
			return anchors[children[key][i]].Name < anchors[children[key][j]].Name
		})
	}
	return roots, children, owns
}

func sessionTotals(sessions []Session) (map[string]int, map[string]float64) {
	turns := make(map[string]int, len(sessions))
	spend := make(map[string]float64, len(sessions))
	for _, session := range sessions {
		if session.AgentKey != "" {
			turns[session.AgentKey] += session.Turns
			spend[session.AgentKey] += session.CostUSD
		}
	}
	return turns, spend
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
