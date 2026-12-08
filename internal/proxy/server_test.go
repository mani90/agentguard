package proxy

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mani90/agentguard/internal/control"
	"github.com/mani90/agentguard/internal/telemetry"
	"github.com/mani90/agentguard/internal/validate"
)

type memRecorder struct {
	mu   sync.Mutex
	recs []telemetry.TurnRecord
}

func (m *memRecorder) Record(r telemetry.TurnRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recs = append(m.recs, r)
	return nil
}

func (m *memRecorder) all() []telemetry.TurnRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]telemetry.TurnRecord(nil), m.recs...)
}

func waitForRecords(t *testing.T, rec *memRecorder, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(rec.all()) >= n {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d records (got %d)", n, len(rec.all()))
}

func postJSON(t *testing.T, url, path, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+path, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp
}

func TestServerAnthropicStream(t *testing.T) {
	sse := fixture(t, "anthropic_stream.sse")
	var gotBody []byte
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(sse)
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{AnthropicURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	body := `{"model":"claude-sonnet-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	resp := postJSON(t, ts.URL, "/v1/messages", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	waitForRecords(t, rec, 1)
	r := rec.all()[0]
	if r.Model != "claude-sonnet-4" || !r.Stream || r.StatusCode != 200 {
		t.Fatalf("meta: %+v", r)
	}
	if r.InputTokens != 100 || r.OutputTokens != 5 || r.CostUSD <= 0 {
		t.Fatalf("usage: %+v", r)
	}
	if !bytes.Equal(gotBody, []byte(body)) {
		t.Fatalf("body altered: %s", gotBody)
	}
}

func TestServerOpenAIStreamInjectsUsage(t *testing.T) {
	sse := fixture(t, "openai_stream.sse")
	var captured map[string]any
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &captured)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(sse)
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{OpenAIURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	body := `{"model":"gpt-4o-mini","stream":true,"messages":[{"role":"user","content":"read main.go"}]}`
	postJSON(t, ts.URL, "/v1/chat/completions", body)
	waitForRecords(t, rec, 1)
	r := rec.all()[0]
	if r.Model != "gpt-4o-mini" || r.InputTokens != 500 || r.CacheReadTokens != 1000 || r.OutputTokens != 50 {
		t.Fatalf("record: %+v", r)
	}
	so, _ := captured["stream_options"].(map[string]any)
	if inc, _ := so["include_usage"].(bool); !inc {
		t.Fatalf("include_usage not injected: %+v", captured)
	}
}

func TestServerUsesOmniRouteSSETelemetryComments(t *testing.T) {
	body := []byte("data: {\"type\":\"message_start\",\"message\":{\"model\":\"alias\",\"usage\":{\"input_tokens\":1000}}}\n\n" +
		": x-omniroute-model=private/nvidia/nemotron-route\n" +
		": x-omniroute-response-cost=0.0000123400\n\n")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(body)
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{AnthropicURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	postJSON(t, ts.URL, "/v1/messages", `{"model":"alias","stream":true,"messages":[]}`)
	waitForRecords(t, rec, 1)
	turn := rec.all()[0]
	if turn.Model != "private/nvidia/nemotron-route" || turn.CostUSD != 0.00001234 || turn.CostSource != "upstream" {
		t.Fatalf("OmniRoute SSE telemetry not recorded: %+v", turn)
	}
	card := validate.AnalyzeTurns(rec.all())
	if card.UpstreamCostTurns != 1 || len(card.UnknownModels) != 0 {
		t.Fatalf("gateway price should resolve this routed model: %+v", card)
	}
}

func TestServerUsesOmniRouteReportedCostForUnknownModel(t *testing.T) {
	const reportedCost = 0.12345678
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-OmniRoute-Response-Cost", "0.1234567800")
		_, _ = io.WriteString(w, `{"model":"private/nvidia/unlisted-model","usage":{"input_tokens":1000,"output_tokens":50},"content":[]}`)
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{AnthropicURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	postJSON(t, ts.URL, "/v1/messages", `{"model":"nvidia/unlisted-model","messages":[]}`)
	waitForRecords(t, rec, 1)
	turn := rec.all()[0]
	if turn.CostUSD != reportedCost || turn.CostSource != "upstream" {
		t.Fatalf("expected upstream cost %v, got cost=%v source=%q", reportedCost, turn.CostUSD, turn.CostSource)
	}
	card := validate.AnalyzeTurns(rec.all())
	if card.UpstreamCostTurns != 1 || len(card.UnknownModels) != 0 {
		t.Fatalf("gateway price should resolve this alias for reporting: %+v", card)
	}
}

func TestServerGzipJSONResponse(t *testing.T) {
	var sawGzip bool
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawGzip = strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write([]byte(`{"model":"gpt-4o","usage":{"prompt_tokens":100,"completion_tokens":20},"choices":[]}`))
		_ = zw.Close()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(buf.Bytes())
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{OpenAIURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	postJSON(t, ts.URL, "/v1/chat/completions", `{"model":"gpt-4o"}`)
	waitForRecords(t, rec, 1)
	r := rec.all()[0]
	if !sawGzip {
		t.Fatal("transport did not negotiate gzip; decompression path untested")
	}
	if r.InputTokens != 100 || r.OutputTokens != 20 {
		t.Fatalf("gzip body not parsed: %+v", r)
	}
}

func TestServerUnknownPath(t *testing.T) {
	rec := &memRecorder{}
	s := NewServer("127.0.0.1:0", rec, false)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/v1/embeddings")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(rec.all()); n != 0 {
		t.Fatalf("unknown path recorded: %d", n)
	}
}

func TestServerCountTokensNotRecorded(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"input_tokens":12}`)
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{AnthropicURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp := postJSON(t, ts.URL, "/v1/messages/count_tokens", `{"model":"claude-sonnet-4","messages":[]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(rec.all()); n != 0 {
		t.Fatalf("count_tokens recorded: %d", n)
	}
}

func TestServerHealth(t *testing.T) {
	s := NewServer("127.0.0.1:0", nil, false)
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != "ok\n" {
		t.Fatalf("healthz: %d %q", resp.StatusCode, b)
	}
	resp, err = http.Get(ts.URL + "/v1/health")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"status":"ok"`) {
		t.Fatalf("v1 health: %d %q", resp.StatusCode, b)
	}
}

func TestServerBodyTooLarge(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{AnthropicURL: up.URL, MaxBodyBytes: 16})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp := postJSON(t, ts.URL, "/v1/messages", strings.Repeat("x", 128))
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(rec.all()); n != 0 {
		t.Fatalf("oversized request recorded: %d", n)
	}
}

func TestServerConcurrentUniqueRecords(t *testing.T) {
	const n = 40
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"gpt-4o","usage":{"prompt_tokens":100,"completion_tokens":10},"choices":[]}`)
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{OpenAIURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"model":"gpt-4o","metadata":{"id":%d}}`, i)
			resp := postJSON(t, ts.URL, "/v1/chat/completions", body)
			if resp.StatusCode != 200 {
				t.Errorf("request %d: %d", i, resp.StatusCode)
			}
		}(i)
	}
	wg.Wait()
	waitForRecords(t, rec, n)
	recs := rec.all()
	if len(recs) != n {
		t.Fatalf("records: %d", len(recs))
	}
	var total int
	for _, r := range recs {
		if r.StatusCode != 200 {
			t.Fatalf("status: %+v", r)
		}
		total += r.InputTokens
	}
	if total != n*100 {
		t.Fatalf("tokens: %d", total)
	}
}

