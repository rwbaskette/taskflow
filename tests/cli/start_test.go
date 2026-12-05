//go:build integration

package cli_test

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestStartCLI_Success checks the text output of a successful claim.
func TestStartCLI_Success(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"s1","title":"Start me","description":"d","milestone":"v1"}`)

	r := runCLI(t, dir, "start", `{"id":"s1","actor":"agent:a"}`)
	assertExitZero(t, r, "start")

	for _, want := range []string{
		"Task started successfully:",
		"  ID: s1",
		"  Title: Start me",
		"  Status: in_progress",
		"  Owner: agent:a",
		"  Lease Until: ",
	} {
		assertContains(t, r.stdout, want, "start success output")
	}
}

// TestStartCLI_DoubleStart checks that the second start loses the claim.
func TestStartCLI_DoubleStart(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"s1","title":"Start me","description":"d","milestone":"v1"}`)

	first := runCLI(t, dir, "start", `{"id":"s1","actor":"agent:a"}`)
	assertExitZero(t, first, "first start")

	second := runCLI(t, dir, "start", `{"id":"s1","actor":"agent:b"}`)
	if second.exitCode != 1 {
		t.Fatalf("second start: expected exit 1, got %d; output:\n%s", second.exitCode, second.combined)
	}
	for _, want := range []string{
		"INVALID_STATUS_TRANSITION",
		`"current_status":"in_progress"`,
		`"allowed_statuses":["todo"]`,
		`"actor":"agent:a"`,
		"Task s1 is in 'in_progress' status and cannot be started. Only tasks in 'todo' status can be started.",
	} {
		assertContains(t, second.stderr, want, "lost claim error")
	}
}

// TestStartCLI_MissingActor checks the required actor field.
func TestStartCLI_MissingActor(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"s1","title":"Start me","description":"d","milestone":"v1"}`)

	r := runCLI(t, dir, "start", `{"id":"s1"}`)
	if r.exitCode != 1 {
		t.Fatalf("missing actor: expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stderr, "MISSING_ARGUMENT", "missing actor error code")
	assertContains(t, r.stderr, "actor", "missing actor field name")
}

// TestStartCLI_ExpectedVersionConflict checks the CAS guard on a todo task.
func TestStartCLI_ExpectedVersionConflict(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"s1","title":"Start me","description":"d","milestone":"v1"}`)

	r := runCLI(t, dir, "start", `{"id":"s1","actor":"agent:a","expected_version":3}`)
	if r.exitCode != 1 {
		t.Fatalf("expected version conflict: expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
	}
	for _, want := range []string{
		"RESOURCE_CONFLICT",
		`"reason":"version_mismatch"`,
		`"expected_version":3`,
		`"current_version":0`,
	} {
		assertContains(t, r.stderr, want, "version conflict error")
	}
}

// TestStartCLI_LeaseMinutes checks the lease stamp shape and the lease bounds.
func TestStartCLI_LeaseMinutes(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"s1","title":"Start me","description":"d","milestone":"v1"}`)

	r := runCLI(t, dir, "start", `{"id":"s1","actor":"agent:a","lease_minutes":60}`)
	assertExitZero(t, r, "start with 60 minute lease")

	const marker = "  Lease Until: "
	idx := strings.Index(r.stdout, marker)
	if idx < 0 {
		t.Fatalf("lease marker %q not found in output:\n%s", marker, r.stdout)
	}
	rest := r.stdout[idx+len(marker):]
	if nl := strings.IndexAny(rest, "\r\n"); nl >= 0 {
		rest = rest[:nl]
	}
	stamp := strings.TrimSpace(rest)
	if len(stamp) != 20 {
		t.Fatalf("expected a 20-character RFC3339 lease stamp, got %q (len %d)", stamp, len(stamp))
	}

	invalidLeases := []string{
		`{"id":"s1","actor":"agent:a","lease_minutes":0}`,
		`{"id":"s1","actor":"agent:a","lease_minutes":1441}`,
	}
	for _, input := range invalidLeases {
		input := input
		t.Run(input, func(t *testing.T) {
			dir := tempWorkdir(t)
			addTask(t, dir, `{"id":"s1","title":"Start me","description":"d","milestone":"v1"}`)

			r := runCLI(t, dir, "start", input)
			if r.exitCode != 1 {
				t.Fatalf("invalid lease: expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
			}
			assertContains(t, r.stderr, "INVALID_ARGUMENT", "invalid lease error code")
			assertContains(t, r.stderr, `"lease_minutes"`, "invalid lease field name")
		})
	}
}

// TestStartCLI_TwoProcessesSingleWinner is the SPEC 14.7 multi-process proof:
// two concurrent child processes race for one task and exactly one wins.
func TestStartCLI_TwoProcessesSingleWinner(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"race","title":"Race","description":"d","milestone":"v1"}`)

	scrubbed := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		key, _, ok := strings.Cut(kv, "=")
		if ok && (key == "TASKFLOW_DIR" || key == "PROJECT_ROOT") {
			continue
		}
		scrubbed = append(scrubbed, kv)
	}

	type child struct {
		cmd    *exec.Cmd
		stdout bytes.Buffer
		stderr bytes.Buffer
	}

	actors := []string{"agent:a", "agent:b"}
	children := make([]*child, 0, len(actors))
	for _, actor := range actors {
		c := &child{}
		c.cmd = exec.Command(binaryPath, "start", `{"id":"race","actor":"`+actor+`"}`)
		c.cmd.Dir = dir
		c.cmd.Env = scrubbed
		c.cmd.Stdout = &c.stdout
		c.cmd.Stderr = &c.stderr
		if err := c.cmd.Start(); err != nil {
			t.Fatalf("failed to start child process for %s: %v", actor, err)
		}
		children = append(children, c)
	}

	exitCodes := make([]int, len(children))
	for i, c := range children {
		err := c.cmd.Wait()
		if err == nil {
			exitCodes[i] = 0
			continue
		}
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("child process %d did not run: %v", i, err)
		}
		exitCodes[i] = exitErr.ExitCode()
	}

	winners := 0
	losers := 0
	for i, code := range exitCodes {
		switch code {
		case 0:
			winners++
		case 1:
			losers++
			assertContains(t, children[i].stderr.String(), "INVALID_STATUS_TRANSITION", "losing process error")
		}
	}
	if winners != 1 || losers != 1 {
		t.Fatalf("expected exactly one winner and one loser, got exit codes %v (stdout a=%q stdout b=%q stderr a=%q stderr b=%q)",
			exitCodes, children[0].stdout.String(), children[1].stdout.String(), children[0].stderr.String(), children[1].stderr.String())
	}
}

// TestStartCLI_AnchorMissingIsPlainTextExit2 checks the missing-anchor path.
func TestStartCLI_AnchorMissingIsPlainTextExit2(t *testing.T) {
	dir := tempWorkdir(t)
	r := runCLI(t, dir, "start", `{"id":"s1","actor":"agent:a"}`)
	if r.exitCode != 2 {
		t.Fatalf("missing anchor: expected exit 2, got %d; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stderr, "no .taskflow anchor found", "missing anchor message")
}
