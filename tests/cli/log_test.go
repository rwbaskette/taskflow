//go:build integration

package cli_test

// End-to-end tests for the append-only project log commands (SPEC 12.5):
// `taskflow log add`, `taskflow log search`, and `taskflow log tail`.
// Assertions use distinctive output fragments only; the suite never
// unmarshals the JSON documents.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runLogCLIWithStdin runs the taskflow binary with the given stdin text. It
// mirrors runCLIWithEnv's environment scrub so that a parent TASKFLOW_DIR or
// PROJECT_ROOT cannot change the result of the command.
func runLogCLIWithStdin(t *testing.T, workdir, stdin string, args ...string) cliResult {
	t.Helper()

	cmd := exec.Command(binaryPath, args...)
	cmd.Dir = workdir

	scrubbed := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		key, _, ok := strings.Cut(kv, "=")
		if ok && (key == "TASKFLOW_DIR" || key == "PROJECT_ROOT") {
			continue
		}
		scrubbed = append(scrubbed, kv)
	}
	cmd.Env = scrubbed
	cmd.Stdin = strings.NewReader(stdin)

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("failed to run taskflow: %v", err)
		}
		exitCode = exitErr.ExitCode()
	}

	return cliResult{
		stdout:   stdout.String(),
		stderr:   stderr.String(),
		combined: stdout.String() + stderr.String(),
		exitCode: exitCode,
	}
}

// logAddEntry appends one entry through `log add` and requires exit 0 with a
// generated `log-` id. The caller must have initialized the project.
func logAddEntry(t *testing.T, dir, payload string) {
	t.Helper()
	r := runCLI(t, dir, "log", "add", payload)
	if r.exitCode != 0 {
		t.Fatalf("setup: log add failed (exit %d): %s", r.exitCode, r.combined)
	}
	assertContains(t, r.stdout, `"id":"log-`, "setup: log add returns a generated id")
}

// seedLogSearchEntries seeds three entries with fixed past timestamps so the
// newest-first ordering and the time-bound filters are deterministic.
func seedLogSearchEntries(t *testing.T, dir string) {
	t.Helper()
	logAddEntry(t, dir, `{"actor":"agent-a","category":"build","task_id":"task-a","content":"alpha oldest search content","created":"2026-01-01T00:00:00Z"}`)
	logAddEntry(t, dir, `{"actor":"agent-b","category":"build","task_id":"task-b","content":"beta middle search content","created":"2026-01-02T00:00:00Z"}`)
	logAddEntry(t, dir, `{"actor":"agent-a","category":"test","task_id":"task-a","content":"gamma newest search content","created":"2026-01-03T00:00:00Z"}`)
}

// seedLogTailEntries seeds twelve entries, one second apart, with distinct
// contents so the default tail window and has_more are easy to assert.
func seedLogTailEntries(t *testing.T, dir string) {
	t.Helper()
	for i := 0; i < 12; i++ {
		payload := fmt.Sprintf(
			`{"actor":"tail-agent","content":"tail-entry-%02d","created":"2026-01-01T00:00:%02dZ"}`,
			i, i,
		)
		logAddEntry(t, dir, payload)
	}
}

// --------------------------------------------------------------------------
// log add
// --------------------------------------------------------------------------

// Positional JSON, -j, and - stdin must all append one entry and return the
// compact success document with a generated id.
func TestLogAdd_AllInputStyles(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	positional := runCLI(t, dir, "log", "add", `{"actor":"style-agent","content":"positional entry"}`)
	assertExitZero(t, positional, "log add positional JSON")
	assertContains(t, positional.stdout, `"id":"log-`, "positional add returns an id")
	assertContains(t, positional.stdout, `"status":"ok"`, "positional add status")

	flagged := runCLI(t, dir, "log", "add", "-j", `{"actor":"style-agent","content":"flag entry"}`)
	assertExitZero(t, flagged, "log add -j")
	assertContains(t, flagged.stdout, `"id":"log-`, "-j add returns an id")
	assertContains(t, flagged.stdout, `"status":"ok"`, "-j add status")

	fromStdin := runLogCLIWithStdin(t, dir, `{"actor":"style-agent","content":"stdin entry"}`, "log", "add", "-")
	assertExitZero(t, fromStdin, "log add - stdin")
	assertContains(t, fromStdin.stdout, `"id":"log-`, "stdin add returns an id")
	assertContains(t, fromStdin.stdout, `"status":"ok"`, "stdin add status")
}

