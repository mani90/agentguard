package monitor

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/mani90/agentguard/internal/telemetry"
)

// Tailer incrementally reads a JSONL trace and keeps the live monitor state.
// It is intended for one goroutine at a time (the TUI update loop).
type Tailer struct {
	file    *os.File
	path    string
	offset  int64
	lastMod time.Time
	state   *State
}

// OpenTailer opens a trace and loads all complete records already present.
func OpenTailer(path string) (*Tailer, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open trace %s: %w", path, err)
	}
	t := &Tailer{file: f, path: path, state: &State{}}
	if _, err := t.Refresh(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return t, nil
}

// Refresh reads newly appended complete lines. A partial trailing line is left
// for the next refresh.
func (t *Tailer) Refresh() (int, error) {
	info, err := t.file.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat trace %s: %w", t.path, err)
	}
	if info.Size() < t.offset ||
		(info.Size() == t.offset && t.offset > 0 && !t.lastMod.IsZero() && !info.ModTime().Equal(t.lastMod)) {
		t.offset = 0
		t.state = &State{}
	}
	if _, err := t.file.Seek(t.offset, io.SeekStart); err != nil {
		return 0, fmt.Errorf("seek trace %s: %w", t.path, err)
	}
	reader := bufio.NewReaderSize(t.file, 64*1024)
	added := 0
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			if record, ok := ReadRecord(line); ok {
				t.state.Add(record)
				added++
			}
			t.offset += int64(len(line))
		}
		if readErr != nil {
			if readErr != io.EOF {
				return added, fmt.Errorf("read trace %s: %w", t.path, readErr)
			}
			if info, statErr := t.file.Stat(); statErr == nil {
				t.lastMod = info.ModTime()
			}
			return added, nil
		}
	}
}

// Snapshot aggregates the records loaded so far.
func (t *Tailer) Snapshot(now time.Time) Snapshot {
	return t.state.Snapshot(now)
}

// Records returns the retained turn records so callers can derive extra views,
// such as the agent tree, without re-reading the trace.
func (t *Tailer) Records() []telemetry.TurnRecord {
	return t.state.Records()
}

// Close closes the trace file.
func (t *Tailer) Close() error {
	return t.file.Close()
}
