package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/mani90/agentguard/internal/monitor"
	"github.com/mani90/agentguard/internal/tree"
)

type theme struct {
	color bool
}

func (t theme) style(code string, bold bool) lipgloss.Style {
	s := lipgloss.NewStyle()
	if t.color && code != "" {
		s = s.Foreground(lipgloss.Color(code))
	}
	if t.color && bold {
		s = s.Bold(true)
	}
	return s
}

func (t theme) brand(s string) string  { return t.style("36", true).Render(s) }
func (t theme) accent(s string) string { return t.style("36", false).Render(s) }
func (t theme) good(s string) string   { return t.style("32", false).Render(s) }
func (t theme) warn(s string) string   { return t.style("33", true).Render(s) }
func (t theme) bad(s string) string    { return t.style("31", true).Render(s) }
func (t theme) dim(s string) string    { return t.style("240", false).Render(s) }
func (t theme) bold(s string) string   { return t.style("", true).Render(s) }

// View renders the current dashboard.
func (m Model) View() string {
	width := m.width
	if width <= 0 {
		width = 100
	}
	height := m.height
	if height <= 0 {
		height = 30
	}
	if width < 76 || height < 18 {
		return m.compactView(width, height)
	}
	return m.fullView(width, height)
}

func (m Model) fullView(width, height int) string {
	t := theme{color: m.color}
	rows := m.rows()
	m.clampSelection()

	header := []string{
		t.brand("◆") + "  " + t.bold("agentguard") + t.accent(" / top") + "  " + t.dim("LIVE AGENT CONSOLE"),
		m.metricsLine(width, t),
		fit(m.kpiLine(t), width),
		t.dim(strings.Repeat("─", width)),
	}

	footer := []string{
		t.dim(strings.Repeat("─", width)),
		fit(m.keyLine(t), width),
		fit(m.footerStatus(t), width),
	}

	bodyHeight := height - len(header) - len(footer)
	if bodyHeight < 5 {
		bodyHeight = 5
	}
	leftWidth := int(float64(width) * 0.58)
	if leftWidth < 44 {
		leftWidth = 44
	}
	if leftWidth > width-28 {
		leftWidth = width - 28
	}
	if leftWidth < 28 {
		leftWidth = 28
	}
	rightWidth := width - leftWidth - 3
	if rightWidth < 20 {
		rightWidth = 20
	}

	left := m.leftPane(leftWidth, bodyHeight, rows, t)
	right := m.rightPane(rightWidth, bodyHeight, rows, t)
	if m.showTree && m.tree != nil {
		treeHeight := bodyHeight / 2
		if treeHeight < 5 {
			treeHeight = 5
		}
		if treeHeight > bodyHeight-4 {
			treeHeight = bodyHeight - 4
		}
		if treeHeight < 3 {
			treeHeight = 3
		}
		inspector := m.rightPane(rightWidth, bodyHeight-treeHeight, rows, t)
		right = append(inspector, m.treePane(rightWidth, treeHeight, t)...)
	}
	body := make([]string, 0, bodyHeight)
	separator := t.dim(" │ ")
	for i := 0; i < bodyHeight; i++ {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(right) {
			r = right[i]
		}
		body = append(body, fit(l, leftWidth)+separator+fit(r, rightWidth))
	}

	lines := append(header, body...)
	lines = append(lines, footer...)
	return strings.Join(clipLines(lines, height), "\n")
}

func (m Model) compactView(width, height int) string {
	t := theme{color: m.color}
	rows := m.rows()
	m.clampSelection()
	lines := []string{
		t.brand("◆") + "  " + t.bold("agentguard") + t.accent(" / top") + "  " + t.dim("LIVE"),
		fit(m.metricsLine(width, t), width),
		fit(m.kpiLine(t), width),
		t.dim(strings.Repeat("─", width)),
	}
	visible := height - 9
	if visible < 2 {
		visible = 2
	}
	start := 0
	if m.selected >= visible {
		start = m.selected - visible + 1
	}
	if start > len(rows)-visible {
		start = len(rows) - visible
	}
	if start < 0 {
		start = 0
	}
	for i := start; i < len(rows) && i < start+visible; i++ {
		lines = append(lines, fit(m.compactSessionLine(rows[i], i, width, t), width))
	}
	if len(rows) == 0 {
		lines = append(lines, "  "+t.dim("No turns captured yet."))
	}
	lines = append(lines, t.dim(strings.Repeat("─", width)))
	lines = append(lines, fit(m.keyLine(t), width))
	lines = append(lines, fit(m.footerStatus(t), width))
	return strings.Join(clipLines(lines, height), "\n")
}

