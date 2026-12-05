//go:build integration

package cli_test

import "testing"

func TestList_StatusArrayUnion(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"arr-todo","title":"Arr Todo","description":"d"}`)
	addTask(t, dir, `{"id":"arr-progress","title":"Arr Progress","description":"d"}`)
	r := runCLI(t, dir, "update", `{"id":"arr-progress","status":"in_progress"}`)
	assertExitZero(t, r, "move arr-progress to in_progress")
	addTask(t, dir, `{"id":"arr-done","title":"Arr Done","description":"d"}`)
	r = runCLI(t, dir, "complete", `{"id":"arr-done"}`)
	assertExitZero(t, r, "complete arr-done")

	r = runCLI(t, dir, "list", `{"status":["todo","in_progress"]}`)
	assertExitZero(t, r, "list with status array union")
	assertContains(t, r.combined, `"id": "arr-todo"`, "todo task is included")
	assertContains(t, r.combined, `"id": "arr-progress"`, "in_progress task is included")
	assertNotContains(t, r.combined, "arr-done", "done task is excluded")
}

func TestList_StatusAllMixedRejected(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"mix-1","title":"Mix Task","description":"d"}`)

	r := runCLI(t, dir, "list", `{"status":["all","todo"]}`)
	assertExitNonZero(t, r, "mixed all+todo must be rejected")
	assertContains(t, r.combined, "INVALID_ARGUMENT", "validation error code")
}

func TestList_StatusEmptyArrayRejected(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	r := runCLI(t, dir, "list", `{"status":[]}`)
	assertExitNonZero(t, r, "empty status array must be rejected")
	assertContains(t, r.combined, "INVALID_ARGUMENT", "validation error code")
}

func TestList_TwoTermQuery(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"q-both","title":"anchor resolve here","description":"d"}`)
	addTask(t, dir, `{"id":"q-anchor","title":"anchor only","description":"d"}`)
	addTask(t, dir, `{"id":"q-resolve","title":"resolve only","description":"d"}`)

	r := runCLI(t, dir, "list", `{"query":"anchor resolve"}`)
	assertExitZero(t, r, "two-term query list")
	assertContains(t, r.combined, `"id": "q-both"`, "task matching both terms is included")
	assertNotContains(t, r.combined, "q-anchor", "task matching one term is excluded")
	assertNotContains(t, r.combined, "q-resolve", "task matching one term is excluded")
}

func TestList_LiteralPercentQuery(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"pct-yes","title":"100% done","description":"d"}`)
	addTask(t, dir, `{"id":"pct-no","title":"100x done","description":"d"}`)

	r := runCLI(t, dir, "list", `{"query":"100%"}`)
	assertExitZero(t, r, "literal percent query list")
	assertContains(t, r.combined, "pct-yes", "literal match is included")
	assertNotContains(t, r.combined, "pct-no", "wildcard-style match is excluded")
}

func TestList_SprintRoundTrip(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"spr-1","title":"Sprint task","description":"d","sprint":"s1"}`)
	addTask(t, dir, `{"id":"spr-2","title":"Other task","description":"d","sprint":"s2"}`)

	r := runCLI(t, dir, "list", `{"sprint":"s1"}`)
	assertExitZero(t, r, "list sprint s1")
	assertContains(t, r.combined, "spr-1", "s1 task is included")
	assertContains(t, r.combined, `"sprint": "s1"`, "sprint field round-trips")
	assertNotContains(t, r.combined, "spr-2", "s2 task is excluded")

	r = runCLI(t, dir, "list", `{"sprint":"s2"}`)
	assertExitZero(t, r, "list sprint s2")
	assertContains(t, r.combined, "spr-2", "s2 task is included")
	assertNotContains(t, r.combined, "spr-1", "s1 task is excluded")
}

func TestList_LimitOutOfRangeRejected(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"lim-1","title":"Limit Task","description":"d"}`)

	r := runCLI(t, dir, "list", `{"limit":0}`)
	assertExitNonZero(t, r, "limit 0 must be rejected")
	assertContains(t, r.combined, "INVALID_ARGUMENT", "validation error code for limit 0")
	assertContains(t, r.combined, `"limit"`, "error names the limit field")

	r = runCLI(t, dir, "list", `{"limit":101}`)
	assertExitNonZero(t, r, "limit 101 must be rejected")
	assertContains(t, r.combined, "INVALID_ARGUMENT", "validation error code for limit 101")
}
