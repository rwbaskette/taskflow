package docs_test

import (
	"strings"
	"testing"
)

// TestRetentionDocumentation enforces the retention and append-only text from
// SPEC 16.3 and the project-log section of 13.1.
func TestRetentionDocumentation(t *testing.T) {
	doc := readREADME(t)
	logSection := section(doc, "Project log")
	if strings.TrimSpace(logSection) == "" {
		t.Fatal("missing Project log section")
	}
	lower := strings.ToLower(logSection)

	required := []string{
		"unlimited",
		"append-only",
		"vacuum",
		"integrity-check",
		"sqlite3",
		"doctor",
		"stats",
	}
	for _, needle := range required {
		if !strings.Contains(lower, strings.ToLower(needle)) {
			t.Errorf("Project log section is missing %q", needle)
		}
	}

	// No CLI surface may modify or delete a stored row.
	if !strings.Contains(lower, "delete") {
		t.Error("Project log section does not state the no-delete rule")
	}
	for _, forbidden := range []string{"log update", "log delete"} {
		// These strings may appear only in a negated rule such as "there is no
		// log delete"; ensure the text says so explicitly.
		if strings.Contains(lower, forbidden) && !strings.Contains(lower, "no "+forbidden) && !strings.Contains(lower, "there is no") {
			t.Errorf("Project log section appears to document %q as a command", forbidden)
		}
	}
}
