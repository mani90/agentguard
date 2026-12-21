package privacy

import (
	"strings"
	"testing"
)

func TestScanSecretFingerprintsNeverReturnsValues(t *testing.T) {
	secret := "ghp_abcdefghijklmnopqrstuvwxyz123456"
	text := "token " + secret + " again " + secret + " sk-ant-abcdefghijklmnopqrstuvwxyz123456"
	fingerprints := ScanSecretFingerprints(text)
	if len(fingerprints) != 3 {
		t.Fatalf("expected three matched values, got %+v", fingerprints)
	}
	for _, fp := range fingerprints {
		if strings.Contains(fp.Hash, secret) || len(fp.Hash) != 64 || fp.Pattern == "" {
			t.Fatalf("unsafe fingerprint: %+v", fp)
		}
	}
}

func TestScanSecretFingerprintsEachMatchesSliceAndCanStop(t *testing.T) {
	text := "first ghp_abcdefghijklmnopqrstuvwxyz123456 second sk-ant-abcdefghijklmnopqrstuvwxyz123456"
	var streamed []SecretFingerprint
	if !ScanSecretFingerprintsEach(text, func(fp SecretFingerprint) bool {
		streamed = append(streamed, fp)
		return true
	}) {
		t.Fatal("scan unexpectedly stopped")
	}
	sliced := ScanSecretFingerprints(text)
	if len(streamed) != len(sliced) {
		t.Fatalf("streamed=%v sliced=%v", streamed, sliced)
	}
	for i := range streamed {
		if streamed[i] != sliced[i] {
			t.Fatalf("streamed[%d]=%+v sliced[%d]=%+v", i, streamed[i], i, sliced[i])
		}
	}
	calls := 0
	if ScanSecretFingerprintsEach(text, func(SecretFingerprint) bool {
		calls++
		return false
	}) || calls != 1 {
		t.Fatalf("expected early stop after one match, got calls=%d", calls)
	}
}

func TestNormalizeErrorSignatureRedactsPrivateContent(t *testing.T) {
	secrets := []string{
		"ghp_abcdefghijklmnopqrstuvwxyz123456",
		"sk-ant-abcdefghijklmnopqrstuvwxyz123456",
		"AKIA1234567890ABCDEF",
		"/Users/alice/private/credentials.txt",
		"alice@example.test",
		"Bearer abcdefghijklmnopqrstuvwxyz0123456789",
		"https://example.test/path?token=private-value",
	}
	signature := "failed " + strings.Join(secrets, " ")
	got := NormalizeErrorSignature(signature)
	for _, secret := range secrets {
		if strings.Contains(got, strings.ToLower(secret)) {
			t.Fatalf("signature retained %q: %s", secret, got)
		}
	}
	first := SignatureHash("failed for sk-ant-abcdefghijklmnopqrstuvwxyz123456")
	second := SignatureHash("failed for sk-ant-zyxwvutsrqponmlkjihgfedcba654321")
	if first == "" || first != second {
		t.Fatal("redacted signature hash changed when only the credential changed")
	}
}

func TestScrubShareTextRedactsIdentifiersAndPaths(t *testing.T) {
	input := "key sk-ant-abcdefghijklmnopqrstuvwxyz123456 token ghp_abcdefghijklmnopqrstuvwxyz123456 " +
		"home /Users/alice/private/config.go tmp /tmp/fake-project/secret.txt " +
		"id aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee session session_private_abc123"
	got := ScrubShareText(input)
	for _, bad := range []string{
		"sk-ant-abcdefghijklmnopqrstuvwxyz123456",
		"ghp_abcdefghijklmnopqrstuvwxyz123456",
		"/Users/alice/private/config.go",
		"/tmp/fake-project/secret.txt",
		"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
		"session_private_abc123",
		"alice",
	} {
		if strings.Contains(got, bad) {
			t.Fatalf("share text retained %q: %s", bad, got)
		}
	}
}
