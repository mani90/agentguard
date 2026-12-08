// Package control exposes the local, authenticated stream-control plane that
// lets the live monitor cancel in-flight agent requests.
package control

import (
	"context"
	"sort"
	"strconv"
	"sync"
	"time"
)

// ActiveRequest is the sanitized view of one in-flight proxied request.
type ActiveRequest struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id"`
	Model     string    `json:"model"`
	StartedAt time.Time `json:"started_at"`
}

type entry struct {
	ActiveRequest
	cancel context.CancelFunc
}

// Registry tracks cancellable in-flight requests. It is safe for concurrent use.
type Registry struct {
	mu      sync.Mutex
	next    uint64
	entries map[string]*entry
}

// NewRegistry returns an empty active-request registry.
func NewRegistry() *Registry {
	return &Registry{entries: map[string]*entry{}}
}

// Add registers an in-flight request and returns its opaque control ID.
// The cancel function is invoked at most once by Cancel or CancelAll.
func (r *Registry) Add(sessionID, model string, cancel context.CancelFunc) string {
	if cancel == nil {
		cancel = func() {}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.entries == nil {
		r.entries = map[string]*entry{}
	}
	r.next++
	id := "req-" + strconv.FormatUint(r.next, 10)
	r.entries[id] = &entry{
		ActiveRequest: ActiveRequest{
			ID:        id,
			SessionID: sessionID,
			Model:     model,
			StartedAt: time.Now().UTC(),
		},
		cancel: cancel,
	}
	return id
}

// Remove drops a finished request from the registry.
func (r *Registry) Remove(id string) {
	r.mu.Lock()
	delete(r.entries, id)
	r.mu.Unlock()
}

// Cancel cancels every in-flight request for a normalized session ID and
// returns how many streams were signalled.
func (r *Registry) Cancel(sessionID string) int {
	r.mu.Lock()
	var cancels []context.CancelFunc
	for id, e := range r.entries {
		if e.SessionID != sessionID {
			continue
		}
		delete(r.entries, id)
		cancels = append(cancels, e.cancel)
	}
	r.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return len(cancels)
}

// CancelAll cancels every in-flight request.
func (r *Registry) CancelAll() int {
	r.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(r.entries))
	for id, e := range r.entries {
		delete(r.entries, id)
		cancels = append(cancels, e.cancel)
	}
	r.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
	return len(cancels)
}

// Active returns a stable snapshot ordered by start time.
func (r *Registry) Active() []ActiveRequest {
	r.mu.Lock()
	out := make([]ActiveRequest, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.ActiveRequest)
	}
	r.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].ID < out[j].ID
		}
		return out[i].StartedAt.Before(out[j].StartedAt)
	})
	return out
}

// Count returns the number of in-flight requests.
func (r *Registry) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.entries)
}
