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
	return newAnthropicAccumulatorWithTracker(body, nil)
}

func newAnthropicAccumulatorWithTracker(body []byte, tracker *sessionTracker) *anthropicAccumulator {
	// The request body is large; one header scan answers model, stream, and
	// agent identity, and the full user/tool history is scanned for A5
	// secret fingerprints and repeated error signatures.
	h := readRequestHeaders(body, true)
	meta := telemetry.ParseSessionMeta(h.Metadata)
	scan := anthropicRequestScan(body)
	m := turnMeta{
		provider:       "anthropic",
		model:          h.Model,
		sessionID:      sessionHint(h.Metadata),
		agentWorkspace: meta.Workspace,
		agentParent:    meta.Parent,
		stream:         h.Stream,
	}
	applyRequestScan(&m, &scan, tracker)
	return &anthropicAccumulator{
		meta:   m,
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
	return readRequestHeaders(body, false).Model
}

var embeddedSessionID = regexp.MustCompile(`(?i)(?:^|[,{[:space:]])["']?session_id["']?\s*:\s*["']([^"'\s,}]+)`)

// requestMeta is the harness metadata that identifies an agent.
type requestMeta struct {
	// Raw is the metadata value as the harness sent it.
	Raw string
	// Session is the normalized session identity.
	Session telemetry.SessionMeta
}

// extractSessionMeta reads the harness metadata that identifies an agent.
func extractSessionMeta(body []byte) requestMeta {
	var req struct {
		Metadata struct {
			UserID string `json:"user_id"`
		} `json:"metadata"`
	}
	if json.Unmarshal(body, &req) != nil {
		return requestMeta{}
	}
	raw := strings.TrimSpace(req.Metadata.UserID)
	return requestMeta{Raw: raw, Session: telemetry.ParseSessionMeta(raw)}
}

// sessionHint reduces a harness metadata value to the session key alone.
func sessionHint(uid string) string {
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

// userMessages keeps the raw content of user messages in order, so the latest
// turn can be found by walking backwards.
type userMessages []json.RawMessage

// userContent returns the content of the most recent user message, which is
// what the agent just added to the conversation. Only that message is decoded
// for inspection: on a long tool-heavy conversation the rest of the body is
// never looked at.
func userContent(body []byte) string {
	var req struct {
		Messages userMessageList `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	if raw := req.Messages.content(); len(raw) > 0 {
		return string(raw)
	}
	return ""
}

// userMessageList is the request field that holds userMessages. Its decoder
// decodes one message per element, which is the only decode path measured
// faster than unmarshalling the whole conversation slice.
type userMessageList struct{ m userMessages }

// UnmarshalJSON appends the user content of every message in the array.
func (l *userMessageList) UnmarshalJSON(data []byte) error {
	var list []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	for _, msg := range list {
		if msg.Role == "user" {
			l.m = append(l.m, msg.Content)
		}
	}
	return nil
}

// content returns the newest recorded user content.
func (l userMessageList) content() json.RawMessage { return l.m.last() }

// last returns the newest recorded user content.
func (m userMessages) last() json.RawMessage {
	if len(m) == 0 {
		return nil
	}
	return m[len(m)-1]
}

func userBlocks(content string) []AnthropicContentBlock {
	if content == "" {
		return nil
	}
	var blocks []AnthropicContentBlock
	if json.Unmarshal([]byte(content), &blocks) != nil {
		return nil
	}
	return blocks
}

// anthropicRequestScan scans every user/tool message in the conversation
// history, not just the newest turn. Secrets become in-memory fingerprints;
// repeated error signatures are counted so they can be deduplicated later.
func anthropicRequestScan(body []byte) requestScan {
	var scan requestScan
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return scan
	}
	for _, msg := range req.Messages {
		switch strings.ToLower(strings.TrimSpace(msg.Role)) {
		case "user", "tool", "function":
			scanAnthropicContent(&scan, msg.Content)
		}
	}
	return scan
}

func scanAnthropicContent(scan *requestScan, raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		scan.addSecrets(s)
		return
	}
	var blocks []AnthropicContentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if b.Text != "" {
			scan.addSecrets(b.Text)
		}
		if b.Type != "tool_result" || len(b.Content) == 0 {
			continue
		}
		text := rawText(b.Content)
		if text == "" {
			continue
		}
		scan.addSecrets(text)
		if b.IsError {
			scan.addErrorText(text)
		}
	}
}

// anthropicErrorSignatures lists the deduplicated error signatures carried by
// the latest turn's tool results.
func anthropicErrorSignatures(content string) []string {
	var out []string
	for _, b := range userBlocks(content) {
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
	s = normalizeSignatureWhitespace(redactSignature(s))
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

// secretPattern recognizes one kind of credential at a byte offset. Each
// matcher is a handful of comparisons: the regexp forms cost ~500 us per
// 64 KB per pattern, which would dominate every request.
type secretPattern struct {
	name    string
	matches func(s string, i int) bool
}

// matchesPrefix reports whether s[i:] starts with want.
func matchesPrefix(s string, i int, want string) bool {
	return len(s)-i >= len(want) && s[i:i+len(want)] == want
}

// runFrom reports whether at least n bytes of the given classes follow.
func runFrom(s string, i, n int, ok func(byte) bool) bool {
	if len(s)-i < n {
		return false
	}
	for k := 0; k < n; k++ {
		if !ok(s[i+k]) {
			return false
		}
	}
	return true
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isUpperDigit(c byte) bool { return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' }

func isToken(c byte) bool { return isAlnum(c) || c == '_' || c == '-' }

// wordStart reports whether i begins a token, so a match is not a substring of
// a longer identifier.
func wordStart(s string, i int) bool {
	return i == 0 || !(isAlnum(s[i-1]) || s[i-1] == '_')
}

// wordChar reports whether c can continue an identifier.
func wordChar(c byte) bool { return isAlnum(c) || c == '_' }

// delimiterAfter reports whether running from i ended at a boundary.
func delimiterAfter(s string, i int) bool {
	return i >= len(s) || !(isToken(s[i]) || s[i] == '_')
}

// Patterns are deliberately tight: a false positive silently changes the
// scorecard, so we prefer missing an exotic token to flagging prose.
var secretPatterns = []secretPattern{
	{"anthropic_key", func(s string, i int) bool {
		// sk-ant-<16+ of [A-Za-z0-9_-]>: the run is counted, not scanned for
		// the first foreign byte, because that byte may be beyond the window.
		if !matchesPrefix(s, i, "sk-ant-") {
			return false
		}
		for n := 0; n < len(s)-i-7; n++ {
			if !isToken(s[i+7+n]) {
				return n >= 16
			}
		}
		return len(s)-i-7 >= 16
	}},
	{"openai_key", func(s string, i int) bool {
		// sk-[A-Za-z0-9]{20,}
		if !matchesPrefix(s, i, "sk-") || !wordStart(s, i) {
			return false
		}
		if !runFrom(s, i+3, 20, isAlnum) {
			return false
		}
		for k := i + 23; k < len(s); k++ {
			if !isAlnum(s[k]) {
				return !wordChar(s[k]) && s[k] != '_'
			}
		}
		return true
	}},
	{"aws_access_key", func(s string, i int) bool {
		// AKIA[0-9A-Z]{16}
		if !matchesPrefix(s, i, "AKIA") || !wordStart(s, i) {
			return false
		}
		if !runFrom(s, i+4, 16, isUpperDigit) {
			return false
		}
		return delimiterAfter(s, i+20)
	}},
	{"github_token", func(s string, i int) bool {
		// gh[pousr]_[A-Za-z0-9]{20,}
		if !matchesPrefix(s, i, "gh") || !wordStart(s, i) || len(s)-i < 4 {
			return false
		}
		if strings.IndexByte("pousr", s[i+2]) < 0 || s[i+3] != '_' {
			return false
		}
		if !runFrom(s, i+4, 20, isAlnum) {
			return false
		}
		for k := i + 24; k < len(s); k++ {
			if !isAlnum(s[k]) {
				return !wordChar(s[k]) && s[k] != '_'
			}
		}
		return true
	}},
	{"slack_token", func(s string, i int) bool {
		// xox[baprs]-[A-Za-z0-9-]{10,}
		if !matchesPrefix(s, i, "xox") || !wordStart(s, i) || len(s)-i < 5 {
			return false
		}
		if strings.IndexByte("baprs", s[i+3]) < 0 || s[i+4] != '-' {
			return false
		}
		return runFrom(s, i+5, 10, isToken)
	}},
	{"private_key", func(s string, i int) bool {
		// -----BEGIN (RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----
		if !matchesPrefix(s, i, "-----BEGIN ") {
			return false
		}
		rest := i + 11
		for _, kind := range []string{"", "RSA ", "EC ", "OPENSSH ", "DSA "} {
			if matchesPrefix(s, rest, kind+"PRIVATE KEY-----") {
				return true
			}
		}
		return false
	}},
	{"env_file", func(s string, i int) bool {
		// (?:^|[^A-Za-z0-9_.]).env
		if !matchesPrefix(s, i, ".env") {
			return false
		}
		if i > 0 {
			if c := s[i-1]; isAlnum(c) || c == '_' || c == '.' {
				return false
			}
		}
		return delimiterAfter(s, i+4)
	}},
	{"bearer_token", func(s string, i int) bool {
		// (?i)bearers+[A-Za-z0-9-._~+/]{20,}=*
		if !wordStart(s, i) || len(s)-i < 6 {
			return false
		}
		if !strings.EqualFold(s[i:i+6], "bearer") {
			return false
		}
		k := i + 6
		if k >= len(s) || !strings.ContainsRune(" \t\r\n", rune(s[k])) {
			return false
		}
		for ; k < len(s) && strings.ContainsRune(" \t\r\n", rune(s[k])); k++ {
		}
		const tokenChars = "-._~+/"
		if !runFrom(s, k, 20, func(c byte) bool {
			return isAlnum(c) || strings.IndexByte(tokenChars, c) >= 0
		}) {
			return false
		}
		for ; k < len(s) && (isAlnum(s[k]) || strings.IndexByte(tokenChars, s[k]) >= 0); k++ {
		}
		for ; k < len(s) && s[k] == '='; k++ {
		}
		return k >= len(s) || !(isAlnum(s[k]) || strings.IndexByte("._~+/-", s[k]) >= 0)
	}},
}

// scanWindow bounds the linear byte checks, so a long turn costs the same as
// a short one. Secrets sit in the newest text, at the end of a prompt.
const scanWindow = 16 << 10

// ScanSecrets counts secret-like patterns. It never returns matched values.
func ScanSecrets(text string) map[string]int {
	hits := map[string]int{}
	if text == "" {
		return hits
	}
	// One pass over a bounded window: running a separate regexp per pattern
	// for the whole prompt measured ~4 ms per 64 KB, which is far too slow for
	// the request path.
	seen := text
	if len(seen) > scanWindow {
		seen = seen[len(seen)-scanWindow:]
	}
	for i := 0; i < len(seen); i++ {
		for _, p := range secretPatterns {
			if p.matches(seen, i) {
				hits[p.name]++
			}
		}
	}
	return hits
}
