package service

import (
	"strings"
	"testing"
)

// TestScanForSecrets checks each documented pattern, field-name-only output,
// the benign-text case, and that no matched text is ever returned.
func TestScanForSecrets(t *testing.T) {
	cases := []struct {
		name    string
		content string
		field   string
	}{
		{"openai", "key is sk-xxxxxxxxxxxxxxxxxxxx", "content"},
		{"github classic", "ghp_abcdefghijklmnopqrst", "content"},
		{"github fine grained", "github_pat_abcdefghijklmnopqrst", "content"},
		{"aws", "AKIAABCDEFGHIJKLMNOP", "content"},
		{"slack", "xoxb-abcdefghij", "content"},
		{"private key", "-----BEGIN RSA PRIVATE KEY-----", "content"},
		{"jwt", "eyJhbGciOiJIUzI1.eyJzdWIiOiIxMjM0NTY3", "content"},
		{"assignment", "password: abcdefghij", "content"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fields := ScanForSecrets(tc.content, "")
			if len(fields) != 1 || fields[0] != tc.field {
				t.Fatalf("ScanForSecrets(%q) = %v, want [%s]", tc.content, fields, tc.field)
			}
		})
	}

	// Metadata is scanned separately and reported by field name.
	fields := ScanForSecrets("clean content", `{"note":"token=abcdefgh12345"}`)
	if len(fields) != 1 || fields[0] != "metadata" {
		t.Fatalf("metadata scan = %v, want [metadata]", fields)
	}

	fields = ScanForSecrets("sk-xxxxxxxxxxxxxxxxxxxx", `{"note":"token=abcdefgh12345"}`)
	if len(fields) != 2 || fields[0] != "content" || fields[1] != "metadata" {
		t.Fatalf("combined scan = %v, want [content metadata]", fields)
	}

	// A large benign document must not match.
	benign := strings.Repeat("the quick brown fox jumps over the lazy dog. ", 400)
	if len(benign) < 16000 {
		t.Fatalf("benign fixture too small: %d", len(benign))
	}
	if fields := ScanForSecrets(benign, ""); len(fields) != 0 {
		t.Fatalf("benign text matched %v", fields)
	}

	// The returned values are field names only and never the matched text.
	secret := "sk-xxxxxxxxxxxxxxxxxxxx"
	fields = ScanForSecrets(secret, "")
	for _, field := range fields {
		if strings.Contains(field, secret) || strings.Contains(field, "sk-") {
			t.Fatalf("ScanForSecrets leaked matched text in %q", field)
		}
	}
}

// TestSecretWarning checks the compact warning document shape.
func TestSecretWarning(t *testing.T) {
	data := SecretWarning([]string{"content"})
	if data == nil {
		t.Fatal("expected a warning document")
	}
	text := string(data)
	for _, fragment := range []string{
		`"status":"warning"`,
		`"warning_code":"POSSIBLE_SECRET"`,
		`"fields":["content"]`,
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("warning %s is missing %s", text, fragment)
		}
	}
	if SecretWarning(nil) != nil {
		t.Error("expected no warning document for no fields")
	}
}
