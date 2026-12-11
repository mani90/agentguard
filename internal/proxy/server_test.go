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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

func TestProxyHostRequiresLoopbackAndConfiguredPort(t *testing.T) {
	s := NewServer("127.0.0.1:4000", nil, false)
	for _, tc := range []struct {
		host string
		want bool
	}{
		{"localhost:4000", true},
		{"127.0.0.1:4000", true},
		{"[::1]:4000", true},
		{"localhost:4001", false},
		{"evil.example:4000", false},
	} {
		if got := s.validProxyHost(tc.host); got != tc.want {
			t.Errorf("validProxyHost(%q) = %t, want %t", tc.host, got, tc.want)
		}
	}
}

func TestProxyRejectsUntrustedHostAndOrigin(t *testing.T) {
	var upstreamHits atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"claude-sonnet-4","usage":{"input_tokens":1},"content":[]}`)
	}))
	defer up.Close()

	s := NewServerWithOptions("127.0.0.1:0", nil, false, Options{AnthropicURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	for _, tc := range []struct {
		name   string
		host   string
		origin string
	}{
		{name: "untrusted host", host: "evil.example"},
		{name: "untrusted origin", host: strings.TrimPrefix(ts.URL, "http://"), origin: "https://evil.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4","messages":[]}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Host = tc.host
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", resp.StatusCode)
			}
		})
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("untrusted requests reached upstream %d times", upstreamHits.Load())
	}

	resp := postJSON(t, ts.URL, "/v1/messages", `{"model":"claude-sonnet-4","messages":[]}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("loopback request status = %d, want 200", resp.StatusCode)
	}
	if upstreamHits.Load() != 1 {
		t.Fatalf("loopback request reached upstream %d times, want 1", upstreamHits.Load())
	}
}

func TestStoredErrorSignatureContainsNoSecretOrPrivatePath(t *testing.T) {
	const fakeToken = "ghp_abcdefghijklmnopqrstuvwxyz1234567890"
	const privatePath = "/Users/mani/private/customer/config.yaml"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"claude-sonnet-4","content":[]}`)
	}))
	defer up.Close()

	path := filepath.Join(t.TempDir(), "validation.jsonl")
	rec, err := validate.NewRecorder(path)
	if err != nil {
		t.Fatal(err)
	}
	confirmed := &chanRecorder{real: rec, ch: make(chan telemetry.TurnRecord, 1)}
	s := NewServerWithOptions("127.0.0.1:0", confirmed, false, Options{AnthropicURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	body := `{"model":"claude-sonnet-4","messages":[{"role":"user","content":[{"type":"tool_result","is_error":true,"content":"failed with ` + fakeToken + ` at ` + privatePath + `"}]}]}`
	resp := postJSON(t, ts.URL, "/v1/messages", body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy status = %d", resp.StatusCode)
	}
	select {
	case <-confirmed.ch:
	case <-time.After(2 * time.Second):
		t.Fatal("sanitized record was not enqueued")
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{fakeToken, privatePath, "mani", "customer"} {
		if strings.Contains(string(stored), secret) {
			t.Fatalf("JSONL retained %q: %s", secret, stored)
		}
	}
	var record telemetry.TurnRecord
	if err := json.Unmarshal(bytes.TrimSpace(stored), &record); err != nil {
		t.Fatal(err)
	}
	if len(record.ErrorSignatures) != 1 || len(record.ErrorSignatureHashes) != 1 {
		t.Fatalf("expected redacted signature and stable hash: %+v", record)
	}
	if !strings.Contains(record.ErrorSignatures[0], "<redacted:github_token>") || !strings.Contains(record.ErrorSignatures[0], "<redacted:home_path>") {
		t.Fatalf("expected named redactions, got %q", record.ErrorSignatures[0])
	}
}

func TestNonLoopbackProxyRequiresToken(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"claude-sonnet-4","content":[]}`)
	}))
	defer up.Close()

	s := NewServerWithOptions("127.0.0.1:0", nil, false, Options{
		AnthropicURL:     up.URL,
		ControlToken:     "secret-token",
		AllowNonLoopback: true,
	})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	for _, token := range []string{"", "secret-token"} {
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4","messages":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("X-Agentguard-Token", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		want := http.StatusUnauthorized
		if token != "" {
			want = http.StatusOK
		}
		if resp.StatusCode != want {
			t.Fatalf("token %q: status = %d, want %d", token, resp.StatusCode, want)
		}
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

func TestServerRunNonLoopbackRequiresToken(t *testing.T) {
	s := NewServerWithOptions("0.0.0.0:0", nil, false, Options{AllowNonLoopback: true})
	if err := s.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "requires a proxy authentication token") {
		t.Fatalf("Run error = %v, want missing proxy authentication token", err)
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
