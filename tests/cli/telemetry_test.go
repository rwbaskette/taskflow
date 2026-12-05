//go:build integration

package cli_test

import (
	"os"
	"path/filepath"
	"testing"
)

// TestTelemetryRecordingAndExport covers the allowlist, opt-out, client
// attribution, and the telemetry export documents.
func TestTelemetryRecordingAndExport(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	// One successful add records one row.
	r := runCLI(t, dir, "add", `{"id":"tel-1","title":"Telemetry one","description":"d"}`)
	assertExitZero(t, r, "first add")

	// A duplicate add fails and records a failure row.
	r = runCLI(t, dir, "add", `{"id":"tel-1","title":"Duplicate","description":"d"}`)
	assertError(t, r, "duplicate add")

	stats := runCLI(t, dir, "stats")
	assertExitZero(t, stats, "stats after two adds")
	assertContains(t, stats.stdout, `"usage": {`, "usage section")
	assertContains(t, stats.stdout, `"enabled": true,`, "usage enabled")
	assertContains(t, stats.stdout, `"total": 2,`, "usage total")
	assertContains(t, stats.stdout, `"failures": 1,`, "usage failures")
	assertContains(t, stats.stdout, `"value": "add",`, "usage by_command")
	assertContains(t, stats.stdout, `"count": 2`, "usage command count")

	// A read command records nothing.
	list := runCLI(t, dir, "list", `{}`)
	assertExitZero(t, list, "list")
	stats = runCLI(t, dir, "stats")
	assertContains(t, stats.stdout, `"total": 2,`, "list records nothing")

	// TASKFLOW_NO_TELEMETRY disables recording.
	disabled := runCLIWithEnv(t, dir, []string{"TASKFLOW_NO_TELEMETRY=1"},
		"add", `{"id":"tel-2","title":"No telemetry","description":"d"}`)
	assertExitZero(t, disabled, "disabled add")
	stats = runCLIWithEnv(t, dir, []string{"TASKFLOW_NO_TELEMETRY=1"}, "stats")
	assertExitZero(t, stats, "stats with telemetry disabled")
	assertContains(t, stats.stdout, `"enabled": false,`, "disabled shows historical counts")
	assertContains(t, stats.stdout, `"total": 2,`, "disabled total")
	assertContains(t, stats.stdout, `"count": 2`, "disabled add not counted")

	// TASKFLOW_CLIENT=plugin attributes the row to the plugin.
	plugin := runCLIWithEnv(t, dir, []string{"TASKFLOW_CLIENT=plugin"},
		"add", `{"id":"tel-3","title":"Plugin","description":"d"}`)
	assertExitZero(t, plugin, "plugin add")
	stats = runCLI(t, dir, "stats")
	assertContains(t, stats.stdout, `"cli": 2`, "cli attribution")
	assertContains(t, stats.stdout, `"plugin": 1`, "plugin attribution")

	// Export writes the snapshot document and refuses to overwrite.
	exported := runCLI(t, dir, "telemetry", "export", `{"path":"usage.json"}`)
	assertExitZero(t, exported, "telemetry export")
	assertContains(t, exported.stdout, "Exported 3 invocations to usage.json", "export summary")

	data, err := os.ReadFile(filepath.Join(dir, "usage.json"))
	if err != nil {
		t.Fatalf("read export: %v", err)
	}
	assertContains(t, string(data), `"format": "taskflow-telemetry"`, "export document format")
	assertContains(t, string(data), `"invocations": 3`, "export invocation count")

	refused := runCLI(t, dir, "telemetry", "export", `{"path":"usage.json"}`)
	assertError(t, refused, "overwrite refusal")
	assertContains(t, refused.stderr, `"reason":"file_exists"`, "file exists conflict")

	forced := runCLI(t, dir, "telemetry", "export", `{"path":"usage.json","force":true}`)
	assertExitZero(t, forced, "forced overwrite")

	// JSON output mode changes only the confirmation line.
	jsonExport := runCLI(t, dir, "telemetry", "export", "--format", "json", `{"path":"usage-json.json"}`)
	assertExitZero(t, jsonExport, "json export")
	assertContains(t, jsonExport.stdout, `"operation":"telemetry-export"`, "json export summary")

	// "-" writes the document to stdout in both modes.
	stdoutExport := runCLI(t, dir, "telemetry", "export", `{"path":"-"}`)
	assertExitZero(t, stdoutExport, "stdout export")
	assertContains(t, stdoutExport.stdout, `"format": "taskflow-telemetry"`, "stdout document")
}
