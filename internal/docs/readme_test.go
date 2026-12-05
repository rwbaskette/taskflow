// Package docs_test enforces the README documentation contract from SPEC 13.1.
//
// The checks are written as pure functions over the document text so that a
// small negative test can prove they fail when the document drifts.
package docs_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// requiredHeadings is the ordered list of top-level README sections from
// SPEC 13.1. Each must appear as "## <heading>" and in this order.
var requiredHeadings = []string{
	"Overview",
	"Requirements",
	"Build and install",
	"Project setup",
	"Command reference",
	"Output formats",
	"Status values",
	"Concurrency",
	"Blocking and restoring",
	"Search and stats",
	"Backup and portability",
	"Diagnostics",
	"Batch mode",
	"Project log",
	"Telemetry",
	"OpenCode plugin",
	"Database schema",
	"Error handling",
	"Development",
	"Release notes",
}

// forbiddenStrings is the list of strings banned from README.md by SPEC 13.1.
var forbiddenStrings = []string{
	"--config",
	"--verbose",
	"SQLite3 development",
	"CGO_ENABLED=1",
	"Go 1.22",
	"install.sh",
	"project.md",
	"internal/db/schema.sql",
	"run-all-tests.sh",
	"test-add.sh",
	"test-update.sh",
	"test-complete.sh",
	"test-block.sh",
	"test-list.sh",
	"test-reset.sh",
}

// requiredCommands is the command surface from SPEC 8.1. Each must have a
// "### taskflow <command>" subsection in the Command reference.
var requiredCommands = []string{
	"add",
	"update",
	"start",
	"touch",
	"complete",
	"block",
	"unblock",
	"delete",
	"restore",
	"list",
	"reset-timedout",
	"stats",
	"doctor",
	"export",
	"import",
	"batch",
	"telemetry export",
	"log add",
	"log search",
	"log tail",
	"init",
	"where",
	"version",
	"tool-wrapper",
}

// pluginTools is the 16-tool set from SPEC 12.1. Each must appear in the
// OpenCode plugin section's tool table.
var pluginTools = []string{
	"taskflow_add",
	"taskflow_update",
	"taskflow_start",
	"taskflow_touch",
	"taskflow_complete",
	"taskflow_block",
	"taskflow_unblock",
	"taskflow_delete",
	"taskflow_restore",
	"taskflow_list",
	"taskflow_reset_timedout",
	"taskflow_stats",
	"taskflow_doctor",
	"taskflow_log_add",
	"taskflow_log_search",
	"taskflow_log_tail",
}

// regenerationCommand is the required plugin regeneration command (SPEC 12.3).
const regenerationCommand = "taskflow tool-wrapper --output .opencode/plugins/taskflow.ts"

// TestREADME reads the repository README.md and asserts the SPEC 13.1 contract.
func TestREADME(t *testing.T) {
	doc := readREADME(t)

	checks := []struct {
		name string
		fn   func(string) []string
	}{
		{"forbidden strings are absent", checkForbidden},
		{"required top-level headings are present and in order", checkHeadings},
		{"required tokens are present", checkRequiredTokens},
		{"status aliases are exactly the four canonical ones", checkStatusAliases},
		{"every command has a subsection", checkCommandSubsections},
		{"plugin table lists every tool plus the regeneration command", checkPluginTools},
		{"LOG.md is described as retired", checkLogRetired},
	}

	for _, c := range checks {
		if v := c.fn(doc); len(v) > 0 {
			t.Errorf("%s:\n  - %s", c.name, strings.Join(v, "\n  - "))
		}
	}
}

// readREADME locates README.md relative to this test file so it works no
// matter which directory `go test` is invoked from.
func readREADME(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed; cannot locate the test file")
	}
	path := filepath.Join(filepath.Dir(file), "..", "..", "README.md")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// checkForbidden returns a violation for every banned string that is present.
func checkForbidden(doc string) []string {
	var violations []string
	for _, s := range forbiddenStrings {
		if strings.Contains(doc, s) {
			violations = append(violations, "forbidden string present: "+strconv.Quote(s))
		}
	}
	return violations
}

// checkHeadings returns a violation for each required top-level heading that is
// missing or appears out of order. Only "## " lines count as top-level.
func checkHeadings(doc string) []string {
	got := headingsAtLevel(doc, "##")

	var violations []string
	pos := 0
	for _, want := range requiredHeadings {
		found := -1
		for i := pos; i < len(got); i++ {
			if got[i] == want {
				found = i
				break
			}
		}
		if found < 0 {
			violations = append(violations, "missing or out-of-order top-level heading: ## "+want)
			continue
		}
		pos = found + 1
	}
	return violations
}

// checkRequiredTokens asserts the fixed tokens named by SPEC 13.1 and 14.3.
func checkRequiredTokens(doc string) []string {
	var violations []string
	for _, tok := range []string{"RESOURCE_CONFLICT", "has_more", "schema version 3"} {
		if !strings.Contains(doc, tok) {
			violations = append(violations, "missing required token: "+strconv.Quote(tok))
		}
	}
	return violations
}

// checkStatusAliases asserts the Status values section lists exactly the four
// canonical aliases and does not claim timed-out/timedout as an alias.
//
// The substring "timedout" is legitimate inside "reset-timedout", so the status
// text is stripped of that command name before the negative scan.
func checkStatusAliases(doc string) []string {
	status := section(doc, "Status values")
	if status == "" {
		return []string{"missing status section: ## Status values"}
	}

	var violations []string
	for _, alias := range []string{"pending", "in-progress", "inprogress", "completed"} {
		if !strings.Contains(status, alias) {
			violations = append(violations, "status section missing alias: "+strconv.Quote(alias))
		}
	}

	trimmed := strings.ReplaceAll(status, "reset-timedout", "")
	if strings.Contains(trimmed, "timed-out") {
		violations = append(violations, `status section claims "timed-out" as an alias`)
	}
	if strings.Contains(trimmed, "timedout") {
		violations = append(violations, `status section claims "timedout" as an alias`)
	}
	return violations
}

