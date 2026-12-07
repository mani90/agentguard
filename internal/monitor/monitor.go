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

	"github.com/epnmanikandan/agentguard/internal/telemetry"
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
}

// Snapshot contains dashboard totals derived from a bounded recent window.
type Snapshot struct {
	Turns      int
	SpendUSD   float64
	BurnPerMin float64
	LoopWaste  float64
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

// Snapshot aggregates current and rolling-window data.
func (s *State) Snapshot(now time.Time) Snapshot {
	out := Snapshot{Turns: len(s.turns), UpdatedAt: now}
	groups := map[string]*Session{}
	windowSpend := 0.0
	loopRuns := map[string]map[string]int{}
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
		keys := signalKeys(t)
		repeated := false
		for key, count := range loopRuns[id] {
			if !keys[key] {
				delete(loopRuns[id], key)
			} else if count >= 2 {
				repeated = true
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
		for _, count := range t.SecretPatternHits {
			if count > 0 {
				g.SecretHits += count
			}
		}
		if len(t.ErrorSignatures) > 0 && (g.LastErrorAt.IsZero() || t.Timestamp.After(g.LastErrorAt)) {
			g.LastErrorAt = t.Timestamp
			g.LastError = t.ErrorSignatures[len(t.ErrorSignatures)-1]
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
	for _, err := range t.ErrorSignatures {
		if err != "" {
			keys["err:"+err] = true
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

// RunInteractive runs a session inspector. On a terminal it reads single
// keystrokes; piped input falls back to one command per line.
func RunInteractive(path string, interval time.Duration, in io.Reader, out io.Writer) error {
	return run(path, interval, false, true, in, out)
}

type View struct {
	Selected     int
	SortSpend    bool
	ColorEnabled bool
	PressEnter   bool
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
	default:
		if index, err := strconv.Atoi(command); err == nil && index >= 1 && index <= sessionCount {
			v.Selected = index - 1
		}
	}
	return false
}

func run(path string, interval time.Duration, once, interactive bool, in io.Reader, out io.Writer) error {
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
		return Render(out, state.Snapshot(time.Now()))
	}
	if interactive {
		return runInteractive(f, path, interval, in, out, state, offset)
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

func runInteractive(f *os.File, path string, interval time.Duration, in io.Reader, out io.Writer, state *State, offset int64) error {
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
	}
	if _, err := fmt.Fprintln(w, paint(strings.Repeat("─", 78), "2", color)); err != nil {
		return err
	}
	keyHint := "press key"
	if view.PressEnter {
		keyHint = "press key + Enter"
	}
	_, err := fmt.Fprintf(w, "%s  %s %s  %s %s  %s %s  %s %s  %s %s  (%s)\n", paint("NAVIGATE", "2", color), paint("k", "36;1", color), paint("previous", "2", color), paint("j", "36;1", color), paint("next", "2", color), paint("1–9", "36;1", color), paint("select", "2", color), paint("m", "35;1", color), paint("sort", "2", color), paint("q", "31;1", color), paint("quit", "2", color), paint(keyHint, "2", color))
	return err
}

func terminalColorEnabled(w io.Writer) bool {
	if _, disabled := os.LookupEnv("NO_COLOR"); disabled || os.Getenv("TERM") == "dumb" {
		return false
	}
	return isTerminal(w)
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func paint(text, code string, enabled bool) string {
	if !enabled || code == "" {
		return text
	}
	return "\033[" + code + "m" + text + "\033[0m"
}

// Render writes a colorized dashboard snapshot for the non-interactive monitor.
func Render(w io.Writer, s Snapshot) error {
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
	if _, err := fmt.Fprintf(w, "%s %s\n", label("Context pressure:"), label("unavailable (context limits are not recorded)")); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "%s %s\n", label("Agent tree:"), label("session IDs only (parent/child metadata unavailable)")); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "%s%s%s\n", paint("Press ", "2", color), paint("Ctrl-C", "31;1", color), paint(" to exit. Burn rate uses observed spend in the trailing 60 seconds.", "2", color))
	return err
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
