//go:build integration

package cli_test

import (
	"testing"
)

// listOne returns the single-task list output for id.
func listOne(t *testing.T, dir, id string) string {
	t.Helper()
	r := runCLI(t, dir, "list", `{"id":"`+id+`"}`)
	assertExitZero(t, r, "list "+id)
	return r.combined
}

// TestBlock_DoneTaskRejected pins the status guard: a done task cannot be
// blocked, and the error carries the allowed source statuses.
func TestBlock_DoneTaskRejected(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"blk-done","title":"Done Task","milestone":"v1","actor":"tester","description":"done desc"}`)

	r := runCLI(t, dir, "complete", `{"id":"blk-done"}`)
	assertExitZero(t, r, "complete before block")

	r = runCLI(t, dir, "block", `{"id":"blk-done","reason":"too late"}`)
	if r.exitCode == 0 {
		t.Fatalf("blocking a done task succeeded: %s", r.combined)
	}
	assertContains(t, r.combined, "INVALID_STATUS_TRANSITION", "error code")
	assertContains(t, r.combined, `"current_status":"done"`, "current status")
	assertContains(t, r.combined, `"allowed_statuses":["todo","in_progress"]`, "allowed source statuses")
}

// TestBlock_BlockedTaskRejected pins that a blocked task cannot be blocked a
// second time.
func TestBlock_BlockedTaskRejected(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"blk-twice","title":"Block Twice","milestone":"v1","actor":"tester","description":"desc"}`)

	r := runCLI(t, dir, "block", `{"id":"blk-twice","reason":"first reason"}`)
	assertExitZero(t, r, "first block")

	r = runCLI(t, dir, "block", `{"id":"blk-twice","reason":"second reason"}`)
	if r.exitCode == 0 {
		t.Fatalf("blocking a blocked task succeeded: %s", r.combined)
	}
	assertContains(t, r.combined, "INVALID_STATUS_TRANSITION", "error code")
	assertContains(t, r.combined, `"current_status":"blocked"`, "current status")
	assertContains(t, r.combined, `"allowed_statuses":["todo","in_progress"]`, "allowed source statuses")
}

// TestBlock_LeavesDescriptionUnchanged pins that block never rewrites the
// description; the old [BLOCKED: ...] suffix is gone.
func TestBlock_LeavesDescriptionUnchanged(t *testing.T) {
	dir := tempWorkdir(t)
	original := "Keep this description exactly."
	addTask(t, dir, `{"id":"blk-desc","title":"Description Task","milestone":"v1","actor":"tester","description":"`+original+`"}`)

	r := runCLI(t, dir, "block", `{"id":"blk-desc","reason":"Waiting on API"}`)
	assertExitZero(t, r, "block")

	listed := listOne(t, dir, "blk-desc")
	assertContains(t, listed, original, "description preserved")
	assertNotContains(t, listed, "[BLOCKED", "no description suffix")
	assertContains(t, listed, "Waiting on API", "reason recorded in block_reasons")
}

// TestBlock_BlockReasonFilter pins the block_reason filter and its literal
// handling of '%' and '_'.
func TestBlock_BlockReasonFilter(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"blk-pct","title":"Percent Task","milestone":"v1","actor":"tester","description":"desc"}`)
	addTask(t, dir, `{"id":"blk-x","title":"Lookalike Task","milestone":"v1","actor":"tester","description":"desc"}`)
	addTask(t, dir, `{"id":"blk-us","title":"Underscore Task","milestone":"v1","actor":"tester","description":"desc"}`)
	addTask(t, dir, `{"id":"blk-ux","title":"Underscore Lookalike","milestone":"v1","actor":"tester","description":"desc"}`)

	assertExitZero(t, runCLI(t, dir, "block", `{"id":"blk-pct","reason":"100% done"}`), "block percent task")
	assertExitZero(t, runCLI(t, dir, "block", `{"id":"blk-x","reason":"100x done"}`), "block lookalike task")
	assertExitZero(t, runCLI(t, dir, "block", `{"id":"blk-us","reason":"waiting_on API"}`), "block underscore task")
	assertExitZero(t, runCLI(t, dir, "block", `{"id":"blk-ux","reason":"waitingXon API"}`), "block underscore lookalike")

	r := runCLI(t, dir, "list", `{"block_reason":"100%"}`)
	assertExitZero(t, r, "filter 100%")
	assertContains(t, r.combined, `"id": "blk-pct"`, "percent reason matches")
	assertNotContains(t, r.combined, `"id": "blk-x"`, "percent is literal")

	r = runCLI(t, dir, "list", `{"block_reason":"waiting_on"}`)
	assertExitZero(t, r, "filter waiting_on")
	assertContains(t, r.combined, `"id": "blk-us"`, "underscore reason matches")
	assertNotContains(t, r.combined, `"id": "blk-ux"`, "underscore is literal")

	// A reason that matches no task returns an empty collection, exit 0.
	r = runCLI(t, dir, "list", `{"block_reason":"no-such-reason"}`)
	assertExitZero(t, r, "filter with no match")
	assertContains(t, r.combined, `"total": 0`, "no matches")
	assertContains(t, r.combined, `"tasks": []`, "empty collection is []")
}

// TestUnblock_ReturnsTodoAndClearsReasons pins the unblock result: status
// returns to todo and block_reasons is cleared.
func TestUnblock_ReturnsTodoAndClearsReasons(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"unblk-clear","title":"Unblock Clear","milestone":"v1","actor":"tester","description":"desc"}`)

	assertExitZero(t, runCLI(t, dir, "block", `{"id":"unblk-clear","reason":"waiting on API"}`), "block")

	r := runCLI(t, dir, "unblock", `{"id":"unblk-clear"}`)
	assertExitZero(t, r, "unblock")
	assertContains(t, r.combined, "Task unblocked successfully", "success message")
	assertContains(t, r.combined, "todo", "result status")

	listed := listOne(t, dir, "unblk-clear")
	assertContains(t, listed, `"status": "todo"`, "stored status")
	assertNotContains(t, listed, `"block_reasons"`, "block reasons cleared")
	assertNotContains(t, listed, "waiting on API", "reason no longer recorded")
}

// TestUnblock_StaleExpectedVersion pins the version guard on unblock.
func TestUnblock_StaleExpectedVersion(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"unblk-ver","title":"Unblock Version","milestone":"v1","actor":"tester","description":"desc"}`)

	// add inserts version 0; block bumps it to 1.
	assertExitZero(t, runCLI(t, dir, "block", `{"id":"unblk-ver","reason":"waiting"}`), "block")

	r := runCLI(t, dir, "unblock", `{"id":"unblk-ver","expected_version":0}`)
	if r.exitCode == 0 {
		t.Fatalf("stale expected_version unblock succeeded: %s", r.combined)
	}
	assertContains(t, r.combined, "RESOURCE_CONFLICT", "error code")
	assertContains(t, r.combined, `"reason":"version_mismatch"`, "conflict reason")
	assertContains(t, listOne(t, dir, "unblk-ver"), `"status": "blocked"`, "task unchanged")

	r = runCLI(t, dir, "unblock", `{"id":"unblk-ver","expected_version":1}`)
	assertExitZero(t, r, "current expected_version unblock")
	assertContains(t, r.combined, "Task unblocked successfully", "success message")
	assertContains(t, listOne(t, dir, "unblk-ver"), `"status": "todo"`, "unblocked")
}
