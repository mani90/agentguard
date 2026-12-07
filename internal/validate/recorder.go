package validate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/epnmanikandan/agentguard/internal/telemetry"
)

// ErrClosed is returned by Record after Close.
var ErrClosed = errors.New("recorder is closed")

// Recorder appends sanitized turn records to a JSONL file.
//
// A single writer goroutine owns the file. Record only enqueues, so the
// request path never waits on disk I/O. Close drains the queue, syncs the
// file, and is safe to call more than once.
type Recorder struct {
	path      string
	f         *os.File
	ch        chan telemetry.TurnRecord
	done      chan struct{}
	closeOnce sync.Once

	mu     sync.Mutex
	closed bool

	errMu sync.Mutex
	err   error
}

const recordQueue = 4096

func NewRecorder(path string) (*Recorder, error) {
	if path == "" {
		return nil, fmt.Errorf("recorder: empty path")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("recorder: create data dir: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("recorder: open %s: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("recorder: chmod %s: %w", path, err)
	}
	r := &Recorder{
		path: path,
		f:    f,
		ch:   make(chan telemetry.TurnRecord, recordQueue),
		done: make(chan struct{}),
	}
	go r.loop()
	return r, nil
}

func (r *Recorder) loop() {
	defer close(r.done)
	enc := json.NewEncoder(r.f)
	for rec := range r.ch {
		if err := enc.Encode(rec); err != nil {
			r.setErr(err)
			continue
		}
		if err := r.f.Sync(); err != nil {
			r.setErr(err)
		}
	}
}

func (r *Recorder) setErr(err error) {
	r.errMu.Lock()
	if r.err == nil {
		r.err = err
	}
	r.errMu.Unlock()
}

// Record enqueues a sanitized record for asynchronous persistence.
func (r *Recorder) Record(rec telemetry.TurnRecord) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return ErrClosed
	}
	r.ch <- rec
	return nil
}

// Close drains pending records and closes the file. It is idempotent.
func (r *Recorder) Close() error {
	var closeErr error
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		close(r.ch)
		r.mu.Unlock()
		<-r.done
		if err := r.f.Close(); err != nil {
			closeErr = err
		}
	})
	if closeErr != nil {
		return closeErr
	}
	return r.Err()
}

// Err returns the first write/sync error, if any.
func (r *Recorder) Err() error {
	r.errMu.Lock()
	defer r.errMu.Unlock()
	return r.err
}

func (r *Recorder) Path() string { return r.path }