func TestServerRunShutdown(t *testing.T) {
	s := NewServer("127.0.0.1:0", nil, false)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not shut down")
	}
}

func TestServerRunBadAddr(t *testing.T) {
	s := NewServer("not an address", nil, false)
	if err := s.Run(context.Background()); err == nil {
		t.Fatal("bad listen address must fail")
	}
}

func TestServerRecorderEndToEnd(t *testing.T) {
	sse := fixture(t, "anthropic_stream.sse")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write(sse)
	}))
	defer up.Close()

	path := filepath.Join(t.TempDir(), "validation.jsonl")
	real, err := validate.NewRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	cr := &chanRecorder{real: real, ch: make(chan telemetry.TurnRecord, 1)}
	s := NewServerWithOptions("127.0.0.1:0", cr, false, Options{AnthropicURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	body := `{"model":"claude-sonnet-4","stream":true,"messages":[{"role":"user","content":"hi"}]}`
	postJSON(t, ts.URL, "/v1/messages", body)
	select {
	case <-cr.ch:
	case <-time.After(2 * time.Second):
		t.Fatal("record not delivered")
	}
	if err := real.Close(); err != nil {
		t.Fatal(err)
	}
	card, err := validate.AnalyzeFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if card.TotalTurns != 1 || card.InputTokens != 100 || card.OutputTokens != 5 {
		t.Fatalf("scorecard: %+v", card)
	}
}

type chanRecorder struct {
	real *validate.Recorder
	ch   chan telemetry.TurnRecord
}

func (c *chanRecorder) Record(r telemetry.TurnRecord) error {
	if err := c.real.Record(r); err != nil {
		return err
	}
	c.ch <- r
	return nil
}

func TestControlCancelsActiveStream(t *testing.T) {
	started := make(chan struct{})
	stopped := make(chan struct{})
	var startOnce sync.Once
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		startOnce.Do(func() { close(started) })
		<-r.Context().Done()
		close(stopped)
	}))
	defer up.Close()

	reg := control.NewRegistry()
	s := NewServerWithOptions("127.0.0.1:0", nil, false, Options{
		AnthropicURL: up.URL,
		Control:      reg,
		ControlToken: "test-token",
	})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	body, err := json.Marshal(map[string]any{
		"model":  "claude-sonnet-4",
		"stream": true,
		"metadata": map[string]any{
			"user_id": "{\"session_id\":\"sess-control\"}",
		},
		"messages": []map[string]any{{"role": "user", "content": "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	requestDone := make(chan struct{})
	go func() {
		defer close(requestDone)
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/messages", bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream stream did not start")
	}

	client, err := control.NewClient(ts.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		active, err := client.Active(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(active) == 1 {
			if active[0].SessionID != "sess-control" {
				t.Fatalf("session = %q", active[0].SessionID)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("request did not appear in the control registry")
		}
		time.Sleep(5 * time.Millisecond)
	}

	cancelled, err := client.Cancel(context.Background(), "sess-control")
	if err != nil {
		t.Fatal(err)
	}
	if cancelled != 1 {
		t.Fatalf("cancelled = %d, want 1", cancelled)
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream context was not cancelled")
	}
	select {
	case <-requestDone:
	case <-time.After(2 * time.Second):
		t.Fatal("downstream request did not finish")
	}
}