func (m Model) metricsLine(width int, t theme) string {
	active := 0
	for _, n := range m.active {
		active += n
	}
	paused := ""
	if m.paused {
		paused = "  " + t.warn("PAUSED")
	}
	line := t.dim("UPDATED") + " " + t.bold(m.snapshot.UpdatedAt.Format("15:04:05")) +
		"   " + t.dim("TURNS") + " " + t.bold(itoa(m.snapshot.Turns)) +
		"   " + t.dim("SESSIONS") + " " + t.bold(itoa(len(m.rows()))) +
		"   " + t.dim("ACTIVE") + " " + t.accent(itoa(active)) + paused
	return fit(line, width)
}

func (m Model) kpiLine(t theme) string {
	context := t.dim("--")
	if m.snapshot.ContextPct > 0 {
		text := fmt.Sprintf("%.0f%%", m.snapshot.ContextPct)
		switch {
		case m.snapshot.ContextPct >= 90:
			context = t.bad(text)
		case m.snapshot.ContextPct >= 75:
			context = t.warn(text)
		default:
			context = t.good(text)
		}
	}
	saved := t.dim("$0.0000")
	if m.snapshot.SavedUSD > 0 {
		saved = t.good(fmt.Sprintf("$%.4f", m.snapshot.SavedUSD))
	}
	return t.dim("SPEND") + " " + t.good(fmt.Sprintf("$%.4f", m.snapshot.SpendUSD)) +
		"   " + t.dim("60s BURN") + " " + t.accent(fmt.Sprintf("$%.4f/min", m.snapshot.BurnPerMin)) +
		"   " + t.dim("LOOP WASTE") + " " + t.warn(fmt.Sprintf("$%.4f", m.snapshot.LoopWaste)) +
		"   " + t.dim("CTX") + " " + context +
		"   " + t.dim("SAVED") + " " + saved
}

func (m Model) keyLine(t theme) string {
	treeKey := ""
	if m.tree != nil {
		treeKey = "  " + t.accent("t") + " " + t.dim("tree")
	}
	return t.dim("NAVIGATE") + "  " + t.accent("j/k") + " " + t.dim("move") +
		"  " + t.accent("1–9") + " " + t.dim("select") +
		"  " + t.accent("m") + " " + t.dim("sort") +
		"  " + t.accent("⏎") + " " + t.dim("events") +
		"  " + t.accent("p") + " " + t.dim("pause") +
		"  " + t.accent("r") + " " + t.dim("refresh") +
		treeKey +
		"  " + t.bad("K") + " " + t.dim("cancel") +
		"  " + t.bad("q") + " " + t.dim("quit")
}

func (m Model) footerStatus(t theme) string {
	if m.status != "" {
		return t.accent("● ") + t.bold(m.status)
	}
	if m.controller == nil {
		return t.dim("STREAM CONTROL") + "  " + t.warn("offline") + t.dim(" — run agentguard validate to enable K")
	}
	if m.controlOK {
		return t.dim("STREAM CONTROL") + "  " + t.good("ready") + t.dim("  — select a session, press K to cancel its live stream")
	}
	if m.controlErr != "" {
		return t.dim("STREAM CONTROL") + "  " + t.warn("offline") + t.dim(" — proxy control endpoint not reachable")
	}
	return t.dim("STREAM CONTROL") + "  " + t.dim("checking…")
}

