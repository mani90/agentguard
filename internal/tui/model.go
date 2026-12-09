package tui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mani90/agentguard/internal/monitor"
)

// ActiveStream is the monitor-facing view of one in-flight request.
type ActiveStream struct {
	SessionID string
	Model     string
	StartedAt time.Time
}

// Controller cancels active streams through the proxy's local control plane.
type Controller interface {
	Active(context.Context) ([]ActiveStream, error)
	Cancel(context.Context, string) (int, error)
}

// focusArea is the pane that receives j/k navigation.
type focusArea int

const (
	focusSessions focusArea = iota
	focusFindings
)

type tickMsg time.Time

type activeMsg struct {
	streams []ActiveStream
	err     error
}

type cancelMsg struct {
	session   string
	cancelled int
	err       error
}

// Model is the full-screen live monitor.
type Model struct {
	tailer     *monitor.Tailer
	controller Controller
	interval   time.Duration
	color      bool
	now        func() time.Time

	width  int
	height int

	snapshot  monitor.Snapshot
	selected  int
	sortSpend bool
	paused    bool

	active      map[string]int
	activeModel map[string]string
	activeSince map[string]time.Time
	controlOK   bool
	controlErr  string
	status      string

	tree     TreeProvider
	treeOpt  monitor.TreeOptions
	showTree bool

	focus      focusArea
	findingSel int
}

// NewModel builds a monitor model. color should be false for non-TTY output.
func NewModel(tailer *monitor.Tailer, controller Controller, interval time.Duration, color bool, tree TreeProvider) Model {
	if interval <= 0 {
		interval = time.Second
	}
	m := Model{
		tailer:      tailer,
		controller:  controller,
		interval:    interval,
		color:       color,
		now:         time.Now,
		width:       100,
		height:      30,
		active:      map[string]int{},
		activeModel: map[string]string{},
		activeSince: map[string]time.Time{},
		tree:        tree,
		showTree:    tree != nil,
	}
	m.snapshot = tailer.Snapshot(m.now())
	m.refreshTree()
	return m
}

// Init starts the refresh and control-plane polling loops.
func (m Model) Init() tea.Cmd {
	return tea.Batch(m.tick(), m.pollActive())
}

func (m Model) tick() tea.Cmd {
	return tea.Tick(m.interval, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m Model) pollActive() tea.Cmd {
	if m.controller == nil {
		return nil
	}
	controller := m.controller
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
		defer cancel()
		streams, err := controller.Active(ctx)
		return activeMsg{streams: streams, err: err}
	}
}

func (m Model) cancelCmd(session string) tea.Cmd {
	controller := m.controller
	if controller == nil || session == "" {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		n, err := controller.Cancel(ctx, session)
		return cancelMsg{session: session, cancelled: n, err: err}
	}
}

// Update handles keyboard input, timers, and control-plane messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		if msg.Width > 0 {
			m.width = msg.Width
		}
		if msg.Height > 0 {
			m.height = msg.Height
		}
		return m, nil
	case tickMsg:
		if !m.paused {
			m.reload()
		}
		return m, tea.Batch(m.tick(), m.pollActive())
	case activeMsg:
		m.applyActive(msg.streams, msg.err)
		return m, nil
	case cancelMsg:
		m.applyCancel(msg)
		return m, m.pollActive()
	case tea.KeyMsg:
		return m.handleKey(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	// While the findings list has focus, j/k walk the events instead of the
	// session list so the same two keys mean "next row" in both panes.
	if m.focus == focusFindings {
		switch key {
		case "j", "down":
			m.moveFinding(1)
			return m, nil
		case "k", "up":
			m.moveFinding(-1)
			return m, nil
		case "g", "home":
			m.findingSel = 0
			return m, nil
		case "G", "end":
			if n := len(m.selectedFindings()); n > 0 {
				m.findingSel = n - 1
			}
			return m, nil
		case "esc", "tab", "\t":
			m.focus = focusSessions
			m.status = "Findings closed"
			return m, nil
		}
	}
	switch key {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "esc":
		return m, tea.Quit
	case "tab", "\t", "enter", "\r":
		m.toggleFindings()
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	case "g", "home":
		m.selected = 0
		m.findingSel = 0
	case "G", "end":
		if n := len(m.rows()); n > 0 {
			m.selected = n - 1
		}
		m.findingSel = 0
	case "m":
		m.sortSpend = !m.sortSpend
		m.selected = 0
	case "p", " ":
		m.paused = !m.paused
		if m.paused {
			m.status = "Live refresh paused"
		} else {
			m.status = "Live refresh resumed"
			m.reload()
		}
	case "r":
		m.reload()
		m.status = "Trace reloaded"
	case "t":
		if m.tree == nil {
			m.status = "Agent tree unavailable — start agentguard validate from your project directory"
			break
		}
		m.showTree = !m.showTree
		if m.showTree {
			m.status = "Agent tree shown"
		} else {
			m.status = "Agent tree hidden"
		}
	case "K":
		if session := m.selectedSessionID(); session != "" {
			if m.controller == nil {
				m.status = "Stream control unavailable — start agentguard validate"
				return m, nil
			}
			return m, m.cancelCmd(session)
		}
	default:
		if len(msg.Runes) == 1 && msg.Runes[0] >= '1' && msg.Runes[0] <= '9' {
			index := int(msg.Runes[0] - '1')
			if index < len(m.rows()) {
				m.selected = index
				m.findingSel = 0
			}
		}
	}
	m.clampSelection()
	return m, nil
}