// checkCommandSubsections asserts every command from SPEC 8.1 has a
// "### taskflow <command>" heading.
func checkCommandSubsections(doc string) []string {
	present := make(map[string]bool)
	for _, h := range headingsAtLevel(doc, "###") {
		present[h] = true
	}

	var violations []string
	for _, cmd := range requiredCommands {
		want := "taskflow " + cmd
		if !present[want] {
			violations = append(violations, "missing command subsection heading: ### "+want)
		}
	}
	return violations
}

// checkPluginTools asserts the OpenCode plugin section lists all 16 tools and
// the regeneration command.
func checkPluginTools(doc string) []string {
	plugin := section(doc, "OpenCode plugin")
	if plugin == "" {
		return []string{"missing plugin section: ## OpenCode plugin"}
	}

	var violations []string
	for _, tool := range pluginTools {
		if !strings.Contains(plugin, "`"+tool+"`") {
			violations = append(violations, "plugin section missing tool: "+tool)
		}
	}
	if !strings.Contains(plugin, regenerationCommand) {
		violations = append(violations, "plugin section missing regeneration command: "+regenerationCommand)
	}
	return violations
}

// checkLogRetired asserts a mention of LOG.md has "retired" nearby and that the
// replacement command appears.
func checkLogRetired(doc string) []string {
	const marker = "LOG.md"
	const window = 200

	var violations []string
	found := false
	retiredNearby := false

	for offset := 0; offset <= len(doc); {
		i := strings.Index(doc[offset:], marker)
		if i < 0 {
			break
		}
		pos := offset + i
		found = true

		lo := pos - window
		if lo < 0 {
			lo = 0
		}
		hi := pos + len(marker) + window
		if hi > len(doc) {
			hi = len(doc)
		}
		if strings.Contains(doc[lo:hi], "retired") {
			retiredNearby = true
		}
		offset = pos + len(marker)
	}

	if !found {
		return []string{"README does not mention LOG.md"}
	}
	if !retiredNearby {
		violations = append(violations, `LOG.md is not described as "retired" nearby`)
	}
	if !strings.Contains(doc, "taskflow log add") {
		violations = append(violations, "README does not mention the taskflow log add replacement")
	}
	return violations
}

// headingsAtLevel returns the text of every heading at the given level, for
// example level "##" for lines that start with "## ". A deeper heading is not
// counted because its next character is "#", not a space.
func headingsAtLevel(doc, level string) []string {
	prefix := level + " "
	var headings []string
	for _, raw := range strings.Split(doc, "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.HasPrefix(line, prefix) {
			headings = append(headings, strings.TrimSpace(line[len(prefix):]))
		}
	}
	return headings
}

// section returns the body of the top-level section whose heading text is
// heading, from just after that heading up to the next "## " line.
func section(doc, heading string) string {
	var b strings.Builder
	started := false

	for _, raw := range strings.Split(doc, "\n") {
		line := strings.TrimRight(raw, "\r")
		if strings.HasPrefix(line, "## ") {
			if started {
				break
			}
			if strings.TrimSpace(line[len("## "):]) == heading {
				started = true
			}
			continue
		}
		if started {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

// TestAssertionsDetectDrift proves the pure checks fail when the document is
// mutated: a forbidden string injected or a required heading removed/reordered.
func TestAssertionsDetectDrift(t *testing.T) {
	base := validDocument()

	if v := checkForbidden(base); len(v) != 0 {
		t.Fatalf("baseline document must pass the forbidden check, got: %v", v)
	}
	if v := checkHeadings(base); len(v) != 0 {
		t.Fatalf("baseline document must pass the heading check, got: %v", v)
	}

	tests := []struct {
		name   string
		mutate func(string) string
		check  func(string) []string
	}{
		{
			name:   "forbidden string injected",
			mutate: func(d string) string { return d + "\n--config\n" },
			check:  checkForbidden,
		},
		{
			name:   "another forbidden string injected",
			mutate: func(d string) string { return d + "\nrun-all-tests.sh\n" },
			check:  checkForbidden,
		},
		{
			name:   "required heading removed",
			mutate: func(d string) string { return strings.Replace(d, "## Overview\n", "", 1) },
			check:  checkHeadings,
		},
		{
			name:   "required headings reordered",
			mutate: func(d string) string { return swapHeadings(d, "## Overview", "## Requirements") },
			check:  checkHeadings,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mutated := tt.mutate(base)
			if v := tt.check(mutated); len(v) == 0 {
				t.Fatal("expected a violation after the mutation, got none")
			}
		})
	}
}

// validDocument builds a minimal document that satisfies the forbidden-string
// and heading checks, so mutations start from a known-good baseline.
func validDocument() string {
	var b strings.Builder
	b.WriteString("# TaskFlow\n\n")
	for _, h := range requiredHeadings {
		b.WriteString("## ")
		b.WriteString(h)
		b.WriteString("\n\n")
		b.WriteString("Placeholder body text.\n\n")
	}
	return b.String()
}

// swapHeadings swaps the first occurrence of two heading lines.
func swapHeadings(doc, a, b string) string {
	const pa = "\x00A\x00"
	const pb = "\x00B\x00"

	d := strings.Replace(doc, a, pa, 1)
	d = strings.Replace(d, b, pb, 1)
	d = strings.Replace(d, pa, b, 1)
	d = strings.Replace(d, pb, a, 1)
	return d
}
