package proxy

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mani90/agentguard/internal/telemetry"
)

// OpenAIUsage covers both chat-completions and Responses API payloads.
type OpenAIUsage struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

// toUsage normalizes OpenAI accounting. prompt_tokens/input_tokens are
// inclusive of cached tokens, so cached tokens are removed from the
// non-cached input to avoid charging them twice.
func (u OpenAIUsage) toUsage() tokenUsage {
	in := u.PromptTokens
	if in == 0 {
		in = u.InputTokens
	}
	out := u.CompletionTokens
	if out == 0 {
		out = u.OutputTokens
	}
	cached := 0
	if u.PromptTokensDetails != nil {
		cached = u.PromptTokensDetails.CachedTokens
	}
	if cached == 0 && u.InputTokensDetails != nil {
		cached = u.InputTokensDetails.CachedTokens
	}
	if cached > in {
		cached = in
	}
	return tokenUsage{input: in - cached, cacheRead: cached, output: out}
}

type openAIToolCall struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openAIItem struct {
	Type      string `json:"type"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	CallID    string `json:"call_id"`
	ID        string `json:"id"`
}

type openAIResponse struct {
	Object  string      `json:"object"`
	Model   string      `json:"model"`
	Usage   OpenAIUsage `json:"usage"`
	Choices []struct {
		Message struct {
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Output []openAIItem `json:"output"`
}

type openaiAccumulator struct {
	meta      turnMeta
	usage     tokenUsage
	responses bool
	calls     map[int]*openAIToolCall
	seenItems map[string]bool
}

func newOpenAIAccumulator(body []byte, responses bool) *openaiAccumulator {
	return newOpenAIAccumulatorWithTracker(body, responses, nil)
}

func newOpenAIAccumulatorWithTracker(body []byte, responses bool, tracker *sessionTracker) *openaiAccumulator {
	// The request body is large. Chat requests were decoded by
	// EnsureStreamOptions, so their identifying fields and full A5 scan come
	// from that pass; everything else takes one header scan.
	if core, ok := takeDecodedRequest(body); ok {
		return newOpenAIAccumulatorFromCore(core, responses, tracker)
	}
	h := readRequestHeaders(body, true)
	meta := telemetry.ParseSessionMeta(h.Metadata)
	scan := openAIRequestScan(body, responses)
	m := turnMeta{
		provider:       "openai",
		model:          h.Model,
		sessionID:      sessionHint(h.Metadata),
		agentWorkspace: meta.Workspace,
		agentParent:    meta.Parent,
		stream:         h.Stream,
	}
	applyRequestScan(&m, &scan, tracker)
	return &openaiAccumulator{
		meta:      m,
		responses: responses,
		calls:     map[int]*openAIToolCall{},
		seenItems: map[string]bool{},
	}
}

// openAIRequestCore is the identifying part of a chat request, decoded while
// its stream options were injected. The same bytes reach the accumulator
// moments later, so they are reused rather than parsed twice.
type openAIRequestCore struct {
	Model    string
	Stream   bool
	Metadata string
	LastUser string
	Result   string
	Scan     requestScan
}

func newOpenAIAccumulatorFromCore(core openAIRequestCore, responses bool, tracker *sessionTracker) *openaiAccumulator {
	meta := telemetry.ParseSessionMeta(core.Metadata)
	m := turnMeta{
		provider:       "openai",
		model:          core.Model,
		sessionID:      sessionHint(core.Metadata),
		agentWorkspace: meta.Workspace,
		agentParent:    meta.Parent,
		stream:         core.Stream,
	}
	applyRequestScan(&m, &core.Scan, tracker)
	return &openaiAccumulator{
		meta:      m,
		responses: responses,
		calls:     map[int]*openAIToolCall{},
		seenItems: map[string]bool{},
	}
}

type openAIEvent struct {
	Type    string       `json:"type"`
	Model   string       `json:"model"`
	Usage   *OpenAIUsage `json:"usage"`
	Choices []struct {
		Delta struct {
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"delta"`
		Message *struct {
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Response *openAIResponse `json:"response"`
	Item     *openAIItem     `json:"item"`
}

func (a *openaiAccumulator) OnFrame(f SSEFrame) {
	a.meta.OnSSEComments(f.Comments)
	if f.Data == "" || f.Data == "[DONE]" {
		return
	}
	var ev openAIEvent
	if json.Unmarshal([]byte(f.Data), &ev) != nil {
		return
	}
	if a.responses || strings.HasPrefix(ev.Type, "response.") {
		a.onResponsesEvent(ev)
		return
	}
	if ev.Model != "" {
		a.meta.model = ev.Model
	}
	if ev.Usage != nil {
		a.usage = ev.Usage.toUsage()
	}
	for _, c := range ev.Choices {
		tcs := c.Delta.ToolCalls
		if len(tcs) == 0 && c.Message != nil {
			tcs = c.Message.ToolCalls
		}
		for _, tc := range tcs {
			a.appendToolCall(tc)
		}
	}
}

func (a *openaiAccumulator) onResponsesEvent(ev openAIEvent) {
	if ev.Response != nil {
		if ev.Response.Model != "" {
			a.meta.model = ev.Response.Model
		}
		if u := ev.Response.Usage; u.PromptTokens > 0 || u.CompletionTokens > 0 || u.InputTokens > 0 || u.OutputTokens > 0 {
			a.usage = u.toUsage()
		}
		for _, item := range ev.Response.Output {
			a.addResponseItem(item)
		}
	}
	if ev.Item != nil {
		a.addResponseItem(*ev.Item)
	}
}

func (a *openaiAccumulator) addResponseItem(it openAIItem) {
	if it.Type != "function_call" || it.Name == "" {
		return
	}
	key := it.CallID
	if key == "" {
		key = it.ID
	}
	if key == "" {
		key = it.Name + "\x00" + it.Arguments
	}
	if a.seenItems[key] {
		return
	}
	a.seenItems[key] = true
	a.meta.addTool(it.Name, telemetry.ToolPathFromJSON([]byte(it.Arguments)))
}

func (a *openaiAccumulator) appendToolCall(tc openAIToolCall) {
	b := a.calls[tc.Index]
	if b == nil {
		b = &openAIToolCall{Index: tc.Index}
		a.calls[tc.Index] = b
	}
	if tc.ID != "" {
		b.ID = tc.ID
	}
	if tc.Function.Name != "" {
		b.Function.Name = tc.Function.Name
	}
	b.Function.Arguments += tc.Function.Arguments
}

func (a *openaiAccumulator) OnResponseHeaders(h http.Header) { a.meta.OnResponseHeaders(h) }

func (a *openaiAccumulator) Identity() (string, string) {
	return a.meta.sessionID, a.meta.model
}

func (a *openaiAccumulator) OnJSON(body []byte) {
	var resp openAIResponse
	if json.Unmarshal(body, &resp) != nil {
		return
	}
	if resp.Model != "" {
		a.meta.model = resp.Model
	}
	if u := resp.Usage; u.PromptTokens > 0 || u.CompletionTokens > 0 || u.InputTokens > 0 || u.OutputTokens > 0 {
		a.usage = u.toUsage()
	}
	for _, ch := range resp.Choices {
		for _, tc := range ch.Message.ToolCalls {
			a.meta.addTool(tc.Function.Name, telemetry.ToolPathFromJSON([]byte(tc.Function.Arguments)))
		}
	}
	for _, item := range resp.Output {
		a.addResponseItem(item)
	}
}

func (a *openaiAccumulator) Finish(statusCode int, dur time.Duration) telemetry.TurnRecord {
	for _, i := range sortedIntKeys(a.calls) {
		tc := a.calls[i]
		a.meta.addTool(tc.Function.Name, telemetry.ToolPathFromJSON([]byte(tc.Function.Arguments)))
	}
	a.calls = map[int]*openAIToolCall{}
	return a.meta.toRecord(a.usage, statusCode, dur)
}

// conversation is the part of a request body that is not headers: the list of
// messages (chat) or the input value (responses).
type conversation struct {
	Messages messageList     `json:"messages"`
	Input    json.RawMessage `json:"input"`
}

// decodedRequests keeps what EnsureStreamOptions already learned about a chat
// request, keyed by the exact bytes it will pass on to the accumulator.
var decodedRequests struct {
	mu     sync.Mutex
	byBody map[string]openAIRequestCore
}

const decodedRequestLimit = 16

// EnsureStreamOptions adds include_usage only for streaming chat requests.
func EnsureStreamOptions(body []byte) ([]byte, bool) {
	var req conversation
	if err := json.Unmarshal(body, &req); err != nil {
		return body, false
	}
	h := readRequestHeaders(body, true)
	if !h.Stream {
		return body, false
	}
	if streamOptionsPresent(body, req) {
		rememberRequest(body, h, req)
		return body, false
	}
	var obj map[string]any
	if json.Unmarshal(body, &obj) != nil {
		return body, false
	}
	if so, ok := obj["stream_options"].(map[string]any); ok {
		so["include_usage"] = true
	} else {
		obj["stream_options"] = map[string]any{"include_usage": true}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body, false
	}
	rememberRequest(out, h, req)
	return out, true
}

// streamOptionsPresent reports whether the client already asked for usage.
func streamOptionsPresent(body []byte, req conversation) bool {
	var opts struct {
		StreamOptions struct {
			IncludeUsage *bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if json.Unmarshal(body, &opts) != nil {
		return false
	}
	return opts.StreamOptions.IncludeUsage != nil
}

// rememberRequest records a decoded chat request for its accumulator.
func rememberRequest(body []byte, h requestHeaders, req conversation) {
	core := openAIRequestCore{Model: h.Model, Stream: h.Stream, Metadata: h.Metadata, Scan: req.Messages.m.scan}
	if n := len(req.Messages.m.user); n > 0 {
		core.LastUser = string(req.Messages.m.user[n-1])
	}
	if req.Messages.m.haveTool {
		core.Result = string(req.Messages.m.tool)
	}
	decodedRequests.mu.Lock()
	defer decodedRequests.mu.Unlock()
	if decodedRequests.byBody == nil {
		decodedRequests.byBody = make(map[string]openAIRequestCore, decodedRequestLimit)
	}
	if len(decodedRequests.byBody) >= decodedRequestLimit {
		decodedRequests.byBody = make(map[string]openAIRequestCore, decodedRequestLimit)
	}
	decodedRequests.byBody[string(body)] = core
}

// takeDecodedRequest returns and forgets the request recorded for these body
// bytes. A miss never fails the turn: the accumulator scans the body itself.
func takeDecodedRequest(body []byte) (openAIRequestCore, bool) {
	decodedRequests.mu.Lock()
	defer decodedRequests.mu.Unlock()
	core, ok := decodedRequests.byBody[string(body)]
	if ok {
		delete(decodedRequests.byBody, string(body))
	}
	return core, ok
}

// openAIRequestScan scans every user/tool message in a chat or Responses API
// request body. Secrets become fingerprints; repeated identical errors are
// counted per signature.
func openAIRequestScan(body []byte, responses bool) requestScan {
	if responses {
		return openAIResponsesScan(body)
	}
	var req conversation
	if json.Unmarshal(body, &req) != nil {
		return requestScan{}
	}
	return req.Messages.m.scan
}

func openAIResponsesScan(body []byte) requestScan {
	var scan requestScan
	var req struct {
		Input json.RawMessage `json:"input"`
	}
	if json.Unmarshal(body, &req) != nil || len(req.Input) == 0 {
		return scan
	}
	var s string
	if json.Unmarshal(req.Input, &s) == nil {
		scan.addSecrets(s)
		return scan
	}
	var items []struct {
		Type    string          `json:"type"`
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
		Output  json.RawMessage `json:"output"`
	}
	if json.Unmarshal(req.Input, &items) != nil {
		return scan
	}
	for _, item := range items {
		kind := strings.ToLower(strings.TrimSpace(item.Type))
		role := strings.ToLower(strings.TrimSpace(item.Role))
		isToolOutput := strings.HasSuffix(kind, "_call_output") || kind == "function_call_output"
		if role != "user" && role != "tool" && role != "function" && !isToolOutput {
			continue
		}
		text := contentText(item.Content)
		if text == "" {
			text = contentText(item.Output)
		}
		scan.addSecrets(text)
		if (role == "tool" || role == "function" || isToolOutput) && len(matchErrorSignature(text)) > 0 {
			scan.addErrorText(text)
		}
	}
	return scan
}

// ParseOpenAIRequestModel extracts the requested model from a request body.
func ParseOpenAIRequestModel(body []byte) string {
	return readRequestHeaders(body, false).Model
}

type openAIMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// openAIMessages keeps the raw content of the newest user and tool messages.
type openAIMessages struct {
	user []json.RawMessage
	// tool holds the most recent tool message, the newest result.
	tool     json.RawMessage
	haveTool bool
	// scan accumulates secrets and repeated error signatures from every
	// user/tool message in the request history.
	scan requestScan
}

// unmarshalMessages decodes one message per element, which is the only decode
// path measured cheaper than unmarshalling the whole conversation slice.
func decodeMessages(data []byte) (openAIMessages, error) {
	var out openAIMessages
	var list []openAIMessage
	if err := json.Unmarshal(data, &list); err != nil {
		return out, err
	}
	for _, msg := range list {
		role := strings.ToLower(strings.TrimSpace(msg.Role))
		switch role {
		case "user":
			out.user = append(out.user, msg.Content)
			out.scan.addSecrets(contentText(msg.Content))
		case "tool", "function":
			out.tool = msg.Content
			out.haveTool = true
			text := contentText(msg.Content)
			out.scan.addSecrets(text)
			if len(matchErrorSignature(text)) > 0 {
				out.scan.addErrorText(text)
			}
		}
	}
	return out, nil
}

// messageList is the request field that holds the conversation.
type messageList struct{ m openAIMessages }

// UnmarshalJSON decodes the message list element by element.
func (l *messageList) UnmarshalJSON(data []byte) error {
	msgs, err := decodeMessages(data)
	if err != nil {
		return err
	}
	l.m = msgs
	return nil
}

func extractOpenAISessionHint(body []byte) string {
	return sessionHint(readRequestHeaders(body, true).Metadata)
}

func extractOpenAISessionMeta(body []byte) telemetry.SessionMeta {
	return telemetry.ParseSessionMeta(readRequestHeaders(body, true).Metadata)
}

// openAIContent returns the text the agent most recently added: the latest
// user message, or the responses API's string input.
func openAIContent(body []byte) string {
	var req conversation
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	if n := len(req.Messages.m.user); n > 0 {
		return string(req.Messages.m.user[n-1])
	}
	if len(req.Input) > 0 {
		var s string
		if json.Unmarshal(req.Input, &s) == nil {
			return s
		}
		return string(req.Input)
	}
	return ""
}

// openAIErrorSignatures reads the newest tool result of a request body.
func openAIErrorSignatures(body []byte) []string {
	var req conversation
	if json.Unmarshal(body, &req) != nil || !req.Messages.m.haveTool {
		return nil
	}
	return matchErrorSignature(rawText(req.Messages.m.tool))
}

// matchErrorSignature normalizes a tool result that reports a failure.
func matchErrorSignature(text string) []string {
	lower := strings.ToLower(text)
	if strings.Contains(lower, "error") || strings.Contains(lower, "exit status") || strings.Contains(lower, "failed") {
		if sig := NormalizeErrorSignature(text); sig != "" {
			return []string{sig}
		}
	}
	return nil
}
