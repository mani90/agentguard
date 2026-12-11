package proxy

import "testing"

func TestReadRequestHeadersKeepsStreamFlagSeenEarly(t *testing.T) {
	cases := map[string]string{
		"stream before metadata": `{"model":"m","stream":true,"metadata":{"user_id":"s1"},"messages":[]}`,
		"stream after metadata":  `{"model":"m","metadata":{"user_id":"s1"},"messages":[],"stream":true}`,
		"stream first":           `{"stream":true,"model":"m","metadata":{"user_id":"s1"},"messages":[]}`,
	}
	for name, body := range cases {
		if h := readRequestHeaders([]byte(body), true); !h.Stream || h.Model != "m" {
			t.Errorf("%s: Stream=%v Model=%q, want true/m", name, h.Stream, h.Model)
		}
	}
	if h := readRequestHeaders([]byte(`{"model":"m","metadata":{"user_id":"s1"},"messages":[]}`), true); h.Stream {
		t.Error("absent stream flag must be false")
	}
}
