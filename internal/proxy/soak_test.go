package proxy

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// timeRequests posts the same body rounds times and returns the mean latency.
func timeRequests(t *testing.T, base string, body []byte, rounds int) time.Duration {
	start := time.Now()
	for i := 0; i < rounds; i++ {
		resp, err := http.Post(base+"/v1/messages", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	return time.Since(start) / time.Duration(rounds)
}

// TestSoakProxy runs sustained traffic through a real proxy server and reports
// the per-request overhead and the process footprint, which is the Phase 1
// "usable on a laptop" criterion. It is a measurement, not a gate: run with
// -run TestSoakProxy -v.
func TestSoakProxy(t *testing.T) {
	if os.Getenv("AGENTGUARD_SOAK") == "" {
		t.Skip("set AGENTGUARD_SOAK=1 to run the soak measurement")
	}
	upstream := benchUpstream(benchSSE(64))
	defer upstream.Close()
	proxied := httptest.NewServer(NewServerWithOptions("127.0.0.1:0", nil, false, Options{AnthropicURL: upstream.URL}).Handler())
	defer proxied.Close()

	bodies := [][]byte{benchRequest(1 << 10), benchRequest(16 << 10), benchRequest(64 << 10)}
	const rounds = 200
	for _, body := range bodies {
		direct := timeRequests(t, upstream.URL, body, rounds)
		through := timeRequests(t, proxied.URL, body, rounds)
		t.Logf("%5d B: direct %8s/req proxy %8s/req added %8s", len(body), direct, through, through-direct)
	}
	if stat, err := os.ReadFile("/proc/self/statm"); err == nil {
		t.Logf("rss fields: %s", stat)
	}
}
