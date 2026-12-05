//go:build integration

package cli_test

import (
	"strings"
	"testing"
)

// TestTouchCLI_Success checks the text output of a successful lease extension.
func TestTouchCLI_Success(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"t1","title":"Touch me","description":"d","milestone":"v1"}`)

	start := runCLI(t, dir, "start", `{"id":"t1","actor":"agent:a"}`)
	assertExitZero(t, start, "start before touch")

	r := runCLI(t, dir, "touch", `{"id":"t1","actor":"agent:a"}`)
	assertExitZero(t, r, "touch")

	for _, want := range []string{
		"Task touched successfully:",
		"  ID: t1",
		"  Owner: agent:a",
		"  Lease Until: ",
	} {
		assertContains(t, r.stdout, want, "touch success output")
	}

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
}

// TestTouchCLI_WrongOwner checks that a non-owner cannot extend the lease.
func TestTouchCLI_WrongOwner(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"t1","title":"Touch me","description":"d","milestone":"v1"}`)

	start := runCLI(t, dir, "start", `{"id":"t1","actor":"agent:a"}`)
	assertExitZero(t, start, "start before touch")

	r := runCLI(t, dir, "touch", `{"id":"t1","actor":"agent:b"}`)
	if r.exitCode != 1 {
		t.Fatalf("wrong owner: expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
	}
	for _, want := range []string{
		"RESOURCE_CONFLICT",
		`"reason":"owner_mismatch"`,
		`"current_actor":"agent:a"`,
		"Task t1 is leased by agent:a; only the lease owner can extend it.",
	} {
		assertContains(t, r.stderr, want, "wrong owner error")
	}
}

// TestTouchCLI_ExpiredLease checks that an in_progress task with no lease
// cannot be touched.
func TestTouchCLI_ExpiredLease(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"t1","title":"Touch me","description":"d","milestone":"v1"}`)

	upd := runCLI(t, dir, "update", `{"id":"t1","status":"in_progress","actor":"agent:a"}`)
	assertExitZero(t, upd, "update to in_progress")

	r := runCLI(t, dir, "touch", `{"id":"t1","actor":"agent:a"}`)
	if r.exitCode != 1 {
		t.Fatalf("expired lease: expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
	}
	for _, want := range []string{
		"RESOURCE_CONFLICT",
		`"reason":"lease_expired"`,
		`"lease_until":null`,
		"Task t1 has an expired lease; reset it and start again.",
	} {
		assertContains(t, r.stderr, want, "expired lease error")
	}
}

// TestTouchCLI_WrongStatus checks that a todo task cannot be touched.
func TestTouchCLI_WrongStatus(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"t1","title":"Touch me","description":"d","milestone":"v1"}`)

	r := runCLI(t, dir, "touch", `{"id":"t1","actor":"agent:a"}`)
	if r.exitCode != 1 {
		t.Fatalf("wrong status: expected exit 1, got %d; output:\n%s", r.exitCode, r.combined)
	}
	for _, want := range []string{
		"INVALID_STATUS_TRANSITION",
		`"current_status":"todo"`,
		`"allowed_statuses":["in_progress"]`,
		"Task t1 is in 'todo' status and cannot be touched. Only tasks in 'in_progress' status can be touched.",
	} {
		assertContains(t, r.stderr, want, "wrong status error")
	}
}
