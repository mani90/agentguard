package telemetry

import "time"

// TurnRecord is the sanitized per-turn metadata written to validation.jsonl.
// Raw prompts, tool arguments, and secret values are never stored.
type TurnRecord struct {
	Timestamp         time.Time      `json:"timestamp"`
	SessionID         string         `json:"session_id"`
	Provider          string         `json:"provider"` // anthropic | openai
	Model             string         `json:"model"`
	StatusCode        int            `json:"status_code"`
	Stream            bool           `json:"stream"`
	DurationMS        int64          `json:"duration_ms"`
	InputTokens       int            `json:"input_tokens"`
	CacheReadTokens   int            `json:"cache_read_tokens"`
	CacheWriteTokens  int            `json:"cache_write_tokens"`
	OutputTokens      int            `json:"output_tokens"`
	ToolNamesInvoked  []string       `json:"tool_names_invoked"`
	ToolTargetPaths   []string       `json:"tool_target_paths"`
	ErrorSignatures   []string       `json:"error_signatures"`
	SecretPatternHits map[string]int `json:"secret_pattern_hits"` // pattern type -> count
	IsReadOnly        bool           `json:"is_read_only"`
	CostUSD           float64        `json:"cost_usd"`
	CostSource        string         `json:"cost_source,omitempty"` // pricing_table | fallback | upstream
	RawRequestID      string         `json:"raw_request_id,omitempty"`
}

// TelemetryEvent is a lightweight event for the non-blocking bus (future phases).
type TelemetryEvent struct {
	Type      string
	Timestamp time.Time
	Payload   any
}

// EventBus is a bounded channel for async telemetry.
type EventBus struct {
	ch chan TelemetryEvent
}

func NewEventBus(cap int) *EventBus {
	if cap <= 0 {
		cap = 4096
	}
	return &EventBus{ch: make(chan TelemetryEvent, cap)}
}

func (b *EventBus) Publish(ev TelemetryEvent) {
	select {
	case b.ch <- ev:
	default:
		// drop on overflow (fail-open)
	}
}

func (b *EventBus) Subscribe() <-chan TelemetryEvent {
	return b.ch
}
