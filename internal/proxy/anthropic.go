package proxy

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/mani90/agentguard/internal/telemetry"
)

// AnthropicUsage matches the usage object returned by the Anthropic API.
type AnthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
}

// AnthropicContentBlock is a content block inside a request or response.
type AnthropicContentBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text,omitempty"`
	Name    string          `json:"name,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
	Content json.RawMessage `json:"content,omitempty"`
}

type anthropicBlock struct {
	name  string
	input strings.Builder
}

type anthropicAccumulator struct {
	meta   turnMeta
	usage  tokenUsage
	blocks map[int]*anthropicBlock
}

func newAnthropicAccumulator(body []byte) *anthropicAccumulator {
	return &anthropicAccumulator{
		meta: turnMeta{
			provider:       "anthropic",
			model:          ParseAnthropicRequestModel(body),
			sessionID:      extractSessionHint(body),
			agentWorkspace: extractSessionMeta(body).Workspace,
			agentParent:    extractSessionMeta(body).Parent,
			stream:         isStreamRequest(body),
			secretHits:     ScanSecrets(lastUserContent(body)),
			errSigs:        extractAnthropicErrorSignatures(body),
		},
		blocks: map[int]*anthropicBlock{},
	}
}

// mergeUsage only overwrites fields the provider actually sent, so a
// message_delta carrying only output_tokens cannot zero out input/cache.
func (a *anthropicAccumulator) mergeUsage(u AnthropicUsage) {
	if u.InputTokens > 0 {
		a.usage.input = u.InputTokens
	}
	if u.CacheReadInputTokens > 0 {
		a.usage.cacheRead = u.CacheReadInputTokens
	}
	if u.CacheCreationInputTokens > 0 {
		a.usage.cacheWrite = u.CacheCreationInputTokens
	}
	if u.OutputTokens > 0 {
		a.usage.output = u.OutputTokens
	}
}

type anthropicEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Model string         `json:"model"`
		Usage AnthropicUsage `json:"usage"`
	} `json:"message"`
	Usage        AnthropicUsage         `json:"usage"`
	ContentBlock *AnthropicContentBlock `json:"content_block"`
	Delta        *struct {
		Type        string `json:"type"`
		PartialJSON string `json:"partial_json"`
	} `json:"delta"`
	Error *struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

func (a *anthropicAccumulator) OnFrame(f SSEFrame) {
	a.meta.OnSSEComments(f.Comments)
	if f.Data == "" || f.Data == "[DONE]" {
		return
	}
	var ev anthropicEvent
	if json.Unmarshal([]byte(f.Data), &ev) != nil {
		return
	}
	switch ev.Type {
	case "message_start":
		if ev.Message != nil {
			if ev.Message.Model != "" {
				a.meta.model = ev.Message.Model
			}
			a.mergeUsage(ev.Message.Usage)
		}
	case "content_block_start":
		if ev.ContentBlock != nil && ev.ContentBlock.Type == "tool_use" {
			b := &anthropicBlock{name: ev.ContentBlock.Name}
			if len(ev.ContentBlock.Input) > 0 && string(ev.ContentBlock.Input) != "{}" {
				b.input.Write(ev.ContentBlock.Input)
			}
			a.blocks[ev.Index] = b
		}
	case "content_block_delta":
		if ev.Delta != nil && ev.Delta.Type == "input_json_delta" {
			if b := a.blocks[ev.Index]; b != nil {
				b.input.WriteString(ev.Delta.PartialJSON)
			}
		}
	case "content_block_stop":
		if b := a.blocks[ev.Index]; b != nil {
			a.meta.addTool(b.name, telemetry.ToolPathFromJSON([]byte(b.input.String())))
			delete(a.blocks, ev.Index)
		}
	case "message_delta":
		a.mergeUsage(ev.Usage)
	case "error":
		if ev.Error != nil {
			a.meta.addError(ev.Error.Message)
		}
	}
}

func (a *anthropicAccumulator) OnResponseHeaders(h http.Header) { a.meta.OnResponseHeaders(h) }

func (a *anthropicAccumulator) Identity() (string, string) {
	return a.meta.sessionID, a.meta.model
}

func (a *anthropicAccumulator) OnJSON(body []byte) {
	var resp struct {
		Model   string                  `json:"model"`
		Usage   AnthropicUsage          `json:"usage"`
		Content []AnthropicContentBlock `json:"content"`
		Error   *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return
	}
	if resp.Model != "" {
		a.meta.model = resp.Model
	}
	a.mergeUsage(resp.Usage)
	for _, b := range resp.Content {
		if b.Type == "tool_use" {
			a.meta.addTool(b.Name, telemetry.ToolPathFromJSON(b.Input))
		}
	}
	if resp.Error != nil {
		a.meta.addError(resp.Error.Message)
	}
}

func (a *anthropicAccumulator) Finish(statusCode int, dur time.Duration) telemetry.TurnRecord {
	for _, i := range sortedIntKeys(a.blocks) {
		b := a.blocks[i]
		a.meta.addTool(b.name, telemetry.ToolPathFromJSON([]byte(b.input.String())))
	}
	a.blocks = map[int]*anthropicBlock{}
	return a.meta.toRecord(a.usage, statusCode, dur)
}

// ParseAnthropicRequestModel extracts the requested model from a request body.
func ParseAnthropicRequestModel(body []byte) string {
	var req struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &req)
	return strings.TrimSpace(req.Model)
}

var embeddedSessionID = regexp.MustCompile(`(?i)(?:^|[,{[:space:]])["']?session_id["']?\s*:\s*["']([^"'\s,}]+)`)

// extractSessionMeta reads the harness metadata that identifies an agent.
func extractSessionMeta(body []byte) telemetry.SessionMeta {
	var req struct {
		Metadata struct {
			UserID string `json:"user_id"`
		} `json:"metadata"`
	}
	if json.Unmarshal(body, &req) != nil {
		return telemetry.SessionMeta{}
	}
	return telemetry.ParseSessionMeta(req.Metadata.UserID)
}

func extractSessionHint(body []byte) string {
	var req struct {
		Metadata struct {
			UserID string `json:"user_id"`
		} `json:"metadata"`
	}
	_ = json.Unmarshal(body, &req)
	uid := strings.TrimSpace(req.Metadata.UserID)
	if uid == "" {
		return ""
	}
	if match := embeddedSessionID.FindStringSubmatch(uid); len(match) == 2 {
		return strings.TrimSpace(match[1])
	}
	if i := strings.Index(uid, "session_"); i >= 0 {
		if s := strings.TrimSpace(uid[i:]); s != "" {
			return s
		}
	}
	return uid
}

func lastUserContent(body []byte) string {
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			return string(req.Messages[i].Content)
		}
	}
	return ""
}

// lastAnthropicUserBlocks returns the content blocks of the most recent user
// message, which is the only content newly added to the conversation.
func lastAnthropicUserBlocks(body []byte) []AnthropicContentBlock {
	raw := lastUserContent(body)
	if raw == "" {
		return nil
	}
	var blocks []AnthropicContentBlock
	if json.Unmarshal([]byte(raw), &blocks) != nil {
		return nil
	}
	return blocks
}

func extractAnthropicErrorSignatures(body []byte) []string {
	var out []string
	for _, b := range lastAnthropicUserBlocks(body) {
		if b.Type != "tool_result" || !b.IsError {
			continue
		}
		sig := NormalizeErrorSignature(rawText(b.Content))
		if sig == "" {
			continue
		}
		seen := false
		for _, s := range out {
			if s == sig {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, sig)
		}
	}
	return out
}

func rawText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == "text" && b.Text != "" {
			if sb.Len() > 0 {
				sb.WriteByte(' ')
			}
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// NormalizeErrorSignature produces a stable, low-cardinality error key.
func NormalizeErrorSignature(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return ""
	}
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	for strings.Contains(s, "  ") {
		s = strings.ReplaceAll(s, "  ", " ")
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

type secretPattern struct {
	name string
	re   *regexp.Regexp
}

// Patterns are deliberately tight: a false positive silently changes the
// scorecard, so we prefer missing an exotic token to flagging prose.
var secretPatterns = []secretPattern{
	{"anthropic_key", regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{16,}`)},
	{"openai_key", regexp.MustCompile(`\bsk-[A-Za-z0-9]{20,}\b`)},
	{"aws_access_key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"github_token", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`)},
	{"slack_token", regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{10,}`)},
	{"private_key", regexp.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----`)},
	{"env_file", regexp.MustCompile(`(?:^|[^A-Za-z0-9_.])\.env\b`)},
	{"bearer_token", regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9\-._~+/]{20,}=*`)},
}

// ScanSecrets counts secret-like patterns. It never returns matched values.
func ScanSecrets(text string) map[string]int {
	hits := map[string]int{}
	if text == "" {
		return hits
	}
	for _, p := range secretPatterns {
		if n := len(p.re.FindAllStringIndex(text, -1)); n > 0 {
			hits[p.name] = n
		}
	}
	return hits
}
