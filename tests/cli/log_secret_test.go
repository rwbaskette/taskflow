//go:build integration

package cli_test

import (
	"strings"
	"testing"
)

// TestLogAddSecretWarning checks the advisory warning: exit 0, the row is
// written, the token is not echoed, and the warning goes to stderr only.
func TestLogAddSecretWarning(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	token := "sk-" + strings.Repeat("x", 20)
	r := runCLI(t, dir, "log", "add",
		`{"actor":"agent:test","category":"error","content":"credential `+token+`"}`)
	assertExitZero(t, r, "log add with a fake token")
	assertContains(t, r.stdout, `"status":"ok"`, "success line on stdout")
	assertContains(t, r.stderr, "POSSIBLE_SECRET", "warning on stderr")
	assertContains(t, r.stderr, `"warning_code":"POSSIBLE_SECRET"`, "warning code")
	assertNotContains(t, r.stderr, token, "warning never echoes the token")
	assertNotContains(t, r.stdout, "POSSIBLE_SECRET", "warning is stderr only")

	// The row is stored and readable with full content.
	tail := runCLI(t, dir, "log", "tail", `{"limit":5}`)
	assertExitZero(t, tail, "log tail")
	assertContains(t, tail.stdout, token, "stored row keeps the content")

	// A benign entry produces no warning.
	benign := runCLI(t, dir, "log", "add",
		`{"actor":"agent:test","content":"ran the full test suite successfully"}`)
	assertExitZero(t, benign, "benign log add")
	if strings.Contains(benign.stderr, "POSSIBLE_SECRET") {
		t.Fatalf("benign entry produced a warning: %s", benign.stderr)
	}
}