// TASKFLOW_DIR overrides anchor discovery and creates the database there.
func TestLogAdd_TaskflowDir(t *testing.T) {
	dir := tempWorkdir(t)
	customDir := filepath.Join(dir, "custom_db")

	r := runCLIWithEnv(t, dir, []string{"TASKFLOW_DIR=" + customDir}, "log", "add",
		`{"actor":"env-agent","content":"entry through TASKFLOW_DIR"}`)
	assertExitZero(t, r, "log add with TASKFLOW_DIR")
	assertContains(t, r.stdout, `"status":"ok"`, "success status")

	dbPath := filepath.Join(customDir, "tasks.db")
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		t.Errorf("expected database at %s, but it does not exist", dbPath)
	}
}

// Without an anchor and without TASKFLOW_DIR, log add must fail with the
// plain-text exit-2 anchor contract, not JSON.
func TestLogAdd_NoAnchor(t *testing.T) {
	dir := tempWorkdir(t)

	r := runCLI(t, dir, "log", "add", `{"actor":"anchor-agent","content":"no anchor entry"}`)
	if r.exitCode != 2 {
		t.Errorf("expected exit 2, got %d; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stderr, "taskflow: no .taskflow anchor found", "not-found anchor message")
	assertNotContains(t, r.combined, `"status"`, "anchor failure is plain text, not JSON")
}

// Missing required fields return MISSING_ARGUMENT with the field named.
func TestLogAdd_MissingFields(t *testing.T) {
	t.Run("missing actor", func(t *testing.T) {
		dir := tempWorkdir(t)
		initProject(t, dir)

		r := runCLI(t, dir, "log", "add", `{"content":"entry without actor"}`)
		assertExitNonZero(t, r, "missing actor")
		if r.exitCode != 1 {
			t.Errorf("expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
		}
		assertContains(t, r.stderr, `"error_code":"MISSING_ARGUMENT"`, "missing actor code")
		assertContains(t, r.stderr, `"missing_parameters":["actor"]`, "missing actor parameter")
	})

	t.Run("missing content", func(t *testing.T) {
		dir := tempWorkdir(t)
		initProject(t, dir)

		r := runCLI(t, dir, "log", "add", `{"actor":"field-agent"}`)
		assertExitNonZero(t, r, "missing content")
		if r.exitCode != 1 {
			t.Errorf("expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
		}
		assertContains(t, r.stderr, `"error_code":"MISSING_ARGUMENT"`, "missing content code")
		assertContains(t, r.stderr, `"missing_parameters":["content"]`, "missing content parameter")
	})
}

// An unknown category returns INVALID_ARGUMENT and lists the allowed values.
func TestLogAdd_BadCategory(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	r := runCLI(t, dir, "log", "add", `{"actor":"cat-agent","content":"bad category entry","category":"docs"}`)
	assertExitNonZero(t, r, "bad category")
	if r.exitCode != 1 {
		t.Errorf("expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stderr, "INVALID_ARGUMENT", "bad category code")
	assertContains(t, r.stderr, `"category":"docs"`, "offending category value")
	assertContains(t, r.stderr, "allowed values are build, test, error, decision, note", "allowed category list")
}

// A client-supplied id is rejected; ids are generated by taskflow.
func TestLogAdd_ClientSuppliedID(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	r := runCLI(t, dir, "log", "add", `{"id":"x","actor":"id-agent","content":"client id entry"}`)
	assertExitNonZero(t, r, "client-supplied id")
	if r.exitCode != 1 {
		t.Errorf("expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stderr, "INVALID_ARGUMENT", "client id code")
	assertContains(t, r.stderr, `"id":"x"`, "offending id value")
}

// --------------------------------------------------------------------------
// log search
// --------------------------------------------------------------------------

// Search returns excerpts and content lengths only, never the full content.
func TestLogSearch_ExcerptsOnly(t *testing.T) {
	t.Run("no query", func(t *testing.T) {
		dir := tempWorkdir(t)
		initProject(t, dir)

		marker := "EXCERPTSTARTHERE"
		tailSentinel := "EXCERPTTAILGONE"
		filler := strings.Repeat("filler ", 70)
		content := marker + " " + filler + tailSentinel
		logAddEntry(t, dir, `{"actor":"excerpt-agent","metadata":{"kind":"excerpt"},"content":"`+content+`"}`)

		r := runCLI(t, dir, "log", "search", `{}`)
		assertExitZero(t, r, "search excerpts")
		assertContains(t, r.stdout, marker, "excerpt keeps the start of the content")
		assertContains(t, r.stdout, `"excerpt":`, "excerpt field")
		assertContains(t, r.stdout, `"content_length":`, "content length field")
		assertNotContains(t, r.stdout, tailSentinel, "excerpt drops the far end of long content")
		assertNotContains(t, r.stdout, content, "search never returns the full content")
		assertNotContains(t, r.stdout, `"content":`, "search has no content field")
		assertNotContains(t, r.stdout, `"metadata":`, "search never returns metadata")
		assertNotContains(t, r.stdout, `"score":`, "score appears only with a query")
		assertNotContains(t, r.stdout, `"query":`, "query is echoed only when non-empty")
	})

	t.Run("with query", func(t *testing.T) {
		dir := tempWorkdir(t)
		initProject(t, dir)

		tailSentinel := "QUERYTAILGONE"
		filler := strings.Repeat("filler ", 70)
		content := "needle " + filler + tailSentinel
		logAddEntry(t, dir, `{"actor":"excerpt-agent","content":"`+content+`"}`)

		r := runCLI(t, dir, "log", "search", `{"query":"needle"}`)
		assertExitZero(t, r, "search with query")
		assertContains(t, r.stdout, `"query": "needle"`, "query is echoed")
		assertContains(t, r.stdout, `"score":`, "score appears with a query")
		assertContains(t, r.stdout, `"excerpt":`, "excerpt field with a query")
		assertContains(t, r.stdout, "needle", "matched term in the excerpt")
		assertNotContains(t, r.stdout, tailSentinel, "snippet drops the far end of long content")
		assertNotContains(t, r.stdout, content, "search never returns the full content")
		assertNotContains(t, r.stdout, `"content":`, "search has no content field")
	})
}

// Search honors limit, offset, category, task_id, since, and until, and
// returns the newest entries first.
func TestLogSearch_Filters(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)
	seedLogSearchEntries(t, dir)

	t.Run("empty document lists newest first", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search", `{}`)
		assertExitZero(t, r, "empty search document")
		assertContains(t, r.stdout, `"total": 3`, "all entries are counted")

		newest := strings.Index(r.stdout, "gamma newest search content")
		oldest := strings.Index(r.stdout, "alpha oldest search content")
		if newest < 0 || oldest < 0 {
			t.Fatalf("expected both newest and oldest content in output:\n%s", r.stdout)
		}
		if newest > oldest {
			t.Errorf("expected newest-first ordering, but the oldest content appeared first:\n%s", r.stdout)
		}
	})

	t.Run("bare request uses defaults", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search")
		assertExitZero(t, r, "search with no arguments")
		assertContains(t, r.stdout, `"total": 3`, "bare request lists the newest entries")
		assertContains(t, r.stdout, "gamma newest search content", "bare request returns entries")
		assertContains(t, r.stdout, `"limit": 20`, "bare request uses the default limit")
	})

	t.Run("limit", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search", `{"limit":1}`)
		assertExitZero(t, r, "search limit 1")
		assertContains(t, r.stdout, `"limit": 1`, "limit echoed")
		assertContains(t, r.stdout, `"has_more": true`, "more entries remain")
	})

	t.Run("limit and offset", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search", `{"limit":1,"offset":2}`)
		assertExitZero(t, r, "search limit 1 offset 2")
		assertContains(t, r.stdout, `"offset": 2`, "offset echoed")
		assertContains(t, r.stdout, `"has_more": false`, "last window")
	})

	t.Run("offset past end", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search", `{"offset":10}`)
		assertExitZero(t, r, "search offset past end")
		assertContains(t, r.stdout, `"entries": []`, "empty entries array")
		assertContains(t, r.stdout, `"total": 3`, "total is still correct")
		assertContains(t, r.stdout, `"has_more": false`, "no more entries past the end")
	})

	t.Run("category", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search", `{"category":"build"}`)
		assertExitZero(t, r, "search by category")
		assertContains(t, r.stdout, `"total": 2`, "two build entries")
	})

	t.Run("task id", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search", `{"task_id":"task-a"}`)
		assertExitZero(t, r, "search by task_id")
		assertContains(t, r.stdout, `"total": 2`, "two entries for task-a")
	})

	t.Run("actor", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search", `{"actor":"agent-a"}`)
		assertExitZero(t, r, "search by actor")
		assertContains(t, r.stdout, `"total": 2`, "two entries for agent-a")
	})

	t.Run("time bounds", func(t *testing.T) {
		r := runCLI(t, dir, "log", "search",
			`{"since":"2026-01-02T00:00:00Z","until":"2026-01-02T23:59:59Z"}`)
		assertExitZero(t, r, "search by time bounds")
		assertContains(t, r.stdout, `"total": 1`, "one entry in the time window")
	})
}