func (m Model) leftPane(width, height int, rows []Row, t theme) []string {
	sortLabel := "RECENT"
	if m.sortSpend {
		sortLabel = "SPEND"
	}
	title := t.accent("SESSIONS") + "  " + t.dim(sortLabel)
	if len(rows) > 0 {
		title += "  " + t.dim(fmt.Sprintf("%d/%d", m.selected+1, len(rows)))
	}
	if m.paused {
		title += "  " + t.warn("PAUSED")
	}
	lines := []string{title, m.tableHeader(width, t)}

	visible := height - 3
	if visible < 1 {
		visible = 1
	}
	start := 0
	if m.selected >= visible {
		start = m.selected - visible + 1
	}
	if start > len(rows)-visible {
		start = len(rows) - visible
	}
	if start < 0 {
		start = 0
	}
	if len(rows) == 0 {
		lines = append(lines, "  "+t.dim("No turns captured yet."))
	}
	for i := start; i < len(rows) && i < start+visible; i++ {
		lines = append(lines, m.sessionLine(rows[i], i, width, t))
	}
	if len(rows) > start+visible {
		lines = append(lines, "  "+t.dim(fmt.Sprintf("… %d more", len(rows)-(start+visible))))
	}
	return clipLines(lines, height)
}

type widths struct {
	session int
	model   int
	show    bool
}

func (m Model) widths(width int) widths {
	const fixed = 1 + 1 + 2 + 1 + 4 + 1 + 8 + 1 + 10 + 1
	remaining := width - fixed
	showModel := remaining >= 26
	if showModel {
		session := remaining * 55 / 100
		if session < 10 {
			session = 10
		}
		model := remaining - session - 1
		if model < 8 {
			showModel = false
		} else {
			return widths{session: session, model: model, show: true}
		}
	}
	if remaining < 8 {
		remaining = 8
	}
	return widths{session: remaining}
}

func (m Model) tableHeader(width int, t theme) string {
	w := m.widths(width)
	head := t.dim(fmt.Sprintf("   # %-*s", w.session, "SESSION"))
	if w.show {
		head += " " + t.dim(fmt.Sprintf("%-*s", w.model, "MODEL"))
	}
	head += " " + t.dim(fmt.Sprintf("%4s", "TURN")) + " " + t.dim(fmt.Sprintf("%8s", "SPEND")) + " " + t.dim(fmt.Sprintf("%-10s", "STATUS"))
	return fit(head, width)
}

func (m Model) sessionLine(row Row, index, width int, t theme) string {
	w := m.widths(width)
	marker := " "
	sessionStyle := t.dim
	if index == m.selected {
		marker = t.accent("›")
		sessionStyle = t.bold
	}
	status := "● OK"
	statusStyle := t.good
	if row.Active > 0 {
		status = "● LIVE " + itoa(row.Active)
		statusStyle = t.accent
	} else if row.LoopRisk {
		status = "● LOOP"
		statusStyle = t.bad
	}
	line := marker + " " + t.dim(fmt.Sprintf("%2d", index+1)) + " " + sessionStyle(fmt.Sprintf("%-*s", w.session, truncate(row.ID, w.session)))
	if w.show {
		line += " " + fmt.Sprintf("%-*s", w.model, truncate(row.Model, w.model))
	}
	line += " " + fmt.Sprintf("%4d", row.Turns) +
		" " + t.good(fmt.Sprintf("%8s", fmt.Sprintf("$%.4f", row.CostUSD))) +
		" " + statusStyle(fmt.Sprintf("%-10s", truncate(status, 10)))
	return fit(line, width)
}

func (m Model) compactSessionLine(row Row, index, width int, t theme) string {
	marker := " "
	if index == m.selected {
		marker = t.accent("›")
	}
	status := "OK"
	style := t.good
	if row.Active > 0 {
		status = "LIVE"
		style = t.accent
	} else if row.LoopRisk {
		status = "LOOP"
		style = t.bad
	}
	return marker + " " + fit(row.ID, width-30) + "  " + fmt.Sprintf("$%.4f", row.CostUSD) + "  " + style(status)
}

