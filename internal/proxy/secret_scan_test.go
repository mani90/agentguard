package proxy

import (
	"math/rand"
	"regexp"
	"strings"
	"testing"
)

// TestScanSecretsMatchesRegexps keeps the linear matchers honest: they must
// agree with the anchored regexp forms they replaced on adversarial input.
func TestScanSecretsMatchesRegexps(t *testing.T) {
	fallbacks := map[string]*regexp.Regexp{
		// unanchored: these are the shipped forms, and the matchers replaced
		// them one for one.
		"anthropic_key":  regexp.MustCompile("sk-ant-[A-Za-z0-9_-]{16,}"),
		"openai_key":     regexp.MustCompile("\\bsk-[A-Za-z0-9]{20,}\\b"),
		"aws_access_key": regexp.MustCompile("\\bAKIA[0-9A-Z]{16}\\b"),
		"github_token":   regexp.MustCompile("\\bgh[pousr]_[A-Za-z0-9]{20,}\\b"),
		"slack_token":    regexp.MustCompile("\\bxox[baprs]-[A-Za-z0-9\\-]{10,}"),
		"private_key":    regexp.MustCompile("-----BEGIN (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----"),
		"env_file":       regexp.MustCompile("(?:^|[^A-Za-z0-9_.])\\.env\\b"),
		"bearer_token":   regexp.MustCompile("(?i)\\bbearer\\s+[A-Za-z0-9\\-._~+/]{20,}=*"),
	}
	for _, p := range secretPatterns {
		if fallbacks[p.name] == nil {
			t.Fatalf("no reference regexp for %s", p.name)
		}
	}

	corpus := []string{
		"export ANTHROPIC_API_KEY=sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789 ok",
		"sk-ant-short",
		"openai sk-proj-abcdefghijklmnopqrstuvwxyz0123456789",
		"sk-abcdefghijklmnopqrstuvwx",
		"sk-abcdefghijklmnopqrstuvwxyz-extra",
		"key AKIAIOSFODNN7EXAMPLE here",
		"AKIAIOSFODNN7EXAMPLE",
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789",
		"token xoxb-1234567890-abcdefghij",
		"-----BEGIN RSA PRIVATE KEY-----",
		"-----BEGIN PRIVATE KEY-----",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
		"open the .env file",
		"a.env.b",
		".envrc",
		"Authorization: Bearer abcdefghijklmnopqrstuvwxyz0123456789==",
		"bearer token abcdefghijklmnopqrstuvwxyz0123456789",
		"nothing to see",
		strings.Repeat("x", 100),
	}
	rng := rand.New(rand.NewSource(7))
	alphabet := []byte("abcdefgHIJK-_./~+= \t\n:x")
	for i := 0; i < 400; i++ {
		n := rng.Intn(60)
		var b strings.Builder
		for k := 0; k < n; k++ {
			b.WriteByte(alphabet[rng.Intn(len(alphabet))])
		}
		corpus = append(corpus, b.String())
		for _, p := range secretPatterns {
			corpus = append(corpus, p.name+":"+b.String())
		}
	}

	for _, text := range corpus {
		got := ScanSecrets(text)
		for _, p := range secretPatterns {
			want := len(fallbacks[p.name].FindAllString(text, -1))
			if got[p.name] != want {
				t.Fatalf("%s: text=%q linear=%d regexp=%d", p.name, text, got[p.name], want)
			}
		}
	}
}
