package proxy

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mani90/agentguard/internal/config"
	"github.com/mani90/agentguard/internal/telemetry"
)

// tokenUsage is provider-neutral cached/non-cached token accounting.
type tokenUsage struct {
	input      int
	cacheRead  int
	cacheWrite int
	output     int
}

// turnAccumulator observes one proxied request/response pair.
type turnAccumulator interface {
	OnFrame(SSEFrame)
	OnJSON([]byte)
	OnResponseHeaders(http.Header)
	Identity() (sessionID, model string)
	Finish(statusCode int, duration time.Duration) telemetry.TurnRecord
}

type turnMeta struct {
	provider        string
	model           string
	sessionID       string
	stream          bool
	secretHits      map[string]int
	toolNames       []string
	toolPaths       []string
	errSigs         []string
	errOcc          map[string]int
	requestID       string
	agentKey        string
	agentWorkspace  string
	agentParent     string
	upstreamCostUSD float64
	hasUpstreamCost bool
}

func (m *turnMeta) addTool(name, path string) {
	if name == "" {
		return
	}
	m.toolNames = append(m.toolNames, name)
	m.toolPaths = append(m.toolPaths, telemetry.HashToolPath(path))
}

// OnResponseHeaders records the upstream request ID when present.
func (m *turnMeta) OnResponseHeaders(h http.Header) {
	m.setUpstreamCost(h.Get("X-OmniRoute-Response-Cost"))
	if model := strings.TrimSpace(h.Get("X-OmniRoute-Model")); model != "" {
		m.model = model
	}
	for _, k := range []string{"Request-Id", "X-Request-Id", "X-Amzn-Requestid", "X-OmniRoute-Request-Id"} {
		if v := strings.TrimSpace(h.Get(k)); v != "" {
			m.requestID = v
			return
		}
	}
}

func (m *turnMeta) OnSSEComments(comments []string) {
	for _, comment := range comments {
		key, value, ok := strings.Cut(strings.TrimSpace(comment), "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "x-omniroute-response-cost":
			m.setUpstreamCost(value)
		case "x-omniroute-model":
			if model := strings.TrimSpace(value); model != "" {
				m.model = model
			}
		case "x-omniroute-request-id":
			if id := strings.TrimSpace(value); id != "" {
				m.requestID = id
			}
		}
	}
}

func (m *turnMeta) setUpstreamCost(raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	cost, err := strconv.ParseFloat(raw, 64)
	if err == nil && cost >= 0 && !math.IsNaN(cost) && !math.IsInf(cost, 0) {
		m.upstreamCostUSD = cost
		m.hasUpstreamCost = true
	}
}

func (m *turnMeta) addError(sig string) {
	sig = NormalizeErrorSignature(sig)
	if sig == "" {
		return
	}
	if m.errOcc == nil {
		m.errOcc = map[string]int{}
	}
	if _, exists := m.errOcc[sig]; !exists {
		m.errSigs = append(m.errSigs, sig)
	}
	m.errOcc[sig]++
}

func (m *turnMeta) toRecord(u tokenUsage, statusCode int, dur time.Duration) telemetry.TurnRecord {
	tr := telemetry.TurnRecord{
		Timestamp:                 time.Now().UTC(),
		SessionID:                 m.sessionID,
		Provider:                  m.provider,
		Model:                     m.model,
		StatusCode:                statusCode,
		Stream:                    m.stream,
		DurationMS:                dur.Milliseconds(),
		InputTokens:               u.input,
		CacheReadTokens:           u.cacheRead,
		CacheWriteTokens:          u.cacheWrite,
		OutputTokens:              u.output,
		ToolNamesInvoked:          append([]string{}, m.toolNames...),
		ToolTargetPaths:           append([]string{}, m.toolPaths...),
		ErrorSignatures:           append([]string{}, m.errSigs...),
		ErrorSignatureHashes:      appendSignatureHashes(m.errSigs),
		ErrorSignatureOccurrences: copyCounts(m.errOcc),
		SecretPatternHits:         copyHits(m.secretHits),
		IsReadOnly:                telemetry.IsReadOnlyTools(m.toolNames),
		RawRequestID:              m.requestID,
		AgentKey:                  m.agentKey,
		AgentWorkspace:            m.agentWorkspace,
		AgentParent:               m.agentParent,
	}
	tr.CostUSD = config.CostUSD(m.model, u.input, u.cacheRead, u.cacheWrite, u.output)
	tr.CostSource = "fallback"
	if _, ok := config.LookupPricing(m.model); ok {
		tr.CostSource = "pricing_table"
	}
	if m.hasUpstreamCost {
		tr.CostUSD = m.upstreamCostUSD
		tr.CostSource = "upstream"
	}
	if baseline := config.BaselineModel(m.model); baseline != "" {
		tr.BaselineModel = baseline
		if baselineCost := config.CostUSD(baseline, u.input, u.cacheRead, u.cacheWrite, u.output); baselineCost > tr.CostUSD {
			tr.SavedUSD = baselineCost - tr.CostUSD
		}
	}
	return tr
}

