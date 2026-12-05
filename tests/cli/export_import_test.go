//go:build integration

package cli_test

// End-to-end tests for `taskflow export` and `taskflow import` (SPEC 8.16,
// 8.17). Assertions use distinctive output fragments and exit codes; the suite
// never unmarshals a JSON document.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

func TestExportImport_RoundTripFile(t *testing.T) {
	source := tempWorkdir(t)
	initProject(t, source)
	for _, id := range []string{"e-1", "e-2"} {
		r := runCLI(t, source, "add", fmt.Sprintf(`{"id":%q,"title":"Task %s","description":"detail"}`, id, id))
		assertExitZero(t, r, "setup add "+id)
	}
	logAdd := runCLI(t, source, "log", "add", `{"actor":"build-agent","content":"round trip entry"}`)
	assertExitZero(t, logAdd, "setup log add")

	backup := filepath.Join(source, "backup.json")
	exported := runCLI(t, source, "export", fmt.Sprintf(`{"path":%q}`, backup))
	assertExitZero(t, exported, "export to file")
	assertContains(t, exported.stdout, "Exported 2 tasks, 0 deleted tasks, and 1 log entry to ", "export prose")

	data, err := os.ReadFile(backup)
	if err != nil {
		t.Fatalf("read export file: %v", err)
	}
	document := string(data)
	assertContains(t, document, `"format": "taskflow-export"`, "export format")
	assertContains(t, document, `"format_version": 1`, "export format version")
	assertContains(t, document, `"deleted_tasks": []`, "export empty deleted list")
	timePattern := regexp.MustCompile(`"created": "\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z"`)
	if !timePattern.MatchString(document) {
		t.Errorf("exported timestamps are not RFC3339 UTC seconds:\n%s", document)
	}

	target := tempWorkdir(t)
	initProject(t, target)
	imported := runCLI(t, target, "import", fmt.Sprintf(`{"path":%q}`, backup))
	assertExitZero(t, imported, "import merge")
	assertContains(t, imported.stdout, `"status":"ok"`, "import status")
	assertContains(t, imported.stdout, `"operation":"import"`, "import operation")
	assertContains(t, imported.stdout, `"mode":"merge"`, "import mode")
	assertContains(t, imported.stdout, `"inserted":2`, "import task count")

	listed := runCLI(t, target, "list", "{}")
	assertExitZero(t, listed, "list after import")
	assertContains(t, listed.stdout, `"e-1"`, "first imported task")
	assertContains(t, listed.stdout, `"e-2"`, "second imported task")

	tail := runCLI(t, target, "log", "tail", "{}")
	assertExitZero(t, tail, "log tail after import")
	assertContains(t, tail.stdout, "round trip entry", "imported log content")
}

func TestExportImport_StdoutStdin(t *testing.T) {
	source := tempWorkdir(t)
	initProject(t, source)
	r := runCLI(t, source, "add", `{"id":"stdio-1","title":"Stdio","description":"detail"}`)
	assertExitZero(t, r, "setup add")

	exported := runCLI(t, source, "export", `{"path":"-"}`)
	assertExitZero(t, exported, "export to stdout")
	assertContains(t, exported.stdout, `"format": "taskflow-export"`, "stdout document format")
	assertContains(t, exported.stdout, `"stdio-1"`, "stdout document task")

	target := tempWorkdir(t)
	initProject(t, target)
	imported := runLogCLIWithStdin(t, target, exported.stdout, "import", `{"path":"-"}`)
	assertExitZero(t, imported, "import from stdin")
	assertContains(t, imported.stdout, `"inserted":1`, "stdin import count")

	listed := runCLI(t, target, "list", "{}")
	assertExitZero(t, listed, "list after stdin import")
	assertContains(t, listed.stdout, `"stdio-1"`, "stdin imported task")
}

