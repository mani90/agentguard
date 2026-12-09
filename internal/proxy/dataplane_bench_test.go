package proxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// These benchmarks measure the data-plane cost of the proxy: the same client
// talks to the upstream directly and then through the reverse proxy. The
// difference is what the Phase 1 success criterion "< 1 ms added latency"
// bounds.

func benchSSE(n int) []byte {
	var b strings.Builder
	b.WriteString("event: message_start\n")
	b.WriteString(`data: {"type":"message_start","message":{"model":"claude-sonnet-4","usage":{"input_tokens":1200,"cache_read_input_tokens":80000}}}`)
	b.WriteString("\n\nevent: content_block_delta\n")
	b.WriteString(`data: {"type":"content_block_delta","delta":{"type":"text_delta","text":"`)
	b.WriteString(strings.Repeat("streamed output token ", n))
	b.WriteString(`"}}`)
	b.WriteString("\n\nevent: message_delta\n")
	b.WriteString(`data: {"type":"message_delta","usage":{"output_tokens":420}}`)
	b.WriteString("\n\n")
	return []byte(b.String())
}

func benchRequest(n int) []byte {
	return []byte(`{"model":"claude-sonnet-4","stream":true,"metadata":{"session_id":"bench"},"messages":[{"role":"user","content":"` + strings.Repeat("x", n) + `"}]}`)
}

func benchUpstream(sse []byte) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(sse)
	}))
}

func benchThrough(b *testing.B, url string, body []byte) {
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		resp, err := http.Post(url+"/v1/messages", "application/json", bytes.NewReader(body))
		if err != nil {
			b.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			b.Fatalf("status %d", resp.StatusCode)
		}
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			b.Fatal(err)
		}
		_ = resp.Body.Close()
	}
}

func benchPair(b *testing.B, body []byte) {
	sse := benchSSE(256)
	direct := benchUpstream(sse)
	defer direct.Close()
	var up *httptest.Server
	proxied := httptest.NewServer(NewServerWithOptions("127.0.0.1:0", nil, false, Options{AnthropicURL: direct.URL}).Handler())
	defer proxied.Close()
	up = direct
	b.Run("direct", func(b *testing.B) { benchThrough(b, up.URL, body) })
	b.Run("proxy", func(b *testing.B) { benchThrough(b, proxied.URL, body) })
}

func BenchmarkDataPlane1K(b *testing.B)   { benchPair(b, benchRequest(1<<10)) }
func BenchmarkDataPlane64K(b *testing.B)  { benchPair(b, benchRequest(64<<10)) }
func BenchmarkDataPlane256K(b *testing.B) { benchPair(b, benchRequest(256<<10)) }

// BenchmarkCaptureTurn measures the per-turn analysis the proxy runs while the
// response streams, which is capture cost rather than client-visible latency.
func BenchmarkCaptureTurn(b *testing.B) {
	sse := benchSSE(256)
	req := []byte(`{"model":"claude-sonnet-4","stream":true,"metadata":{"session_id":"bench"},"messages":[{"role":"user","content":"deploy with ANTHROPIC_API_KEY=sk-ant-` + strings.Repeat("a", 40) + ` now"}]}`)
	var frames []SSEFrame
	tee := NewSSETee(io.NopCloser(bytes.NewReader(sse)), func(f SSEFrame) { frames = append(frames, f) })
	if _, err := io.Copy(io.Discard, tee); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		acc := newAnthropicAccumulator(req)
		for _, f := range frames {
			acc.OnFrame(f)
		}
		_ = acc.Finish(200, 0)
	}
}
