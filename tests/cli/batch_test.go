//go:build integration

package cli_test

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// runCLIStdin runs the CLI with the supplied stdin in workdir.
func runCLIStdin(t *testing.T, workdir, input string, args ...string) cliResult {
	t.Helper()
	cmd := exec.Command(binaryPath, args...)
	cmd.Dir = workdir
	cmd.Stdin = strings.NewReader(input)

	scrubbed := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		key, _, ok := strings.Cut(kv, "=")
		if ok && (key == "TASKFLOW_DIR" || key == "PROJECT_ROOT") {
			continue
		}
		scrubbed = append(scrubbed, kv)
	}
	cmd.Env = scrubbed

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("failed to run taskflow: %v", err)
		}
	}

	return cliResult{
		stdout:   stdout.String(),
		stderr:   stderr.String(),
		combined: stdout.String() + stderr.String(),
		exitCode: exitCode,
	}
}

// TestBatchMixedSession checks ordered line numbers, a per-line failure, a
// blank line producing no output, and a malformed line that does not abort.
func TestBatchMixedSession(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	input := strings.Join([]string{
		`{"op":"add","doc":{"id":"b-1","title":"Batch one","description":"d"}}`,
		`{"op":"start","doc":{"id":"b-1","actor":"agent:a"}}`,
		`{"op":"bogus","doc":{}}`,
		`{"op":"list","doc":{}}`,
		`   `,
		`{bad json`,
	}, "\n") + "\n"

	r := runCLIStdin(t, dir, input, "batch")
	if r.exitCode != 1 {
		t.Fatalf("expected exit 1, got %d: %s", r.exitCode, r.combined)
	}

	assertContains(t, r.stdout, `"line":1`, "first line")
	assertContains(t, r.stdout, `"operation":"add"`, "add line")
	assertContains(t, r.stdout, `"operation":"start"`, "start line")
	assertContains(t, r.stdout, `"error_code":"INVALID_ARGUMENT"`, "unknown op error")
	assertContains(t, r.stdout, `"line":6`, "physical line number after a blank line")
	assertContains(t, r.stdout, `"has_more"`, "list line")
	assertNotContains(t, r.combined, "bad json", "line content is not echoed")

	order := []string{`"line":1`, `"line":2`, `"line":3`, `"line":4`, `"line":6`}
	last := -1
	for _, fragment := range order {
		index := strings.Index(r.stdout, fragment)
		if index <= last {
			t.Fatalf("responses are not in input order: %q at %d after %d\n%s", fragment, index, last, r.stdout)
		}
		last = index
	}
}

// TestBatchFailureDoesNotAbort checks that a failed start leaves nothing behind
// and a later add commits.
func TestBatchFailureDoesNotAbort(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	input := strings.Join([]string{
		`{"op":"start","doc":{"id":"missing","actor":"agent:a"}}`,
		`{"op":"add","doc":{"id":"b-ok","title":"Later add","description":"d"}}`,
	}, "\n") + "\n"

	r := runCLIStdin(t, dir, input, "batch")
	if r.exitCode != 1 {
		t.Fatalf("expected exit 1, got %d: %s", r.exitCode, r.combined)
	}
	assertContains(t, r.stdout, `"error_code":"RESOURCE_NOT_FOUND"`, "missing start")
	assertContains(t, r.stdout, `"line":2`, "later line committed")
	assertContains(t, r.stdout, `"operation":"add"`, "later add succeeded")

	listed := runCLI(t, dir, "list", `{"id":"b-ok"}`)
	assertExitZero(t, listed, "later add committed")
	assertContains(t, listed.stdout, `"id": "b-ok"`, "task row exists")
}

// TestBatchBlankLines checks that blank lines produce no output and exit 0.
func TestBatchBlankLines(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	r := runCLIStdin(t, dir, "\n   \n\t\n", "batch")
	assertExitZero(t, r, "blank lines")
	if strings.TrimSpace(r.stdout) != "" {
		t.Fatalf("expected no output, got %q", r.stdout)
	}
}

// TestBatchMalformedLineDoesNotAbort checks that a malformed line emits an
// error response and processing continues.
func TestBatchMalformedLineDoesNotAbort(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	input := "{not json\n" + `{"op":"add","doc":{"id":"b-after","title":"After","description":"d"}}` + "\n"
	r := runCLIStdin(t, dir, input, "batch")
	if r.exitCode != 1 {
		t.Fatalf("expected exit 1, got %d: %s", r.exitCode, r.combined)
	}
	assertContains(t, r.stdout, `"line":1`, "malformed line")
	assertContains(t, r.stdout, `"line":2`, "later line")
	assertContains(t, r.stdout, `"operation":"add"`, "later add succeeded")
}

// TestBatchOversizedLine checks the 1 MiB per-line cap.
func TestBatchOversizedLine(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	huge := strings.Repeat("x", (1<<20)+1)
	input := huge + "\n" + `{"op":"add","doc":{"id":"b-small","title":"Small","description":"d"}}` + "\n"
	r := runCLIStdin(t, dir, input, "batch")
	if r.exitCode != 1 {
		t.Fatalf("expected exit 1, got %d", r.exitCode)
	}
	assertContains(t, r.stdout, `"line":1`, "oversized line")
	assertContains(t, r.stdout, "1 MiB", "oversized message")
	assertContains(t, r.stdout, `"operation":"add"`, "following line still runs")
}