func (m *Model) move(delta int) {
	m.selected += delta
	m.clampSelection()
	m.findingSel = 0
}

// toggleFindings moves the j/k navigation between the session list and the
// selected session's security/error events.
func (m *Model) toggleFindings() {
	n := len(m.selectedFindings())
	if n == 0 {
		m.status = "No security or error events on this session"
		return
	}
	m.focus = focusFindings
	m.status = fmt.Sprintf("Browsing %d finding(s) — j/k move, esc close", n)
}

func (m *Model) moveFinding(delta int) {
	n := len(m.selectedFindings())
	if n == 0 {
		return
	}
	m.findingSel += delta
	if m.findingSel < 0 {
		m.findingSel = 0
	}
	if m.findingSel >= n {
		m.findingSel = n - 1
	}
}

// selectedFindings returns the selected session's events, newest first.
func (m Model) selectedFindings() []monitor.Finding {
	rows := m.rows()
	if len(rows) == 0 || m.selected < 0 || m.selected >= len(rows) {
		return nil
	}
	all := rows[m.selected].Findings
	out := make([]monitor.Finding, 0, len(all))
	for i := len(all) - 1; i >= 0; i-- {
		out = append(out, all[i])
	}
	return out
}

func (m *Model) clampSelection() {
	n := len(m.rows())
	if n == 0 {
		m.selected = 0
	} else {
		if m.selected < 0 {
			m.selected = 0
		}
		if m.selected >= n {
			m.selected = n - 1
		}
	}
	findings := len(m.selectedFindings())
	if findings == 0 {
		m.findingSel = 0
		// The events pane has nothing to show for this session.
		if m.focus == focusFindings {
			m.focus = focusSessions
		}
		return
	}
	if m.findingSel < 0 {
		m.findingSel = 0
	}
	if m.findingSel >= findings {
		m.findingSel = findings - 1
	}
}

// refreshTree recomputes the hierarchy after the snapshot changes.
func (m *Model) refreshTree() {
	if m.tree == nil {
		return
	}
	m.treeOpt = m.tree()
}

func (m *Model) reload() {
	selected := m.selectedSessionID()
	if _, err := m.tailer.Refresh(); err != nil {
		m.status = "Trace read error: " + err.Error()
	}
	m.snapshot = m.tailer.Snapshot(m.now())
	m.refreshTree()
	if selected != "" {
		for i, row := range m.rows() {
			if row.ID == selected {
				m.selected = i
				break
			}
		}
	}
	m.clampSelection()
}

func (m *Model) applyActive(streams []ActiveStream, err error) {
	if err != nil {
		m.controlOK = false
		m.controlErr = err.Error()
		m.active = map[string]int{}
		m.activeModel = map[string]string{}
		m.activeSince = map[string]time.Time{}
		return
	}
	m.controlOK = true
	m.controlErr = ""
	active := make(map[string]int, len(streams))
	models := make(map[string]string, len(streams))
	since := make(map[string]time.Time, len(streams))
	for _, s := range streams {
		active[s.SessionID]++
		if _, ok := models[s.SessionID]; !ok {
			models[s.SessionID] = s.Model
		}
		if _, ok := since[s.SessionID]; !ok || s.StartedAt.Before(since[s.SessionID]) {
			since[s.SessionID] = s.StartedAt
		}
	}
	m.active = active
	m.activeModel = models
	m.activeSince = since
	m.clampSelection()
}

func (m *Model) applyCancel(msg cancelMsg) {
	switch {
	case msg.err != nil:
		m.status = "Cancel failed: " + msg.err.Error()
	case msg.cancelled == 0:
		m.status = "No active stream for " + shortID(msg.session)
	case msg.cancelled == 1:
		m.status = "Cancelled 1 active stream for " + shortID(msg.session)
	default:
		m.status = "Cancelled " + itoa(msg.cancelled) + " active streams for " + shortID(msg.session)
	}
	m.reload()
}

// Row is one session in the full-screen list, including active-only sessions
// that have not finished a turn yet.
type Row struct {
	monitor.Session
	Active int
}

func (m Model) rows() []Row {
	seen := make(map[string]bool, len(m.snapshot.Sessions))
	rows := make([]Row, 0, len(m.snapshot.Sessions)+len(m.active))
	for _, session := range m.snapshot.Sessions {
		seen[session.ID] = true
		rows = append(rows, Row{Session: session, Active: m.active[session.ID]})
	}
	for id, count := range m.active {
		if seen[id] {
			continue
		}
		model := m.activeModel[id]
		started := m.activeSince[id]
		rows = append(rows, Row{
			Session: monitor.Session{
				ID:       id,
				Model:    model,
				LastTool: "—",
				LastSeen: started,
			},
			Active: count,
		})
	}
	if m.sortSpend {
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].CostUSD == rows[j].CostUSD {
				return rows[i].ID < rows[j].ID
			}
			return rows[i].CostUSD > rows[j].CostUSD
		})
	} else {
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].LastSeen.Equal(rows[j].LastSeen) {
				return rows[i].ID < rows[j].ID
			}
			return rows[i].LastSeen.After(rows[j].LastSeen)
		})
	}
	return rows
}

func (m Model) selectedSessionID() string {
	rows := m.rows()
	if len(rows) == 0 || m.selected < 0 || m.selected >= len(rows) {
		return ""
	}
	return rows[m.selected].ID
}

func shortID(id string) string {
	if len(id) <= 18 {
		return id
	}
	return id[:8] + "..." + id[len(id)-7:]
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

func joinNonEmpty(values ...string) string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return strings.Join(out, "  ")
}