func TestExport_OverwriteRefusal(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)
	r := runCLI(t, dir, "add", `{"id":"over-1","title":"Overwrite","description":"detail"}`)
	assertExitZero(t, r, "setup add")

	backup := filepath.Join(dir, "backup.json")
	first := runCLI(t, dir, "export", fmt.Sprintf(`{"path":%q}`, backup))
	assertExitZero(t, first, "first export")

	refused := runCLI(t, dir, "export", fmt.Sprintf(`{"path":%q}`, backup))
	if refused.exitCode != 1 {
		t.Errorf("second export exit = %d, want 1; output:\n%s", refused.exitCode, refused.combined)
	}
	assertContains(t, refused.combined, "already exists", "overwrite refusal message")
	assertContains(t, refused.combined, "file_exists", "overwrite refusal reason")

	forced := runCLI(t, dir, "export", fmt.Sprintf(`{"path":%q,"force":true}`, backup))
	assertExitZero(t, forced, "forced export")
}

func TestImport_ReplaceRequiresConfirm(t *testing.T) {
	source := tempWorkdir(t)
	initProject(t, source)
	r := runCLI(t, source, "add", `{"id":"replace-1","title":"Replace","description":"detail"}`)
	assertExitZero(t, r, "setup add")
	backup := filepath.Join(source, "backup.json")
	exported := runCLI(t, source, "export", fmt.Sprintf(`{"path":%q}`, backup))
	assertExitZero(t, exported, "setup export")

	target := tempWorkdir(t)
	initProject(t, target)

	refused := runCLI(t, target, "import", fmt.Sprintf(`{"path":%q,"mode":"replace"}`, backup))
	if refused.exitCode != 1 {
		t.Errorf("replace without confirm exit = %d, want 1; output:\n%s", refused.exitCode, refused.combined)
	}
	assertContains(t, refused.combined, `"error_code":"INVALID_ARGUMENT"`, "replace refusal code")
	assertContains(t, refused.combined, "confirm", "replace refusal field")

	confirmed := runCLI(t, target, "import", fmt.Sprintf(`{"path":%q,"mode":"replace","confirm":true}`, backup))
	assertExitZero(t, confirmed, "replace with confirm")
	assertContains(t, confirmed.stdout, `"mode":"replace"`, "replace mode")
	assertContains(t, confirmed.stdout, `"inserted":1`, "replace insert count")
}

func TestImport_ReplaceKeepsPreExistingLogs(t *testing.T) {
	source := tempWorkdir(t)
	initProject(t, source)
	r := runCLI(t, source, "add", `{"id":"source-task","title":"Source","description":"detail"}`)
	assertExitZero(t, r, "setup source add")
	sourceLog := runCLI(t, source, "log", "add", `{"actor":"agent:a","content":"source project entry"}`)
	assertExitZero(t, sourceLog, "setup source log")
	backup := filepath.Join(source, "backup.json")
	exported := runCLI(t, source, "export", fmt.Sprintf(`{"path":%q}`, backup))
	assertExitZero(t, exported, "setup export")

	target := tempWorkdir(t)
	initProject(t, target)
	leftover := runCLI(t, target, "add", `{"id":"leftover","title":"Leftover","description":"detail"}`)
	assertExitZero(t, leftover, "setup target add")
	targetLog := runCLI(t, target, "log", "add", `{"actor":"agent:b","content":"target project entry"}`)
	assertExitZero(t, targetLog, "setup target log")

	imported := runCLI(t, target, "import", fmt.Sprintf(`{"path":%q,"mode":"replace","confirm":true}`, backup))
	assertExitZero(t, imported, "replace import")

	listed := runCLI(t, target, "list", "{}")
	assertExitZero(t, listed, "list after replace")
	assertContains(t, listed.stdout, `"source-task"`, "replaced task present")
	assertNotContains(t, listed.stdout, "leftover", "old task removed by replace")

	tail := runCLI(t, target, "log", "tail", "{}")
	assertExitZero(t, tail, "log tail after replace")
	assertContains(t, tail.stdout, "target project entry", "pre-existing log kept")
	assertContains(t, tail.stdout, "source project entry", "document log imported")
}
