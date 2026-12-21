package proxy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"

	"github.com/mani90/agentguard/internal/privacy"
)

const (
	// The live proxy keeps per-session dedupe state across requests. Bound it
	// so a long-running local proxy cannot grow memory without limit.
	maxTrackedSessions           = 10000
	maxTrackedSecretFingerprints = 100000
	maxTrackedSessionKeyBytes    = 1024
)

// requestScan holds what one request's user/tool history revealed. Secret
// values are immediately reduced to in-memory fingerprints; error signatures
// are normalized and redacted before they enter this structure.
type requestScan struct {
	secrets     []privacy.SecretFingerprint
	secretKeys  map[string]struct{}
	errorCounts map[string]int
	errorOrder  []string
}

func (s *requestScan) addSecrets(text string) {
	if text == "" {
		return
	}
	privacy.ScanSecretFingerprintsEach(text, func(fp privacy.SecretFingerprint) bool {
		if len(s.secrets) >= maxTrackedSecretFingerprints {
			return false
		}
		key := fp.Pattern + ":" + fp.Hash
		if s.secretKeys == nil {
			s.secretKeys = map[string]struct{}{}
		}
		if _, ok := s.secretKeys[key]; ok {
			return true
		}
		s.secretKeys[key] = struct{}{}
		s.secrets = append(s.secrets, fp)
		return true
	})
}

func (s *requestScan) addErrorText(text string) {
	sig := NormalizeErrorSignature(text)
	if sig == "" {
		return
	}
	if s.errorCounts == nil {
		s.errorCounts = map[string]int{}
	}
	if s.errorCounts[sig] == 0 {
		s.errorOrder = append(s.errorOrder, sig)
	}
	s.errorCounts[sig]++
}

type sessionScanState struct {
	secrets map[string]struct{}
	// errors stores how many occurrences of a signature were present in the
	// last request history observed for the session.
	errors map[string]int
}

type sessionTracker struct {
	mu               sync.Mutex
	sessions         map[string]*sessionScanState
	fingerprintCount int
}

func newSessionTracker() *sessionTracker {
	return &sessionTracker{sessions: map[string]*sessionScanState{}}
}

func sessionTrackerKey(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if len(sessionID) <= maxTrackedSessionKeyBytes {
		return sessionID
	}
	h := sha256.Sum256([]byte(sessionID))
	return "sha256:" + hex.EncodeToString(h[:])
}

func (t *sessionTracker) stateLocked(sessionID string) *sessionScanState {
	key := sessionTrackerKey(sessionID)
	if st := t.sessions[key]; st != nil {
		return st
	}
	if len(t.sessions) >= maxTrackedSessions {
		// Keep state bounded. Resetting forfeits old dedupe entries rather than
		// failing proxy requests (fail-open).
		t.sessions = map[string]*sessionScanState{}
		t.fingerprintCount = 0
	}
	st := &sessionScanState{
		secrets: map[string]struct{}{},
		errors:  map[string]int{},
	}
	t.sessions[key] = st
	return st
}

// applyRequestScan applies first-seen-per-session secret dedupe and
// per-session repeated-error occurrence accounting. A nil tracker behaves as
// a single-request tracker, which keeps accumulator unit tests independent.
func applyRequestScan(meta *turnMeta, scan *requestScan, tracker *sessionTracker) {
	if scan == nil {
		meta.secretHits = map[string]int{}
		return
	}
	if tracker == nil {
		tracker = newSessionTracker()
	}
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	st := tracker.stateLocked(meta.sessionID)

	hits := map[string]int{}
	for _, fp := range scan.secrets {
		key := fp.Pattern + ":" + fp.Hash
		if _, seen := st.secrets[key]; seen {
			continue
		}
		if tracker.fingerprintCount >= maxTrackedSecretFingerprints {
			// Bound state but do not silently drop an exposure signal.
			hits[fp.Pattern]++
			continue
		}
		st.secrets[key] = struct{}{}
		tracker.fingerprintCount++
		hits[fp.Pattern]++
	}
	meta.secretHits = hits

	for _, sig := range scan.errorOrder {
		current := scan.errorCounts[sig]
		previous := st.errors[sig]
		if current > previous {
			if meta.errOcc == nil {
				meta.errOcc = map[string]int{}
			}
			meta.errSigs = append(meta.errSigs, sig)
			meta.errOcc[sig] += current - previous
			st.errors[sig] = current
		} else if current < previous {
			// History was compacted or rewritten; resynchronize without
			// treating deleted errors as new occurrences.
			st.errors[sig] = current
		}
	}
}

// contentText extracts plain text from a provider content field: either a
// string or an array of content blocks. It is used only for scanning; raw
// bytes are never persisted.
func contentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type    string          `json:"type"`
		Text    string          `json:"text"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
		if b.Type == "tool_result" && len(b.Content) > 0 {
			if text := contentText(b.Content); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, " ")
}
