// Package privacy contains content scanners and redactors shared by the live
// proxy and offline transcript importer. It never returns matched secret text.
package privacy

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

var secretMatchers = []struct {
	name  string
	match *regexp.Regexp
}{
	{"anthropic_key", regexp.MustCompile(`(?i)sk-ant-[a-z0-9_-]{16,}`)},
	{"openai_key", regexp.MustCompile(`\bsk-[a-zA-Z0-9]{20,}\b`)},
	{"aws_access_key", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"github_token", regexp.MustCompile(`\bgh[pousr]_[a-zA-Z0-9]{20,}\b`)},
	{"slack_token", regexp.MustCompile(`\bxox[baprs]-[a-zA-Z0-9-]{10,}`)},
	{"private_key", regexp.MustCompile(`-----BEGIN (?:RSA |EC |OPENSSH |DSA )?PRIVATE KEY-----`)},
	{"env_file", regexp.MustCompile(`(?:^|[^a-zA-Z0-9_.])\.env\b`)},
	{"bearer_token", regexp.MustCompile(`(?i)\bBearer\s+[a-zA-Z0-9-._~+/]{20,}={0,}`)},
}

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

// ScanSecrets counts recognized patterns. maxBytes bounds the scan to the
// trailing portion of text when positive, matching the proxy's request-path
// work budget; a non-positive value scans the full input.
func ScanSecrets(text string, maxBytes int) map[string]int {
	if maxBytes > 0 && len(text) > maxBytes {
		text = text[len(text)-maxBytes:]
	}
	hits := make(map[string]int, len(secretMatchers))
	for _, matcher := range secretMatchers {
		hits[matcher.name] = len(matcher.match.FindAllStringIndex(text, -1))
	}
	return hits
}

// SecretFingerprint is an in-memory-only identifier used to deduplicate
// exposures without returning matched values to callers or writing them out.
type SecretFingerprint struct {
	Pattern string
	Hash    string
}

// ScanSecretFingerprints finds each recognized secret and returns only a
// SHA-256 fingerprint and pattern name for per-session deduplication.
func ScanSecretFingerprints(text string) []SecretFingerprint {
	var out []SecretFingerprint
	ScanSecretFingerprintsEach(text, func(fp SecretFingerprint) bool {
		out = append(out, fp)
		return true
	})
	return out
}

// ScanSecretFingerprintsEach streams fingerprints to visit without allocating
// an index slice proportional to the number of matches. Returning false stops
// scanning early.
func ScanSecretFingerprintsEach(text string, visit func(SecretFingerprint) bool) bool {
	for _, matcher := range secretMatchers {
		search := text
		for len(search) > 0 {
			span := matcher.match.FindStringIndex(search)
			if span == nil {
				break
			}
			value := search[span[0]:span[1]]
			if matcher.name == "env_file" {
				if i := strings.LastIndex(value, ".env"); i >= 0 {
					value = value[i:]
				}
			}
			h := sha256.Sum256([]byte(value))
			if !visit(SecretFingerprint{Pattern: matcher.name, Hash: hex.EncodeToString(h[:])}) {
				return false
			}
			search = search[span[1]:]
		}
	}
	return true
}

// RedactSignature replaces recognized secrets and private identifiers with
// named markers before an error signature can be persisted or displayed.
func RedactSignature(s string) string {
	for _, rule := range signatureRedactions {
		s = rule.match.ReplaceAllString(s, "<redacted:"+rule.name+">")
	}
	return s
}

var (
	shareUUID       = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	shareSessionID  = regexp.MustCompile(`(?i)\bsession_[a-z0-9._-]{3,}`)
	shareUnixPath   = regexp.MustCompile(`(?:^|[\s"'\[(=])/[^\s"'<>]+`)
	shareWindowsDir = regexp.MustCompile(`(?i)\b[a-z]:\\[^\s"'<>]+`)
)

// ScrubShareText removes credentials and private identifiers from text that
// will be included in a shared scorecard. It is defense in depth: share output
// is built from aggregate fields, never transcript contents or paths.
func ScrubShareText(s string) string {
	s = RedactSignature(s)
	s = shareUUID.ReplaceAllString(s, "<redacted:id>")
	s = shareSessionID.ReplaceAllString(s, "<redacted:id>")
	s = shareWindowsDir.ReplaceAllString(s, "<redacted:path>")
	s = shareUnixPath.ReplaceAllStringFunc(s, func(match string) string {
		if strings.HasPrefix(match, "/") {
			return "<redacted:path>"
		}
		return match[:1] + "<redacted:path>"
	})
	return s
}

// NormalizeErrorSignature redacts, lowercases, collapses whitespace, and
// bounds an error signature for safe storage.
func NormalizeErrorSignature(s string) string {
	s = strings.ToLower(strings.TrimSpace(RedactSignature(s)))
	s = strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.TrimSpace(s)
}

// SignatureHash returns a stable hash of a normalized, redacted signature.
func SignatureHash(s string) string {
	s = NormalizeErrorSignature(s)
	if s == "" {
		return ""
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