func (m Model) rightPane(width, height int, rows []Row, t theme) []string {
	lines := []string{t.accent("INSPECTOR")}
	var row Row
	ok := len(rows) > 0 && m.selected >= 0 && m.selected < len(rows)
	if ok {
		row = rows[m.selected]
	}
	if !ok {
		lines = append(lines, "", t.dim("No session selected."), t.dim("Captured turns will appear here."))
		return clipLines(lines, height)
	}
	state := "IDLE"
	stateStyle := t.dim
	if row.Active > 0 {
		state = "LIVE"
		stateStyle = t.good
	} else if row.LoopRisk {
		state = "LOOP RISK"
		stateStyle = t.warn
	}
	lines = append(lines,
		t.bold(truncate(row.ID, width-2)),
		m.field("MODEL", truncate(row.Model, width-14), t),
		m.field("STATE", stateStyle(state), t),
		m.field("TURNS", t.bold(itoa(row.Turns))+"  "+t.dim("active")+" "+t.accent(itoa(row.Active)), t),
		m.field("SPEND", t.good(fmt.Sprintf("$%.4f", row.CostUSD))+"  "+t.dim("saved")+" "+savedValueOf(row, t), t),
	)
	contextValue := t.dim("unavailable (limit unknown)")
	if row.ContextLimit <= 0 && row.ContextTokens > 0 {
		contextValue = t.dim(formatCount(row.ContextTokens) + " tokens (window unknown)")
	}
	if row.ContextLimit > 0 {
		text := fmt.Sprintf("%s / %s (%.0f%%)", formatCount(row.ContextTokens), formatCount(row.ContextLimit), row.ContextPct)
		switch {
		case row.ContextPct >= 90:
			contextValue = t.bad(text + " critical")
		case row.ContextPct >= 75:
			contextValue = t.warn(text + " high")
		default:
			contextValue = t.good(text)
		}
	}
	security := t.good("none")
	if row.SecretHits > 0 {
		security = t.warn(fmt.Sprintf("%d pattern hit(s)", row.SecretHits))
	}
	lastError := t.dim("none")
	if row.LastError != "" {
		lastError = t.bad(truncate(row.LastError, width-14))
	}
	lastSeen := m.field("LAST SEEN", t.dim(row.LastSeen.Format("15:04:05")), t)
	contextLine := m.field("CONTEXT", contextValue, t)
	lines = append(lines,
		lastSeen,
		m.field("TOKENS", t.dim("in ")+formatCount(row.Input)+
			t.dim("  cache ")+formatCount(row.CacheRead)+"/"+formatCount(row.CacheWrite)+
			t.dim("  out ")+formatCount(row.Output), t),
		contextLine,
		m.field("SECURITY", security, t),
	)

	// A short pane (the tree halves the inspector) keeps the headline fields
	// and restores context pressure when the rest is clipped away.
	if len(lines) > height {
		keep := height - 2
		if keep < 0 {
			keep = 0
		}
		lines = clipLines(lines, keep)
		if !containsLine(lines, contextLine) {
			lines = append(lines, contextLine)
		}
		if !containsLine(lines, lastSeen) {
			lines = append(lines, lastSeen)
		}
		return clipLines(lines, height)
	}

	// The loop verdict and the sub-scores behind it are the pane's headline.
	lines = append(lines, m.field("LOOP", t.bold(row.Loop.Summary()), t))
	details := row.Loop.Details()
	if m.focus == focusFindings && height-len(lines) < 4 {
		// Browsing needs the room for the selected row and its detail line.
		details = nil
	}
	if len(details) > 0 && len(lines) < height {
		lines = append(lines, "  "+t.dim(truncate(strings.Join(details, " · "), width-2)))
	}
	// The newest error is already an ERROR row below, so the field only shows
	// when no event list is there to carry it.
	if len(row.Findings) == 0 && row.LastError != "" && len(lines) < height {
		lines = append(lines, m.field("LAST ERROR", lastError, t))
	}

	// Findings are newest first and navigable; the focused row expands to a
	// wrapped detail line. A lone leftover line is not worth a title.
	if findings := m.selectedFindings(); len(findings) > 0 && len(lines)+2 <= height {
		lines = append(lines, m.findingsLines(width, height-len(lines), findings, t)...)
	}
	if row.Active > 0 && len(lines) < height {
		lines = append(lines, t.warn("K cancels this live stream"))
	}
	return clipLines(lines, height)
}

// containsLine reports whether an identical rendered line is already present.
func containsLine(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}
	return false
}

// savedValueOf renders a session's estimated routing saving.
func savedValueOf(row Row, t theme) string {
	if row.SavedUSD <= 0 {
		return t.dim("$0.0000")
	}
	return t.good(fmt.Sprintf("$%.4f", row.SavedUSD)) + t.dim(" est.")
}

