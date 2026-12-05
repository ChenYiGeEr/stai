package redact

import (
	"strings"
	"testing"
)

func TestRedactText(t *testing.T) {
	ghToken := "ghp_" + strings.Repeat("A1b2", 9)
	awsKey := "AKIA" + "IOSFODNN7REALKEY"
	oaiKey := "sk-" + strings.Repeat("x9Yz", 8)
	dbURL := "postgres://admin:" + "S3cr3tP4ssw0rd" + "@db.internal:5432/app"
	jwt := "eyJhbGciOiJIUzI1NiJ9." + "eyJzdWIiOiIxMjM0NTY3ODkwIn0." + "abc123def456ghi789"
	pem := "-----BEGIN " + "RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA1234567890\n-----END " + "RSA PRIVATE KEY-----"

	input := strings.Join([]string{
		"token = " + ghToken,
		"aws = " + awsKey,
		"oai = " + oaiKey,
		"dsn = " + dbURL,
		"jwt = " + jwt,
		"api_key = \"" + "MyR3al!" + "ProdSecret99\"",
		`dummy_key = "your_api_key_placeholder"`,
		`short_key = "sk-test"`,
		pem,
	}, "\n")

	got, count := RedactText(input, Options{})
	if count < 7 {
		t.Fatalf("expected at least 7 redactions, got %d:\n%s", count, got)
	}
	for _, secret := range []string{ghToken, awsKey, oaiKey, "S3cr3tP4ssw0rd", jwt, "MyR3al!ProdSecret99", "MIIEowIBAAKCAQEA1234567890"} {
		if strings.Contains(got, secret) {
			t.Errorf("secret %q was not redacted:\n%s", secret, got)
		}
	}
	// Placeholders and short test keys must stay untouched.
	if !strings.Contains(got, `"your_api_key_placeholder"`) {
		t.Errorf("placeholder was falsely redacted:\n%s", got)
	}
	if !strings.Contains(got, `"sk-test"`) {
		t.Errorf("short dummy key sk-test was falsely redacted:\n%s", got)
	}
	// DB host/scheme stays intact while password is redacted.
	if !strings.Contains(got, "postgres://admin:<REDACTED:DB_PASSWORD>@db.internal:5432/app") {
		t.Errorf("DB URL redaction unexpected:\n%s", got)
	}
}

func TestRedactTextAllowPatterns(t *testing.T) {
	tok := "ghp_" + strings.Repeat("9a8B", 9)
	got, count := RedactText("token="+tok, Options{AllowPatterns: []string{`^ghp_9a8B`}})
	if count != 0 || !strings.Contains(got, tok) {
		t.Fatalf("allow pattern did not exempt token: count=%d got=%q", count, got)
	}
	if err := ValidatePatterns([]string{"[invalid"}); err == nil {
		t.Fatal("ValidatePatterns should reject invalid regex")
	}
}

func TestRedactAndScanDiff(t *testing.T) {
	addedTok := "ghp_" + strings.Repeat("Z9y8", 9)
	removedTok := "ghp_" + strings.Repeat("Q1w2", 9)
	contextTok := "AKIA" + "0123456789ABCDEF"

	diff := []byte(strings.Join([]string{
		"diff --git a/cfg.go b/cfg.go",
		"index 111..222 100644",
		"--- a/cfg.go",
		"+++ b/cfg.go",
		"@@ -10,4 +10,6 @@ package cfg",
		" const oldCtx = \"" + contextTok + "\"",
		"-const oldTok = \"" + removedTok + "\"",
		"+const newTok = \"" + addedTok + "\"",
		"+const pem = `-----BEGIN " + "PRIVATE KEY-----",
		"+MIIBVQIBADANBgkqhkiG9w0BAQEFAASC",
		"+-----END " + "PRIVATE KEY-----`",
	}, "\n"))

	redacted, hits := RedactAndScanDiff(diff, Options{})
	redStr := string(redacted)
	// All secrets (added, removed, context) must be redacted before leaving machine.
	for _, raw := range []string{addedTok, removedTok, contextTok, "MIIBVQIBADANBgkqhkiG9w0BAQEFAASC"} {
		if strings.Contains(redStr, raw) {
			t.Errorf("diff still contains raw secret %q:\n%s", raw, redStr)
		}
	}
	// Only added lines produce Hits (line 11 for newTok, line 12 for PEM).
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits (only added lines), got %+v", hits)
	}
	if hits[0].Rule != "GITHUB_TOKEN" || hits[0].File != "cfg.go" || hits[0].Line != 11 {
		t.Errorf("hit[0] = %+v, want GITHUB_TOKEN cfg.go:11", hits[0])
	}
	if hits[1].Rule != "PEM_PRIVATE_KEY" || hits[1].File != "cfg.go" || hits[1].Line != 12 {
		t.Errorf("hit[1] = %+v, want PEM_PRIVATE_KEY cfg.go:12", hits[1])
	}
}

func TestBearerAndHighEntropyRedaction(t *testing.T) {
	// Construct synthetic secrets via concatenation so this test file never holds raw literals.
	bearer := "v9Kp2mQ7xL4nR8wT1zY6bC3dF5gH0j"
	envSec := "Zx9Qp4Lm7Vn2Kr8Ws5Yt1Bc6Df3Gh0J"
	b64Sec := "wJalrXUtnFEMI/K7MDENG/bPxRfiCY" + "9zK8mQ2vL"
	hexSHA := "a1b2c3d4e5f60718293a4b5c6d7e8f901234abcd"
	src := strings.Join([]string{
		"Authorization: Bearer " + bearer,
		"SERVICE_API_TOKEN=" + envSec,
		"AWS_SECRET_ACCESS_KEY=" + b64Sec,
		"COMMIT_TOKEN=" + hexSHA,
		"PUBLIC_TOKEN=https://example.com/some/very/long/path/value",
		"LOCAL_SECRET=/usr/local/share/app/config/secret.json",
	}, "\n")

	out, n := RedactText(src, Options{})
	if n != 3 {
		t.Fatalf("redacted count = %d, want 3\nout:\n%s", n, out)
	}
	if strings.Contains(out, bearer) || !strings.Contains(out, "<REDACTED:BEARER_TOKEN>") {
		t.Errorf("bearer token not redacted:\n%s", out)
	}
	if strings.Contains(out, envSec) || strings.Contains(out, b64Sec) || !strings.Contains(out, "<REDACTED:HIGH_ENTROPY_SECRET>") {
		t.Errorf("high-entropy secret not redacted:\n%s", out)
	}
	if !strings.Contains(out, hexSHA) {
		t.Errorf("pure hex SHA should not be redacted:\n%s", out)
	}
	if !strings.Contains(out, "https://example.com/") || !strings.Contains(out, "/usr/local/share/") {
		t.Errorf("URL/path should not be redacted:\n%s", out)
	}
}
