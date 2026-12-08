package proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func benchShortJSON(payloadBytes int) []byte {
	// A storable payload stays under the 2 KB storable-payload cap.
	payload := strings.Repeat("x", payloadBytes)
	body := []byte(`{"model":"claude-sonnet-4","usage":{"input_tokens":1200,"output_tokens":420},"content":[{"type":"text","text":"` + payload + `"}]}`)
	return body
}

func benchBlocks(n int) []byte {
	blocks := make([]map[string]any, n)
	for i := range blocks {
		blocks[i] = map[string]any{"type": "message", "role": "user", "content": "turn " + strings.Repeat("a", 8)}
	}
	b, err := json.Marshal(map[string]any{"model": "claude-sonnet-4", "stream": true, "messages": blocks})
	if err != nil {
		panic(err)
	}
	return b
}

func benchReport(b *testing.B, req []byte, resp io.ReadCloser) {
	b.SetBytes(int64(len(req)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		acc := newAnthropicAccumulator(req)
		tee := NewSSETee(resp, acc.OnFrame)
		if _, err := io.Copy(io.Discard, tee); err != nil {
			b.Fatal(err)
		}
		_ = acc.Finish(200, 0)
	}
}

func nopCloser(b []byte) io.ReadCloser { return io.NopCloser(bytes.NewReader(b)) }

func BenchmarkCaptureStreamLongPrompt(b *testing.B) {
	benchReport(b, benchBlocks(2000), nopCloser(benchSSE(256)))
}

func BenchmarkCaptureJSONLongPayload(b *testing.B) {
	benchReport(b, benchBlocks(2000), nopCloser(benchShortJSON(1024)))
}

// BenchmarkAccumulatorBuild isolates the per-request decode the proxy does
// before it forwards anything.
func BenchmarkAccumulatorBuild(b *testing.B) {
	req := benchBlocks(2000)
	b.SetBytes(int64(len(req)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = newAnthropicAccumulator(req)
		_ = newOpenAIAccumulator(req, false)
	}
}

// benchWholeRequest mirrors the pre-refactor shape: one decode of the whole
// conversation, used to compare against the leaner per-field decoders.
var benchWholeRequest = newAnthropicAccumulator

type wholeRequestMessages []struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

func benchWholeRequestOld(body []byte) *anthropicAccumulator {
	var req struct {
		Metadata struct {
			UserID string `json:"user_id"`
		} `json:"metadata"`
		Messages wholeRequestMessages `json:"messages"`
	}
	_ = json.Unmarshal(body, &req)
	return nil
}

func BenchmarkWholeRequestDecode(b *testing.B) {
	req := benchBlocks(2000)
	b.SetBytes(int64(len(req)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchWholeRequestOld(req)
	}
}

func benchAnthropicRequest(n int) []byte {
	blocks := make([]map[string]any, n)
	for i := range blocks {
		blocks[i] = map[string]any{"type": "message", "role": "user", "content": "turn " + strings.Repeat("a", 8)}
	}
	b, err := json.Marshal(map[string]any{
		"model":    "claude-sonnet-4",
		"stream":   true,
		"metadata": map[string]any{"user_id": "{\"session_id\":\"bench\",\"pwd\":\"/repo\"}"},
		"messages": blocks,
	})
	if err != nil {
		panic(err)
	}
	return b
}

func BenchmarkAnthropicBuild(b *testing.B) {
	req := benchAnthropicRequest(2000)
	b.SetBytes(int64(len(req)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = newAnthropicAccumulator(req)
	}
}

func BenchmarkOpenAIBuild(b *testing.B) {
	req := benchBlocks(2000)
	b.SetBytes(int64(len(req)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = newOpenAIAccumulator(req, false)
	}
}
