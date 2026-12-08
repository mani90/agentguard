package proxy

import (
	"encoding/json"
	"net/http"
	"strings"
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
	return &openaiAccumulator{
		meta: turnMeta{
			provider:       "openai",
			model:          ParseOpenAIRequestModel(body),
			sessionID:      extractOpenAISessionHint(body),
			agentWorkspace: extractOpenAISessionMeta(body).Workspace,
			agentParent:    extractOpenAISessionMeta(body).Parent,
			stream:         isStreamRequest(body),
			secretHits:     ScanSecrets(lastOpenAIUserContent(body)),
			errSigs:        extractOpenAIErrorSignatures(body),
		},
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

// EnsureStreamOptions adds include_usage only for streaming chat requests.
func EnsureStreamOptions(body []byte) ([]byte, bool) {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return body, false
	}
	if stream, _ := obj["stream"].(bool); !stream {
		return body, false
	}
	if so, ok := obj["stream_options"].(map[string]any); ok {
		if _, exists := so["include_usage"]; exists {
			return body, false
		}
		so["include_usage"] = true
	} else {
		obj["stream_options"] = map[string]any{"include_usage": true}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return body, false
	}
	return out, true
}

// ParseOpenAIRequestModel extracts the requested model from a request body.
func ParseOpenAIRequestModel(body []byte) string {
	var req struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &req)
	return strings.TrimSpace(req.Model)
}

type openAIRequest struct {
	Model          string          `json:"model"`
	Stream         bool            `json:"stream"`
	PromptCacheKey string          `json:"prompt_cache_key"`
	User           string          `json:"user"`
	Messages       []openAIMessage `json:"messages"`
	Input          json.RawMessage `json:"input"`
}

type openAIMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func extractOpenAISessionHint(body []byte) string {
	var req openAIRequest
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	if v := strings.TrimSpace(req.PromptCacheKey); v != "" {
		if meta := telemetry.ParseSessionMeta(v); meta.ID != "" {
			return meta.ID
		}
		return v
	}
	if v := strings.TrimSpace(req.User); v != "" {
		if meta := telemetry.ParseSessionMeta(v); meta.ID != "" {
			return meta.ID
		}
		return v
	}
	return ""
}

func extractOpenAISessionMeta(body []byte) telemetry.SessionMeta {
	var req openAIRequest
	if json.Unmarshal(body, &req) != nil {
		return telemetry.SessionMeta{}
	}
	if v := strings.TrimSpace(req.PromptCacheKey); v != "" {
		return telemetry.ParseSessionMeta(v)
	}
	return telemetry.ParseSessionMeta(req.User)
}

func lastOpenAIUserContent(body []byte) string {
	var req openAIRequest
	if json.Unmarshal(body, &req) != nil {
		return ""
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == "user" {
			return string(req.Messages[i].Content)
		}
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

func extractOpenAIErrorSignatures(body []byte) []string {
	var req openAIRequest
	if json.Unmarshal(body, &req) != nil {
		return nil
	}
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role != "tool" {
			continue
		}
		text := rawText(m.Content)
		lower := strings.ToLower(text)
		if strings.Contains(lower, "error") || strings.Contains(lower, "exit status") || strings.Contains(lower, "failed") {
			if sig := NormalizeErrorSignature(text); sig != "" {
				return []string{sig}
			}
		}
	}
	return nil
}
