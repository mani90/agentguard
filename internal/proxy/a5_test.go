package proxy

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func anthropicA5Body(t *testing.T, session string, extraError bool) []byte {
	t.Helper()
	secretA := "sk-ant-aaaaaaaaaaaaaaaaaaaaaaaa"
	secretB := "sk-ant-bbbbbbbbbbbbbbbbbbbbbbbb"
	github := "ghp_abcdefghijklmnopqrstuvwxyz123456"
	history := []any{
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "old token " + secretA + " repeated " + secretA},
			map[string]any{"type": "tool_result", "tool_use_id": "t1", "is_error": true, "content": "Error: build failed"},
			map[string]any{"type": "tool_result", "tool_use_id": "t2", "is_error": true, "content": "Error: build failed"},
		}},
		map[string]any{"role": "assistant", "content": "trying again"},
		map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "repeat " + secretA + " new " + secretB + " " + github},
			map[string]any{"type": "tool_result", "tool_use_id": "t3", "is_error": true, "content": "Error: build failed"},
		}},
	}
	if extraError {
		history = append(history, map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "text", "text": "repeat " + secretA},
			map[string]any{"type": "tool_result", "tool_use_id": "t4", "is_error": true, "content": "Error: build failed"},
		}})
	}
	body, err := json.Marshal(map[string]any{
		"model":    "claude-sonnet-4",
		"metadata": map[string]any{"user_id": "session_" + session},
		"messages": history,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestAnthropicA5ScansHistoryDedupesSecretsAndCountsErrors(t *testing.T) {
	tracker := newSessionTracker()
	first := newAnthropicAccumulatorWithTracker(anthropicA5Body(t, "a5", false), tracker).Finish(200, time.Millisecond)
	if first.SecretPatternHits["anthropic_key"] != 2 || first.SecretPatternHits["github_token"] != 1 {
		t.Fatalf("expected two distinct anthropic keys and one github token once each, got %v", first.SecretPatternHits)
	}
	if len(first.ErrorSignatures) != 1 || first.ErrorSignatureHashes == nil || len(first.ErrorSignatureHashes) != 1 {
		t.Fatalf("repeated errors must share one signature/hash: %+v", first.ErrorSignatures)
	}
	if first.ErrorSignatureOccurrences[first.ErrorSignatures[0]] != 3 {
		t.Fatalf("expected 3 occurrences of the repeated error, got %v", first.ErrorSignatureOccurrences)
	}

	// Replaying the same request history in the same session must not inflate
	// either secret exposure or error occurrences.
	replay := newAnthropicAccumulatorWithTracker(anthropicA5Body(t, "a5", false), tracker).Finish(200, time.Millisecond)
	if len(replay.SecretPatternHits) != 0 {
		t.Fatalf("repeated session history counted secrets again: %v", replay.SecretPatternHits)
	}
	if len(replay.ErrorSignatures) != 0 || len(replay.ErrorSignatureOccurrences) != 0 {
		t.Fatalf("repeated session history counted errors again: %v %v", replay.ErrorSignatures, replay.ErrorSignatureOccurrences)
	}

	// One genuinely new repeated error occurrence is reported as one new
	// occurrence; already-seen secrets stay deduped.
	next := newAnthropicAccumulatorWithTracker(anthropicA5Body(t, "a5", true), tracker).Finish(200, time.Millisecond)
	if len(next.SecretPatternHits) != 0 {
		t.Fatalf("known secrets reported again: %v", next.SecretPatternHits)
	}
	if len(next.ErrorSignatures) != 1 || next.ErrorSignatureOccurrences[next.ErrorSignatures[0]] != 1 {
		t.Fatalf("expected one new error occurrence, got %v %v", next.ErrorSignatures, next.ErrorSignatureOccurrences)
	}

	// Another session starts with its own first-seen state.
	other := newAnthropicAccumulatorWithTracker(anthropicA5Body(t, "other", false), tracker).Finish(200, time.Millisecond)
	if other.SecretPatternHits["anthropic_key"] != 2 || other.ErrorSignatureOccurrences[other.ErrorSignatures[0]] != 3 {
		t.Fatalf("session isolation failed: %v %v", other.SecretPatternHits, other.ErrorSignatureOccurrences)
	}

	encoded, _ := json.Marshal([]any{first, replay, next, other})
	for _, secret := range []string{"sk-ant-aaaaaaaaaaaaaaaaaaaaaaaa", "sk-ant-bbbbbbbbbbbbbbbbbbbbbbbb", "ghp_abcdefghijklmnopqrstuvwxyz123456"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("raw secret retained in record JSON: %s", encoded)
		}
	}
}

func TestServerA5DedupesAcrossRequestsWithSession(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"claude-sonnet-4","content":[],"usage":{"input_tokens":10,"output_tokens":2}}`))
	}))
	defer up.Close()

	rec := &memRecorder{}
	s := NewServerWithOptions("127.0.0.1:0", rec, false, Options{AnthropicURL: up.URL})
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	bodyA := string(anthropicA5Body(t, "a5", false))
	for i := 0; i < 2; i++ {
		resp := postJSON(t, ts.URL, "/v1/messages", bodyA)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("request %d status = %d", i, resp.StatusCode)
		}
	}
	bodyB := string(anthropicA5Body(t, "b5", false))
	if resp := postJSON(t, ts.URL, "/v1/messages", bodyB); resp.StatusCode != http.StatusOK {
		t.Fatalf("other session status = %d", resp.StatusCode)
	}
	waitForRecords(t, rec, 3)
	got := rec.all()
	if got[0].SecretPatternHits["anthropic_key"] != 2 || got[0].SecretPatternHits["github_token"] != 1 {
		t.Fatalf("first request hits: %v", got[0].SecretPatternHits)
	}
	if got[0].ErrorSignatureOccurrences[got[0].ErrorSignatures[0]] != 3 {
		t.Fatalf("first request errors: %v %v", got[0].ErrorSignatures, got[0].ErrorSignatureOccurrences)
	}
	if len(got[1].SecretPatternHits) != 0 || len(got[1].ErrorSignatures) != 0 {
		t.Fatalf("replayed history not deduped: hits=%v errs=%v", got[1].SecretPatternHits, got[1].ErrorSignatures)
	}
	if got[2].SecretPatternHits["anthropic_key"] != 2 || got[2].ErrorSignatureOccurrences[got[2].ErrorSignatures[0]] != 3 {
		t.Fatalf("other session state leaked: hits=%v errs=%v", got[2].SecretPatternHits, got[2].ErrorSignatureOccurrences)
	}
}

func TestOpenAIA5ScansChatAndResponsesHistory(t *testing.T) {
	tracker := newSessionTracker()
	secret := "ghp_abcdefghijklmnopqrstuvwxyz123456"
	chat, err := json.Marshal(map[string]any{
		"model":    "gpt-4o",
		"metadata": map[string]any{"user_id": "session_chat_a5"},
		"messages": []any{
			map[string]any{"role": "user", "content": "older token " + secret},
			map[string]any{"role": "tool", "content": "Error: exit status 2: build failed"},
			map[string]any{"role": "tool", "content": "Error: exit status 2: build failed"},
			map[string]any{"role": "user", "content": "repeated " + secret + " continue"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	first := newOpenAIAccumulatorWithTracker(chat, false, tracker).Finish(200, time.Millisecond)
	if first.SecretPatternHits["github_token"] != 1 {
		t.Fatalf("chat history secret scan failed: %v", first.SecretPatternHits)
	}
	if len(first.ErrorSignatures) != 1 || first.ErrorSignatureOccurrences[first.ErrorSignatures[0]] != 2 {
		t.Fatalf("chat repeated errors: %v %v", first.ErrorSignatures, first.ErrorSignatureOccurrences)
	}
	replay := newOpenAIAccumulatorWithTracker(chat, false, tracker).Finish(200, time.Millisecond)
	if len(replay.SecretPatternHits) != 0 || len(replay.ErrorSignatures) != 0 {
		t.Fatalf("chat replay not deduped: %v %v", replay.SecretPatternHits, replay.ErrorSignatures)
	}

	respBody, err := json.Marshal(map[string]any{
		"model":    "gpt-5",
		"metadata": map[string]any{"user_id": "session_resp_a5"},
		"input": []any{
			map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "old " + secret}}},
			map[string]any{"type": "function_call_output", "call_id": "c1", "output": "Error: failed"},
			map[string]any{"type": "function_call_output", "call_id": "c2", "output": "Error: failed"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	firstResp := newOpenAIAccumulatorWithTracker(respBody, true, tracker).Finish(200, time.Millisecond)
	if firstResp.SecretPatternHits["github_token"] != 1 {
		t.Fatalf("responses history secret scan failed: %v", firstResp.SecretPatternHits)
	}
	if len(firstResp.ErrorSignatures) != 1 || firstResp.ErrorSignatureOccurrences[firstResp.ErrorSignatures[0]] != 2 {
		t.Fatalf("responses repeated errors: %v %v", firstResp.ErrorSignatures, firstResp.ErrorSignatureOccurrences)
	}
	replayResp := newOpenAIAccumulatorWithTracker(respBody, true, tracker).Finish(200, time.Millisecond)
	if len(replayResp.SecretPatternHits) != 0 || len(replayResp.ErrorSignatures) != 0 {
		t.Fatalf("responses replay not deduped: %v %v", replayResp.SecretPatternHits, replayResp.ErrorSignatures)
	}
}

func TestResponseErrorOccurrencesAreCounted(t *testing.T) {
	acc := newAnthropicAccumulator([]byte(anthropicStreamBody))
	for i := 0; i < 2; i++ {
		acc.OnFrame(jsonFrame(t, map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "overloaded_error", "message": "Overloaded"},
		}))
	}
	rec := acc.Finish(200, time.Millisecond)
	if len(rec.ErrorSignatures) != 1 || rec.ErrorSignatureOccurrences[rec.ErrorSignatures[0]] != 2 {
		t.Fatalf("expected one deduped signature with two occurrences, got %v %v", rec.ErrorSignatures, rec.ErrorSignatureOccurrences)
	}
}

func TestSessionTrackerStateIsBounded(t *testing.T) {
	tracker := newSessionTracker()
	for i := 0; i < maxTrackedSessions+5; i++ {
		m := turnMeta{sessionID: "s" + string(rune('a'+i%26)) + strings.Repeat("x", i%7) + string(rune(i))}
		applyRequestScan(&m, &requestScan{}, tracker)
	}
	if got := len(tracker.sessions); got > maxTrackedSessions {
		t.Fatalf("tracked sessions grew past bound: %d", got)
	}
}
