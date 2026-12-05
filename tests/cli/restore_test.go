//go:build integration

package cli_test

import (
	"strings"
	"testing"
	"time"
)

// TestRestoreCLI_Success pins the restore happy path: a deleted task comes
// back with its stored data, status todo, and a bumped version.
func TestRestoreCLI_Success(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"restore-cli-1","title":"Restore CLI","description":"d"}`)

	r := runCLI(t, dir, "delete", `{"id":"restore-cli-1"}`)
	assertExitZero(t, r, "delete before restore")

	r = runCLI(t, dir, "restore", `{"id":"restore-cli-1"}`)
	assertExitZero(t, r, "restore")
	assertContains(t, r.stdout, "Task restored successfully:", "success message")
	assertContains(t, r.stdout, "  ID: restore-cli-1", "restored id")
	assertContains(t, r.stdout, "  Title: Restore CLI", "restored title")
	assertContains(t, r.stdout, "  Status: todo", "restored status")
	assertContains(t, r.stdout, "  Version: ", "restored version")

	r = runCLI(t, dir, "list", `{"id":"restore-cli-1"}`)
	assertExitZero(t, r, "list after restore")
	assertContains(t, r.stdout, `"id": "restore-cli-1"`, "task is live again")
}

// TestRestoreCLI_IDInUse pins the conflict when a live task already uses the
// soft-deleted ID.
func TestRestoreCLI_IDInUse(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"restore-cli-2","title":"Reused ID","description":"d"}`)

	assertExitZero(t, runCLI(t, dir, "delete", `{"id":"restore-cli-2"}`), "delete first copy")
	addTask(t, dir, `{"id":"restore-cli-2","title":"Live copy","description":"d"}`)

	r := runCLI(t, dir, "restore", `{"id":"restore-cli-2"}`)
	if r.exitCode == 0 {
		t.Fatalf("restore over a live task succeeded: %s", r.combined)
	}
	assertContains(t, r.stderr, "RESOURCE_CONFLICT", "error code")
	assertContains(t, r.stderr, `"reason":"id_in_use"`, "conflict reason")
	assertContains(t, r.stderr, "Task restore-cli-2 already exists in tasks; delete it before restoring.", "conflict message")
}

// TestRestoreCLI_NotFound pins RESOURCE_NOT_FOUND for an unknown ID.
func TestRestoreCLI_NotFound(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	r := runCLI(t, dir, "restore", `{"id":"restore-cli-ghost"}`)
	if r.exitCode == 0 {
		t.Fatalf("restoring a missing task succeeded: %s", r.combined)
	}
	assertContains(t, r.stderr, "RESOURCE_NOT_FOUND", "error code")
}

// TestListCLI_DeletedBranch pins that list with deleted:true returns the
// deleted snapshots newest-first and that the live list omits them.
func TestListCLI_DeletedBranch(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"del-cli-1","title":"Deleted One","description":"d"}`)
	addTask(t, dir, `{"id":"del-cli-2","title":"Deleted Two","description":"d"}`)

	assertExitZero(t, runCLI(t, dir, "delete", `{"id":"del-cli-1"}`), "delete del-cli-1")
	time.Sleep(1100 * time.Millisecond)
	assertExitZero(t, runCLI(t, dir, "delete", `{"id":"del-cli-2"}`), "delete del-cli-2")

	r := runCLI(t, dir, "list", `{"deleted":true}`)
	assertExitZero(t, r, "list deleted")
	assertContains(t, r.stdout, `"deleted": true`, "deleted envelope key")
	assertContains(t, r.stdout, `"deleted_on"`, "deleted timestamp")
	assertContains(t, r.stdout, `"id": "del-cli-1"`, "first deleted task")
	assertContains(t, r.stdout, `"id": "del-cli-2"`, "second deleted task")

	newest := strings.Index(r.stdout, `"id": "del-cli-2"`)
	oldest := strings.Index(r.stdout, `"id": "del-cli-1"`)
	if newest < 0 || oldest < 0 || newest >= oldest {
		t.Errorf("deleted list is not newest-first: del-cli-2 at %d, del-cli-1 at %d", newest, oldest)
	}

	r = runCLI(t, dir, "list", `{}`)
	assertExitZero(t, r, "live list")
	assertNotContains(t, r.stdout, `"id": "del-cli-1"`, "deleted task absent from live list")
	assertNotContains(t, r.stdout, `"id": "del-cli-2"`, "deleted task absent from live list")
}
