package proxy

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/mani90/agentguard/internal/telemetry"
)

const openAIStreamBody = `{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"read main.go"}]}`

func TestEnsureStreamOptions(t *testing.T) {
	plain := []byte(`{"model":"gpt-4o"}`)
	if out, changed := EnsureStreamOptions(plain); changed || !bytes.Equal(out, plain) {
		t.Fatal("non-stream request must be untouched")
	}
	out, changed := EnsureStreamOptions([]byte(`{"model":"gpt-4o","stream":true}`))
	if !changed {
		t.Fatal("stream request should be modified")
	}
	var obj map[string]any
	if err := json.Unmarshal(out, &obj); err != nil {
		t.Fatal(err)
	}
	so, _ := obj["stream_options"].(map[string]any)
	if include, _ := so["include_usage"].(bool); !include {
		t.Fatalf("include_usage missing: %s", out)
	}
	existing := []byte(`{"stream":true,"stream_options":{"include_usage":true}}`)
	if _, changed := EnsureStreamOptions(existing); changed {
		t.Fatal("existing option must be preserved")
	}
	if _, changed := EnsureStreamOptions([]byte(`not json`)); changed {
		t.Fatal("invalid JSON must be passed through")
	}
}

func TestOpenAIChatStreamFixture(t *testing.T) {
	acc := newOpenAIAccumulator([]byte(openAIStreamBody), false)
	feedAccumulator(t, fixture(t, "openai_stream.sse"), acc)
	rec := acc.Finish(200, time.Second)
	if rec.Model != "gpt-4o-mini" || !rec.Stream {
		t.Fatalf("meta: %+v", rec)
	}
	if rec.InputTokens != 500 || rec.CacheReadTokens != 1000 || rec.OutputTokens != 50 {
		t.Fatalf("tokens: in=%d cache=%d out=%d", rec.InputTokens, rec.CacheReadTokens, rec.OutputTokens)
	}
	if rec.CostUSD < 0.00017 || rec.CostUSD > 0.00019 {
		t.Fatalf("cost: %v", rec.CostUSD)
	}
	if len(rec.ToolNamesInvoked) != 1 || rec.ToolNamesInvoked[0] != "Read" {
		t.Fatalf("tools: %v", rec.ToolNamesInvoked)
	}
	if len(rec.ToolTargetPaths) != 1 || rec.ToolTargetPaths[0] != telemetry.HashToolPath("main.go") {
		t.Fatalf("paths: %v", rec.ToolTargetPaths)
	}
	if !rec.IsReadOnly {
		t.Fatal("Read should be classified read-only")
	}
}

func TestOpenAIResponsesStreamFixture(t *testing.T) {
	acc := newOpenAIAccumulator([]byte(openAIStreamBody), true)
	feedAccumulator(t, fixture(t, "responses_stream.sse"), acc)
	rec := acc.Finish(200, time.Second)
	if rec.Model != "gpt-5" {
		t.Fatalf("model: %q", rec.Model)
	}
	if rec.InputTokens != 1500 || rec.CacheReadTokens != 500 || rec.OutputTokens != 300 {
		t.Fatalf("tokens: in=%d cache=%d out=%d", rec.InputTokens, rec.CacheReadTokens, rec.OutputTokens)
	}
	if len(rec.ToolNamesInvoked) != 1 || rec.ToolNamesInvoked[0] != "Bash" {
		t.Fatalf("dedupe failed: %v", rec.ToolNamesInvoked)
	}
	if len(rec.ToolTargetPaths) != 1 || rec.ToolTargetPaths[0] != telemetry.HashToolPath("./cmd") {
		t.Fatalf("paths: %v", rec.ToolTargetPaths)
	}
}

func TestOpenAIChatJSONAndError(t *testing.T) {
	req, err := json.Marshal(map[string]any{
		"model": "gpt-4o",
		"messages": []any{
			map[string]any{"role": "user", "content": "edit x.go"},
			map[string]any{"role": "tool", "content": "Error: exit status 2: build failed"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	acc := newOpenAIAccumulator(req, false)
	resp, err := json.Marshal(map[string]any{
		"model": "gpt-4o",
		"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20},
		"choices": []any{map[string]any{"message": map[string]any{"tool_calls": []any{
			map[string]any{"function": map[string]any{"name": "Edit", "arguments": `{"path":"x.go"}`}},
		}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	acc.OnJSON(resp)
	rec := acc.Finish(200, 0)
	if rec.InputTokens != 100 || rec.OutputTokens != 20 {
		t.Fatalf("usage: %+v", rec)
	}
	if rec.CostUSD < 0.00044 || rec.CostUSD > 0.00046 {
		t.Fatalf("cost: %v", rec.CostUSD)
	}
	if len(rec.ToolTargetPaths) != 1 || rec.ToolTargetPaths[0] != telemetry.HashToolPath("x.go") {
		t.Fatalf("paths: %v", rec.ToolTargetPaths)
	}
	if len(rec.ErrorSignatures) != 1 {
		t.Fatalf("errors: %v", rec.ErrorSignatures)
	}
}

func TestOpenAICachedTokensNotDoubleBilled(t *testing.T) {
	acc := newOpenAIAccumulator([]byte(openAIStreamBody), false)
	resp, err := json.Marshal(map[string]any{
		"model": "gpt-4o",
		"usage": map[string]any{
			"prompt_tokens":         1000,
			"completion_tokens":     0,
			"prompt_tokens_details": map[string]any{"cached_tokens": 1000},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	acc.OnJSON(resp)
	rec := acc.Finish(200, 0)
	if rec.InputTokens != 0 || rec.CacheReadTokens != 1000 {
		t.Fatalf("tokens: %+v", rec)
	}
	if rec.CostUSD < 0.0012 || rec.CostUSD > 0.0013 {
		t.Fatalf("cached tokens billed at input rate: %v", rec.CostUSD)
	}
}
