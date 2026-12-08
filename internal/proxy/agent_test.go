package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestServerStampsAgentMetadata(t *testing.T) {
	sse := fixture(t, "anthropic_stream.sse")
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(sse)
	}))
	defer up.Close()

	meta, err := json.Marshal(map[string]any{"session_id": "sess-1", "pwd": "/work/repo/a", "parent": "sess-0"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"model":    "claude-sonnet-4",
		"stream":   true,
		"metadata": map[string]any{"user_id": string(meta)},
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{AnthropicURL: up.URL, AgentKey: "dir:/work/repo/a"})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	resp := postJSON(t, ts.URL, "/v1/messages", string(body))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: %d", resp.StatusCode)
	}
	waitForRecords(t, rec, 1)
	r := rec.all()[0]
	if r.SessionID != "sess-1" {
		t.Fatalf("session = %q", r.SessionID)
	}
	if r.AgentWorkspace != "/work/repo/a" || r.AgentParent != "sess-0" {
		t.Fatalf("agent metadata: workspace=%q parent=%q", r.AgentWorkspace, r.AgentParent)
	}
	if r.AgentKey != "dir:/work/repo/a" {
		t.Fatalf("agent key = %q", r.AgentKey)
	}
}

func TestAnthropicAccumulatorCapturesAgentMetadata(t *testing.T) {
	meta, err := json.Marshal(map[string]any{
		"session_id": "sess-1",
		"pwd":        "/work/repo/a",
		"parent":     "sess-0",
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"model":    "claude-sonnet-4",
		"metadata": map[string]any{"user_id": string(meta)},
		"messages": []any{map[string]any{"role": "user", "content": "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := newAnthropicAccumulator(body).Finish(200, 0)
	if rec.SessionID != "sess-1" {
		t.Fatalf("session = %q", rec.SessionID)
	}
	if rec.AgentWorkspace != "/work/repo/a" {
		t.Fatalf("workspace = %q", rec.AgentWorkspace)
	}
	if rec.AgentParent != "sess-0" {
		t.Fatalf("parent = %q", rec.AgentParent)
	}
}

func TestOpenAIAccumulatorCapturesAgentMetadata(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"model":            "gpt-5",
		"prompt_cache_key": `{"session_id":"sess-2","cwd":"/work/repo/b"}`,
		"messages":         []any{map[string]any{"role": "user", "content": "hi"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := newOpenAIAccumulator(body, false).Finish(200, 0)
	if rec.SessionID != "sess-2" {
		t.Fatalf("session = %q", rec.SessionID)
	}
	if rec.AgentWorkspace != "/work/repo/b" {
		t.Fatalf("workspace = %q", rec.AgentWorkspace)
	}
}