// findingsLines renders the navigable security/error event list. Rows are
// newest first, and the focused selection expands to a wrapped detail line.
func (m Model) findingsLines(width, height int, findings []monitor.Finding, t theme) []string {
	if len(findings) == 0 || height <= 0 {
		return nil
	}
	title := t.dim("FINDINGS") + " " + t.bold(itoa(len(findings)))
	if m.focus == focusFindings {
		title += "  " + t.accent("j/k move  esc close")
	} else {
		title += "  " + t.accent("⏎ browse")
	}
	out := []string{title}
	if height == 1 {
		return out
	}
	var detail []string
	if m.focus == focusFindings && m.findingSel < len(findings) {
		detail = wrapText("→ "+findings[m.findingSel].Text, width)
		if len(detail) > 2 {
			detail = detail[:2]
		}
	}
	rows := height - 1 - len(detail)
	if rows < 1 {
		rows = 1
	}
	for i, f := range findings {
		if i >= rows {
			break
		}
		marker := "  "
		if i == m.findingSel {
			marker = t.accent("› ")
		}
		label := t.warn(fmt.Sprintf("%-8s", string(f.Kind)))
		if f.Kind == monitor.FindingError {
			label = t.bad(fmt.Sprintf("%-8s", string(f.Kind)))
		}
		out = append(out, marker+t.dim(f.At.Format("15:04:05"))+" "+label+" "+truncate(f.Text, width-21))
	}
	return append(out, detail...)
}

func (m Model) treePane(width, height int, t theme) []string {
	lines := []string{t.accent("AGENT TREE")}
	if !m.treeOptReady() {
		lines = append(lines, t.dim("no agent metadata captured"))
		return clipLines(lines, height)
	}
	built := tree.Build(m.treeOpt.Sessions, m.treeOpt.Anchors)
	if len(built.Roots) == 0 {
		lines = append(lines, t.dim("no agent captured yet"))
		return clipLines(lines, height)
	}
	var walk func(node *tree.Node, last bool)
	walk = func(node *tree.Node, last bool) {
		connector := ""
		if node.Depth > 0 {
			connector = "├─ "
			if last {
				connector = "└─ "
			}
		}
		style := t.dim
		if node.Key != "" {
			style = t.bold
		}
		line := "  " + strings.Repeat("  ", node.Depth) + connector + style(truncate(node.Name, width-4))
		if node.Turns > 0 {
			line += t.dim("  " + itoa(node.Turns))
		}
		lines = append(lines, line)
		for i, child := range node.Children {
			walk(child, i == len(node.Children)-1)
		}
	}
	for _, root := range built.Roots {
		walk(root, true)
	}
	return clipLines(lines, height)
}

func (m Model) treeOptReady() bool {
	return m.treeOpt.Anchors != nil
}

func (m Model) field(label, value string, t theme) string {
	return t.dim(fmt.Sprintf("%-12s", label)) + value
}

func fit(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) > width {
		s = lipgloss.NewStyle().MaxWidth(width).Render(s)
	}
	if pad := width - lipgloss.Width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= width {
		return s
	}
	if width <= 3 {
		return string(runes[:width])
	}
	return string(runes[:width-3]) + "..."
}

func formatCount(n int) string {
	if n < 0 {
		return "-" + formatCount(-n)
	}
	s := itoa(n)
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

func clipLines(lines []string, height int) []string {
	if height <= 0 || len(lines) <= height {
		return lines
	}
	if height == 1 {
		return lines[:1]
	}
	return lines[:height]
}

// wrapText breaks text into lines of at most width cells, preferring word
// boundaries so a long error signature stays readable in the inspector.
func wrapText(text string, width int) []string {
	if width <= 0 {
		return nil
	}
	if width <= 4 {
		return []string{truncate(text, width)}
	}
	var out []string
	line := ""
	for _, word := range strings.Fields(text) {
		switch {
		case line == "":
			line = word
		case lipgloss.Width(line)+1+lipgloss.Width(word) <= width:
			line += " " + word
		default:
			out = append(out, truncate(line, width))
			line = word
		}
	}
	if line != "" {
		out = append(out, truncate(line, width))
	}
	return out
}