// Out-of-range pagination values are rejected with INVALID_ARGUMENT,
// including an explicit limit 0 carried over from the service contract.
func TestLogSearch_InvalidArguments(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)
	seedLogSearchEntries(t, dir)

	cases := []struct {
		name string
		doc  string
		// fragment optionally asserts an extra stderr fragment.
		fragment string
	}{
		{"limit too large", `{"limit":1000}`, ""},
		{"negative offset", `{"offset":-1}`, ""},
		{"explicit limit zero", `{"limit":0}`, `"limit":0`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := runCLI(t, dir, "log", "search", tc.doc)
			assertExitNonZero(t, r, tc.name)
			if r.exitCode != 1 {
				t.Errorf("expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
			}
			assertContains(t, r.stderr, "INVALID_ARGUMENT", tc.name+" code")
			if tc.fragment != "" {
				assertContains(t, r.stderr, tc.fragment, tc.name+" offending value")
			}
		})
	}
}

// --------------------------------------------------------------------------
// log tail
// --------------------------------------------------------------------------

// Tail defaults to 10 entries and reports has_more; limit 1 returns one entry;
// an explicit limit 0 is rejected.
func TestLogTail_Defaults(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)
	seedLogTailEntries(t, dir)

	r := runCLI(t, dir, "log", "tail", `{}`)
	assertExitZero(t, r, "tail default")
	assertContains(t, r.stdout, `"count": 10`, "default count")
	assertContains(t, r.stdout, `"limit": 10`, "default limit")
	assertContains(t, r.stdout, `"has_more": true`, "more entries exist")
	assertContains(t, r.stdout, "tail-entry-11", "newest entry content")
	assertNotContains(t, r.stdout, "tail-entry-01", "eleventh entry is outside the window")
	assertNotContains(t, r.stdout, "tail-entry-00", "oldest entry is outside the window")

	one := runCLI(t, dir, "log", "tail", `{"limit":1}`)
	assertExitZero(t, one, "tail limit 1")
	assertContains(t, one.stdout, `"count": 1`, "one entry returned")
	assertContains(t, one.stdout, `"limit": 1`, "limit echoed")
	assertContains(t, one.stdout, `"has_more": true`, "more entries exist")
	assertContains(t, one.stdout, "tail-entry-11", "newest entry content")
	assertNotContains(t, one.stdout, "tail-entry-10", "second newest is outside the window")

	zero := runCLI(t, dir, "log", "tail", `{"limit":0}`)
	assertExitNonZero(t, zero, "tail limit 0")
	if zero.exitCode != 1 {
		t.Errorf("expected exit 1, got %d; output:\n%s", zero.exitCode, zero.combined)
	}
	assertContains(t, zero.stderr, "INVALID_ARGUMENT", "tail limit 0 code")
	assertContains(t, zero.stderr, `"limit":0`, "tail limit 0 value")
}

