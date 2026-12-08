package proxy

import (
	"errors"
	"sync"

	"github.com/mani90/agentguard/internal/telemetry"
)

// ErrUpstreamCancelled marks a turn the operator stopped from the monitor.
var ErrUpstreamCancelled = errors.New("stream cancelled by agentguard")

// guardedRecorder serializes writes to a shared recorder so a cancelled
// stream freeing its handler cannot race with the next turn.
type guardedRecorder struct {
	mu  sync.Mutex
	rec Recorder
}

func (g *guardedRecorder) Record(r telemetry.TurnRecord) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.rec.Record(r)
}
