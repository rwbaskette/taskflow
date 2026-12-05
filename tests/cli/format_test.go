//go:build integration

package cli_test

import (
	"path/filepath"
	"testing"
)

// TestFormatJSONEnvelopes covers the documented --format json documents for
// every state-changing command that exists in this milestone, plus list,
// reset-timedout, version, where, init, and tool-wrapper.
func TestFormatJSONEnvelopes(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	// add: text mode stays the default and keeps the prose.
	r := runCLI(t, dir, "add", `{"id":"fmt-1","title":"Format one","description":"d1","milestone":"m1"}`)
	assertExitZero(t, r, "add text")
	assertContains(t, r.stdout, "Task added successfully:", "text add prose")

	// add under --format json.
	r = runCLI(t, dir, "add", "--format", "json", `{"id":"fmt-2","title":"Format two","description":"d2"}`)
	assertExitZero(t, r, "add json")
	assertContains(t, r.stdout, `{"status":"ok","operation":"add","task":{`, "add envelope")
	assertContains(t, r.stdout, `"id":"fmt-2"`, "add id")
	assertContains(t, r.stdout, `"version":0`, "add version")

	// update.
	r = runCLI(t, dir, "update", "--format", "json", `{"id":"fmt-2","title":"Format two updated"}`)
	assertExitZero(t, r, "update json")
	assertContains(t, r.stdout, `"operation":"update"`, "update envelope")
	assertContains(t, r.stdout, `"version":1`, "update bumps version")

	// start and touch.
	r = runCLI(t, dir, "start", "--format", "json", `{"id":"fmt-1","actor":"agent:a"}`)
	assertExitZero(t, r, "start json")
	assertContains(t, r.stdout, `"operation":"start"`, "start envelope")
	assertContains(t, r.stdout, `"status":"in_progress"`, "start status")
	assertContains(t, r.stdout, `"actor":"agent:a"`, "start owner")
	assertContains(t, r.stdout, `"lease_until":"`, "start lease")

	r = runCLI(t, dir, "touch", "--format", "json", `{"id":"fmt-1","actor":"agent:a","lease_minutes":60}`)
	assertExitZero(t, r, "touch json")
	assertContains(t, r.stdout, `"operation":"touch"`, "touch envelope")

	// complete.
	r = runCLI(t, dir, "complete", "--format", "json", `{"id":"fmt-1"}`)
	assertExitZero(t, r, "complete json")
	assertContains(t, r.stdout, `"operation":"complete"`, "complete envelope")
	assertContains(t, r.stdout, `"status":"done"`, "complete status")
	assertNotContains(t, r.stdout, `"lease_until"`, "complete clears lease")

	// block and unblock.
	r = runCLI(t, dir, "block", "--format", "json", `{"id":"fmt-2","reason":"waiting on API"}`)
	assertExitZero(t, r, "block json")
	assertContains(t, r.stdout, `"operation":"block"`, "block envelope")
	assertContains(t, r.stdout, `"block_reasons":["waiting on API"]`, "block reasons")
	assertNotContains(t, r.stdout, `[BLOCKED`, "block does not touch description text")

	r = runCLI(t, dir, "unblock", "--format", "json", `{"id":"fmt-2"}`)
	assertExitZero(t, r, "unblock json")
	assertContains(t, r.stdout, `"operation":"unblock"`, "unblock envelope")
	assertContains(t, r.stdout, `"status":"todo"`, "unblock status")

	// delete and restore.
	r = runCLI(t, dir, "delete", "--format", "json", `{"id":"fmt-2"}`)
	assertExitZero(t, r, "delete json")
	assertContains(t, r.stdout, `"operation":"delete"`, "delete envelope")
	assertContains(t, r.stdout, `"deleted_on":"`, "delete timestamp is RFC3339")
	assertNotContains(t, r.stdout, `"task"`, "delete document has no task object")

	r = runCLI(t, dir, "restore", "--format", "json", `{"id":"fmt-2"}`)
	assertExitZero(t, r, "restore json")
	assertContains(t, r.stdout, `"operation":"restore"`, "restore envelope")

	// list is always JSON and uses snake_case and has_more.
	r = runCLI(t, dir, "list", `{}`)
	assertExitZero(t, r, "list")
	assertContains(t, r.stdout, `"has_more"`, "list has_more")
	assertNotContains(t, r.stdout, `"hasMore"`, "list has no camelCase")
	assertNotContains(t, r.stdout, `"LastUpdated"`, "list has no PascalCase")

	// reset-timedout keeps an empty document.
	r = runCLI(t, dir, "reset-timedout", "--format", "json", `{}`)
	assertExitZero(t, r, "reset json")
	assertContains(t, r.stdout, `"operation":"reset-timedout"`, "reset envelope")
	assertContains(t, r.stdout, `"count":0`, "reset count")
	assertContains(t, r.stdout, `"tasks":[]`, "reset tasks is []")

	// version is database-free and JSON-capable.
	r = runCLI(t, dir, "version", "--format", "json")
	assertExitZero(t, r, "version json")
	assertContains(t, r.stdout, `{"version":"`, "version document")

	// where emits its document.
	r = runCLI(t, dir, "where", "--format", "json")
	assertExitZero(t, r, "where json")
	assertContains(t, r.stdout, `"anchor_kind":"dir"`, "where anchor kind")
	assertContains(t, r.stdout, `"database_exists":true`, "where database exists")
	assertContains(t, r.stdout, `"search_chain":[`, "where chain")

	// init emits its document.
	r = runCLI(t, dir, "init", "--format", "json")
	assertExitZero(t, r, "init json")
	assertContains(t, r.stdout, `"operation":"init"`, "init operation")
	assertContains(t, r.stdout, `"action":"exists"`, "init action")
	assertContains(t, r.stdout, `"db":"`, "init db")

	// tool-wrapper only emits a document when it writes a file.
	out := filepath.Join("out", "taskflow.ts")
	r = runCLI(t, dir, "tool-wrapper", "--format", "json", "--output", out)
	assertExitZero(t, r, "tool-wrapper json")
	assertContains(t, r.stdout, `"operation":"tool-wrapper"`, "tool-wrapper envelope")
	assertContains(t, r.stdout, `"path":"`, "tool-wrapper path")
}

// TestFormatInvalidAndEnv covers the invalid-format error and the
// TASKFLOW_FORMAT environment variable.
func TestFormatInvalidAndEnv(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	r := runCLI(t, dir, "list", "--format", "yaml", `{}`)
	assertError(t, r, "invalid format")
	assertContains(t, r.stderr, "INVALID_ARGUMENT", "invalid format code")
	assertContains(t, r.stderr, `"format":"yaml"`, "invalid format value")

	// The flag wins over the environment variable.
	r = runCLIWithEnv(t, dir, []string{"TASKFLOW_FORMAT=json"}, "version")
	assertExitZero(t, r, "TASKFLOW_FORMAT json")
	assertContains(t, r.stdout, `{"version":"`, "env selects json")

	r = runCLIWithEnv(t, dir, []string{"TASKFLOW_FORMAT=json"}, "add", `{"id":"env-1","title":"Env","description":"d"}`)
	assertExitZero(t, r, "env add json")
	assertContains(t, r.stdout, `"operation":"add"`, "env add envelope")

	r = runCLIWithEnv(t, dir, []string{"TASKFLOW_FORMAT=json"}, "version", "--format", "text")
	assertExitZero(t, r, "flag wins")
	assertContains(t, r.stdout, "taskflow version ", "flag overrides env")
	assertNotContains(t, r.stdout, `{"version"`, "text wins over env")
}
