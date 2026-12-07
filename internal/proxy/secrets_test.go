package proxy

import "testing"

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