func copyHits(in map[string]int) map[string]int {
	out := make(map[string]int, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func copyCounts(in map[string]int) map[string]int {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]int, len(in))
	for k, v := range in {
		if v > 0 {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sortedIntKeys[V any](m map[int]V) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}

// setAgentKey stamps the capture's tree position on a turn accumulator.
func setAgentKey(acc turnAccumulator, key string) {
	if key == "" {
		return
	}
	switch a := acc.(type) {
	case *anthropicAccumulator:
		a.meta.agentKey = key
	case *openaiAccumulator:
		a.meta.agentKey = key
	}
}

// requestHeaders are the identifying fields of a request. The conversation
// dominates the body, so these are read without decoding it: a full decode
// costs milliseconds on a long tool-heavy turn.
type requestHeaders struct {
	Model string
	// Stream reports whether the client asked for SSE.
	Stream bool
	// Metadata is the harness metadata value that identifies the agent.
	Metadata string
	// Identified reports whether Metadata was read at all. Decoding stops as
	// soon as model, stream, and metadata are known, so a request whose
	// metadata precedes its conversation never pays to skip that conversation.
	Identified bool
	// Truncated reports that the body ended before the wanted fields did.
	Truncated bool
	// Partial reports that the scan stopped as soon as every wanted field was
	// known, so values it did not decode must be read separately.
	Partial bool
	// metadataRaw is the metadata value as sent: a string, or the object the
	// Anthropic SDK sends.
	metadataRaw json.RawMessage
}

// readRequestHeaders scans the top-level object and copies the wanted fields.
func readRequestHeaders(body []byte, wantMeta bool) requestHeaders {
	h := requestHeaders{}
	streamSeen := false
	dec := json.NewDecoder(bytes.NewReader(body))
	opening, err := dec.Token()
	if err != nil || stringOf(opening) != "{" {
		h.Truncated = err != nil
		return h
	}
	for !h.Truncated && dec.More() {
		key, err := dec.Token()
		if err != nil {
			h.Truncated = true
			break
		}
		name, _ := key.(string)
		switch name {
		case "model":
			var s string
			if err := dec.Decode(&s); err != nil {
				return h
			}
			h.Model = strings.TrimSpace(s)
		case "stream":
			var b bool
			if err := dec.Decode(&b); err != nil {
				return h
			}
			h.Stream = b
			streamSeen = true
		case "prompt_cache_key", "user", "metadata":
			// The first identifying value wins, matching the session rules.
			if !wantMeta || h.Identified {
				if err := skipValue(dec); err != nil {
					return h
				}
				continue
			}
			if err := dec.Decode(&h.metadataRaw); err != nil {
				return h
			}
			h.Metadata = metadataValue(h.metadataRaw)
			h.Identified = h.Metadata != ""
		default:
			if err := skipValue(dec); err != nil {
				return h
			}
		}
		if h.Model != "" && (h.Identified || !wantMeta) {
			// Everything is known; only the trailing stream flag can still be
			// missing, and reading it is cheaper than skipping the rest.
			h.Partial = true
			if !streamSeen {
				h.Stream = peekStream(dec)
			}
			return h
		}
	}
	return h
}

// metadataValue renders a metadata value. Modern SDKs send an object
// ({"user_id": "<json>"}); older clients send the string itself. Either way
// both forms are decoded so callers still receive the identifying text.
func metadataValue(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var obj struct {
		UserID json.RawMessage `json:"user_id"`
	}
	if json.Unmarshal(raw, &obj) != nil || len(obj.UserID) == 0 {
		return strings.TrimSpace(string(raw))
	}
	if json.Unmarshal(obj.UserID, &s) == nil {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(obj.UserID))
}

// peekStream answers the stream flag from the remaining keys without decoding
// any of their values.
func peekStream(dec *json.Decoder) bool {
	stream := false
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return stream
		}
		if name, _ := key.(string); name == "stream" {
			_ = dec.Decode(&stream)
			return stream
		}
		if err := skipValue(dec); err != nil {
			return stream
		}
	}
	return stream
}

// stringOf renders a decoder token for comparison.
func stringOf(token any) string {
	if delim, ok := token.(json.Delim); ok {
		return delim.String()
	}
	return ""
}

// skipValue discards one value without materializing it.
func skipValue(dec *json.Decoder) error {
	var v any
	return dec.Decode(&v)
}
