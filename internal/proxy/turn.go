package proxy

import (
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
	m.toolPaths = append(m.toolPaths, path)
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
	for _, s := range m.errSigs {
		if s == sig {
			return
		}
	}
	m.errSigs = append(m.errSigs, sig)
}

func (m *turnMeta) toRecord(u tokenUsage, statusCode int, dur time.Duration) telemetry.TurnRecord {
	tr := telemetry.TurnRecord{
		Timestamp:         time.Now().UTC(),
		SessionID:         m.sessionID,
		Provider:          m.provider,
		Model:             m.model,
		StatusCode:        statusCode,
		Stream:            m.stream,
		DurationMS:        dur.Milliseconds(),
		InputTokens:       u.input,
		CacheReadTokens:   u.cacheRead,
		CacheWriteTokens:  u.cacheWrite,
		OutputTokens:      u.output,
		ToolNamesInvoked:  append([]string{}, m.toolNames...),
		ToolTargetPaths:   append([]string{}, m.toolPaths...),
		ErrorSignatures:   append([]string{}, m.errSigs...),
		SecretPatternHits: copyHits(m.secretHits),
		IsReadOnly:        telemetry.IsReadOnlyTools(m.toolNames),
		RawRequestID:      m.requestID,
		AgentKey:          m.agentKey,
		AgentWorkspace:    m.agentWorkspace,
		AgentParent:       m.agentParent,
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

func isStreamRequest(body []byte) bool {
	var req struct {
		Stream bool `json:"stream"`
	}
	_ = json.Unmarshal(body, &req)
	return req.Stream
}
