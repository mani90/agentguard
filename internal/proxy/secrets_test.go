package proxy

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestScanSecretsNeverStoresRaw(t *testing.T) {
	text := `Here is a key sk-abcdefghijklmnopqrstuvwxyz123456 and AKIAIOSFODNN7EXAMPLE and ghp_abcdefghijklmnopqrstuvwxyz1234567890 and .env file`
	hits := ScanSecrets(text)
	if hits["openai_key"] < 1 {
		t.Fatal("expected openai_key hit")
	}
	if hits["aws_access_key"] < 1 {
		t.Fatal("expected aws hit")
	}
	if hits["github_token"] < 1 {
		t.Fatal("expected github hit")
	}
	if hits["env_file"] < 1 {
		t.Fatal("expected env hit")
	}
	// Ensure we only store counts, not values — the map values are ints
	for k, v := range hits {
		if v < 1 {
			t.Fatalf("%s count bad", k)
		}
	}
}

func TestNormalizeErrorSignature(t *testing.T) {
	s := NormalizeErrorSignature("  exit status 1:  undefined: Foo  \n")
	if s == "" {
		t.Fatal("empty")
	}
}

func TestNormalizeErrorSignatureRedactsSensitiveValues(t *testing.T) {
	cases := []struct {
		name   string
		secret string
	}{
		{"anthropic key", "sk-ant-abcdefghijklmnopqrstuvwxyz123456"},
		{"openai key", "sk-abcdefghijklmnopqrstuvwxyz1234567890"},
		{"aws key", "AKIAIOSFODNN7EXAMPLE"},
		{"github token", "ghp_abcdefghijklmnopqrstuvwxyz1234567890"},
		{"slack token", "xoxb-" + "1234567890" + "-" + "abcdefghijklmnop"},
		{"private key block", "-----BEGIN RSA PRIVATE KEY-----\nsecret-private-key-material\n-----END RSA PRIVATE KEY-----"},
		{"bearer token", "Bearer abcdefghijklmnopqrstuvwxyz123456"},
		{"mac home path", "/Users/alice/private/config.go"},
		{"linux home path", "/home/bob/.ssh/id_rsa"},
		{"windows home path", `C:\Users\charlie\secrets.txt`},
		{"email", "alice@example.com"},
		{"url query", "https://example.com/path?token=privatevalue"},
		{"long hex", "0123456789abcdef0123456789abcdef"},
		{"long base64", "abcdefghijklmnopqrstuvwxyz123456"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeErrorSignature("failed: " + tc.secret)
			if strings.Contains(strings.ToLower(got), strings.ToLower(tc.secret)) {
				t.Fatalf("signature retained sensitive value %q: %s", tc.secret, got)
			}
			if (tc.name == "mac home path" && strings.Contains(got, "alice")) ||
				(tc.name == "linux home path" && strings.Contains(got, "bob")) ||
				(tc.name == "windows home path" && strings.Contains(got, "charlie")) {
				t.Fatalf("signature retained home-directory username: %s", got)
			}
		})
	}
}

func TestErrorSignatureHashIsStableAfterRedaction(t *testing.T) {
	first := hashErrorSignature("failed for sk-ant-abcdefghijklmnopqrstuvwxyz123456")
	second := hashErrorSignature("FAILED for sk-ant-zyxwvutsrqponmlkjihgfedcba654321")
	if first == "" || first != second {
		t.Fatalf("redacted equivalent signatures should hash identically: %q != %q", first, second)
	}
	if got := hashErrorSignature("a different failure"); got == first {
		t.Fatal("different signatures unexpectedly have the same hash")
	}
}

func TestToolTargetPathsAreHashedNotRaw(t *testing.T) {
	body := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hi"}]}`)
	acc := newAnthropicAccumulator(body)
	resp := []byte(`{"model":"claude-sonnet-4","usage":{"input_tokens":10,"output_tokens":2},"content":[{"type":"tool_use","name":"Read","input":{"file_path":"/Users/alice/private/secret.txt"}}]}`)
	acc.OnJSON(resp)
	rec := acc.Finish(200, 0)
	if len(rec.ToolTargetPaths) != 1 || !strings.HasPrefix(rec.ToolTargetPaths[0], "sha256:") {
		t.Fatalf("tool path not hashed: %v", rec.ToolTargetPaths)
	}
	encoded, _ := json.Marshal(rec)
	if strings.Contains(string(encoded), "/Users/alice") || strings.Contains(string(encoded), "secret.txt") {
		t.Fatalf("raw tool path retained: %s", encoded)
	}
}
