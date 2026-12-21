package proxy

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mani90/agentguard/internal/telemetry"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("../../testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func feedAccumulator(t *testing.T, data []byte, acc turnAccumulator) {
	t.Helper()
	tee := NewSSETee(&chunkReader{chunks: [][]byte{data}}, acc.OnFrame)
	if _, err := io.Copy(io.Discard, tee); err != nil {
		t.Fatal(err)
	}
	if err := tee.Close(); err != nil {
		t.Fatal(err)
	}
}

func jsonFrame(t *testing.T, v any) SSEFrame {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return SSEFrame{Data: string(b)}
}

const anthropicStreamBody = `{"model":"claude-sonnet-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`

func TestExtractSessionHintFromSerializedUserID(t *testing.T) {
	cases := []struct{ name, userID, want string }{
		{name: "quoted object fragment", userID: `session_id":"457edf8c-8db2-47f8-a56b-b856b49e7658"}`, want: "457edf8c-8db2-47f8-a56b-b856b49e7658"},
		{name: "with preceding metadata", userID: `{"other":1,"session_id":"session_abc123"}`, want: "session_abc123"},
		{name: "normal session hint", userID: "session_abc123", want: "session_abc123"},
		{name: "opaque user id", userID: "user-42", want: "user-42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]any{"metadata": map[string]any{"user_id": tc.userID}})
			if err != nil {
				t.Fatal(err)
			}
			if got := sessionHint(extractSessionMeta(body).Raw); got != tc.want {
				t.Fatalf("session hint = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestAnthropicFixtureStream(t *testing.T) {
	acc := newAnthropicAccumulator([]byte(anthropicStreamBody))
	feedAccumulator(t, fixture(t, "anthropic_stream.sse"), acc)
	rec := acc.Finish(200, time.Second)
	if rec.Model != "claude-sonnet-4" {
		t.Fatalf("model: %q", rec.Model)
	}
	if !rec.Stream {
		t.Fatal("expected stream=true")
	}
	if rec.InputTokens != 100 || rec.OutputTokens != 5 {
		t.Fatalf("tokens: in=%d out=%d", rec.InputTokens, rec.OutputTokens)
	}
	if rec.CostUSD < 0.00037 || rec.CostUSD > 0.00038 {
		t.Fatalf("cost: %v", rec.CostUSD)
	}
}

func TestAnthropicUsageMergeDoesNotZeroInput(t *testing.T) {
	acc := newAnthropicAccumulator([]byte(anthropicStreamBody))
	acc.OnFrame(jsonFrame(t, map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"model": "claude-sonnet-4",
			"usage": map[string]any{"input_tokens": 100, "cache_read_input_tokens": 20, "cache_creation_input_tokens": 5, "output_tokens": 0},
		},
	}))
	acc.OnFrame(jsonFrame(t, map[string]any{"type": "message_delta", "usage": map[string]any{"output_tokens": 42}}))
	rec := acc.Finish(200, time.Millisecond)
	if rec.InputTokens != 100 || rec.CacheReadTokens != 20 || rec.CacheWriteTokens != 5 || rec.OutputTokens != 42 {
		t.Fatalf("usage merge failed: %+v", rec)
	}
}

func TestAnthropicStreamingToolPath(t *testing.T) {
	acc := newAnthropicAccumulator([]byte(anthropicStreamBody))
	acc.OnFrame(jsonFrame(t, map[string]any{"type": "message_start", "message": map[string]any{"usage": map[string]any{"input_tokens": 10}}}))
	acc.OnFrame(jsonFrame(t, map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{}}}))
	acc.OnFrame(jsonFrame(t, map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": `{"command":"ls","path":`}}))
	acc.OnFrame(jsonFrame(t, map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "input_json_delta", "partial_json": `"pkg/main.go"}`}}))
	acc.OnFrame(jsonFrame(t, map[string]any{"type": "content_block_stop", "index": 0}))
	acc.OnFrame(jsonFrame(t, map[string]any{"type": "message_delta", "usage": map[string]any{"output_tokens": 9}}))
	rec := acc.Finish(200, time.Millisecond)
	if len(rec.ToolNamesInvoked) != 1 || rec.ToolNamesInvoked[0] != "Bash" {
		t.Fatalf("tools: %v", rec.ToolNamesInvoked)
	}
	if len(rec.ToolTargetPaths) != 1 || rec.ToolTargetPaths[0] != telemetry.HashToolPath("pkg/main.go") {
		t.Fatalf("paths: %v", rec.ToolTargetPaths)
	}
}

func TestAnthropicSecretsAndErrors(t *testing.T) {
	req, err := json.Marshal(map[string]any{
		"model": "claude-sonnet-4",
		"messages": []any{
			map[string]any{"role": "user", "content": "first turn mentions .env"},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "is_error": true, "content": []any{
					map[string]any{"type": "text", "text": "exit status 1: undefined: Foo"},
				}},
				map[string]any{"type": "text", "text": "token sk-ant-abcdefghijklmnopqrstuvwxyz here"},
			}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	acc := newAnthropicAccumulator(req)
	rec := acc.Finish(200, 0)
	if rec.SecretPatternHits["anthropic_key"] != 1 {
		t.Fatalf("anthropic key not counted: %v", rec.SecretPatternHits)
	}
	if rec.SecretPatternHits["env_file"] != 1 {
		t.Fatalf("history was not scanned for secrets: %v", rec.SecretPatternHits)
	}
	if len(rec.ErrorSignatures) != 1 || !strings.Contains(rec.ErrorSignatures[0], "undefined: foo") {
		t.Fatalf("error signatures: %v", rec.ErrorSignatures)
	}
}

func TestAnthropicJSONResponse(t *testing.T) {
	acc := newAnthropicAccumulator([]byte(anthropicStreamBody))
	resp, err := json.Marshal(map[string]any{
		"model": "claude-sonnet-4",
		"usage": map[string]any{"input_tokens": 30, "output_tokens": 7, "cache_read_input_tokens": 10},
		"content": []any{
			map[string]any{"type": "tool_use", "name": "Edit", "input": map[string]any{"path": "main.go"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	acc.OnJSON(resp)
	rec := acc.Finish(200, 0)
	if rec.InputTokens != 30 || rec.OutputTokens != 7 || rec.CacheReadTokens != 10 {
		t.Fatalf("usage: %+v", rec)
	}
	if len(rec.ToolTargetPaths) != 1 || rec.ToolTargetPaths[0] != telemetry.HashToolPath("main.go") {
		t.Fatalf("paths: %v", rec.ToolTargetPaths)
	}
}
