package tui

import (
	"io"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mani90/agentguard/internal/monitor"
)

// TreeProvider resolves the agent hierarchy for the current snapshot.
type TreeProvider func() monitor.TreeOptions

// Run starts the alternate-screen dashboard. The caller must ensure stdin and
// stdout are terminals; piped input keeps the plain line-command inspector.
func Run(tailer *monitor.Tailer, controller Controller, interval time.Duration, in io.Reader, out io.Writer) error {
	return RunWithTree(tailer, controller, interval, in, out, nil)
}

// RunWithTree runs the dashboard with an agent hierarchy pane. A nil provider
// keeps the single-pane layout.
func RunWithTree(tailer *monitor.Tailer, controller Controller, interval time.Duration, in io.Reader, out io.Writer, tree TreeProvider) error {
	model := NewModel(tailer, controller, interval, monitor.TerminalColorEnabled(out), tree)
	program := tea.NewProgram(
		model,
		tea.WithAltScreen(),
		tea.WithInput(in),
		tea.WithOutput(out),
	)
	_, err := program.Run()
	return err
}