// Tail includes metadata as a JSON string, so the outer document stays flat.
func TestLogTail_MetadataIsString(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)
	logAddEntry(t, dir, `{"actor":"meta-agent","content":"metadata check entry","metadata":{"exit_code":1}}`)

	r := runCLI(t, dir, "log", "tail", `{}`)
	assertExitZero(t, r, "tail with metadata")
	assertContains(t, r.stdout, `"content": "metadata check entry"`, "full content is returned")
	assertContains(t, r.stdout, `"metadata": "{\"exit_code\":1}"`, "metadata is a JSON string")
}

// A tail of ten 4 KB entries stays under the 60 KB context ceiling.
func TestLogTail_OutputSizeGuard(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	content := strings.Repeat("a", 4096)
	for i := 0; i < 10; i++ {
		logAddEntry(t, dir, `{"actor":"size-agent","content":"`+content+`"}`)
	}

	r := runCLI(t, dir, "log", "tail", `{}`)
	assertExitZero(t, r, "tail size guard")
	assertContains(t, r.stdout, `"count": 10`, "ten entries returned")
	if len(r.stdout) >= 60*1024 {
		t.Errorf("tail output is %d bytes; expected less than %d", len(r.stdout), 60*1024)
	}
}

// --------------------------------------------------------------------------
// log help
// --------------------------------------------------------------------------

// The parent command prints help with no subcommand and with --help.
func TestLogHelp(t *testing.T) {
	dir := tempWorkdir(t)

	noSub := runCLI(t, dir, "log")
	assertExitZero(t, noSub, "log with no subcommand")
	assertContains(t, noSub.stdout, "append-only", "no-subcommand help states append-only")

	help := runCLI(t, dir, "log", "--help")
	assertExitZero(t, help, "log --help")
	assertContains(t, help.stdout, "build, test, error, decision, note", "help lists the five categories")
	assertContains(t, help.stdout, "append-only", "help states the append-only rule")
}
