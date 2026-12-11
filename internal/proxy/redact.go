package proxy

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

var signatureRedactions = []struct {
	name  string
	match *regexp.Regexp
}{
	{"anthropic_key", regexp.MustCompile(`(?i)sk-ant-[a-z0-9_-]{16,}`)},
	{"openai_key", regexp.MustCompile(`(?i)\bsk-[a-z0-9]{20,}\b`)},
	{"aws_access_key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"github_token", regexp.MustCompile(`\bgh[pousr]_[a-zA-Z0-9]{20,}\b`)},
	{"slack_token", regexp.MustCompile(`\bxox[baprs]-[a-zA-Z0-9-]{10,}`)},
	{"private_key", regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----(?s:.*?)(?:-----END [A-Z ]*PRIVATE KEY-----|$)`)},
	{"env_file", regexp.MustCompile(`(?:^|[^a-zA-Z0-9_.])\.env\b`)},
	{"bearer_token", regexp.MustCompile(`(?i)\bBearer\s+[a-z0-9._~+/=-]{20,}`)},
	{"home_path", regexp.MustCompile(`(?i)(?:/Users/|/home/)[^\s"'<>]+`)},
	{"home_path", regexp.MustCompile(`(?i)C:\\Users\\[^\s"'<>]+`)},
	{"email", regexp.MustCompile("(?i)\\b[a-z0-9.!#$%&'*+/=?^_`{|}~-]+@[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+\\b")},
	{"url_query", regexp.MustCompile(`[?][^\s<>"']+`)},
	{"long_hex", regexp.MustCompile(`(?i)\b[0-9a-f]{32,}\b`)},
	{"long_base64", regexp.MustCompile(`\b[a-zA-Z0-9_+/-]{32,}={0,2}\b`)},
}

// redactSignature removes credentials and personal identifiers before an
// error is stored or displayed. It deliberately returns only matched pattern
// names, never the matched values.
func redactSignature(s string) string {
	for _, rule := range signatureRedactions {
		s = rule.match.ReplaceAllString(s, "<redacted:"+rule.name+">")
	}
	return s
}

// hashErrorSignature produces a stable key from the normalized, redacted
// signature. Hashes preserve same-error matching without exposing error text.
func hashErrorSignature(s string) string {
	s = NormalizeErrorSignature(s)
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func appendSignatureHashes(signatures []string) []string {
	if len(signatures) == 0 {
		return nil
	}
	out := make([]string, 0, len(signatures))
	seen := make(map[string]struct{}, len(signatures))
	for _, signature := range signatures {
		hash := hashErrorSignature(signature)
		if hash == "" {
			continue
		}
		if _, ok := seen[hash]; ok {
			continue
		}
		seen[hash] = struct{}{}
		out = append(out, hash)
	}
	return out
}

func normalizeSignatureWhitespace(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}
