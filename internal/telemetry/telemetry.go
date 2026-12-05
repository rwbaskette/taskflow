// Package telemetry is the local usage recorder. It reads the environment,
// opens a short-lived database connection, and shapes the telemetry export
// document. It contains no SQL of its own: it calls internal/db.
//
// Recording is best effort: Record never returns an error, never panics, never
// prints, never retries, and never changes the command's outcome (SPEC 11).
// Telemetry is local only; no file in this module imports a network package.
package telemetry

import (
	"os"
	"strings"
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
)

const (
	// EnvDisable disables usage writes when its value is "1" or "true".
	EnvDisable = "TASKFLOW_NO_TELEMETRY"
	// EnvClient selects the client attribution; only "plugin" is special.
	EnvClient = "TASKFLOW_CLIENT"
)

// Enabled reports whether telemetry may write. It is false when
// TASKFLOW_NO_TELEMETRY is "1" or "true" (case-insensitive).
func Enabled() bool {
	switch strings.ToLower(os.Getenv(EnvDisable)) {
	case "1", "true":
		return false
	}
	return true
}

// Client returns "plugin" when TASKFLOW_CLIENT is exactly "plugin", otherwise
// "cli".
func Client() string {
	if os.Getenv(EnvClient) == "plugin" {
		return "plugin"
	}
	return "cli"
}

// Record writes one usage row for the database at dbPath. It never returns an
// error, never panics, and never writes when Enabled() is false, dbPath is
// empty, or the command name is empty.
func Record(dbPath, command string, success bool, errorCode, client string) {
	defer func() {
		_ = recover()
	}()

	if !Enabled() || dbPath == "" || command == "" {
		return
	}

	day := time.Now().UTC().Format("2006-01-02")

	database, err := db.NewDB(dbPath)
	if err != nil {
		return
	}
	defer func() {
		_ = database.Close()
	}()

	_ = database.RecordUsage(day, command, success, errorCode, client)
}

// SnapshotOutput is the telemetry export document (SPEC 8.19). It is owned by
// this package so telemetry never imports service.
type SnapshotOutput struct {
	Format        string            `json:"format"`
	FormatVersion int               `json:"format_version"`
	ExportedAt    string            `json:"exported_at"`
	Totals        SnapshotTotals    `json:"totals"`
	ByCommand     []SnapshotCommand `json:"by_command"`
	ByDay         []SnapshotGroup   `json:"by_day"`
	ByClient      map[string]int    `json:"by_client"`
}

// SnapshotTotals holds the invocation and failure totals.
type SnapshotTotals struct {
	Invocations int `json:"invocations"`
	Failures    int `json:"failures"`
}

// SnapshotCommand is one command's exported usage counts.
type SnapshotCommand struct {
	Value    string `json:"value"`
	Count    int    `json:"count"`
	Failures int    `json:"failures"`
}

// SnapshotGroup is one value/count pair in the exported by_day array.
type SnapshotGroup struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// Snapshot reads usage_events through db.UsageSnapshot and shapes the document.
func Snapshot(database *db.DB) (*SnapshotOutput, error) {
	usage, err := database.UsageSnapshot()
	if err != nil {
		return nil, err
	}

	out := &SnapshotOutput{
		Format:        "taskflow-telemetry",
		FormatVersion: 1,
		ExportedAt:    time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		Totals: SnapshotTotals{
			Invocations: usage.Total,
			Failures:    usage.Failures,
		},
		ByCommand: make([]SnapshotCommand, 0, len(usage.ByCommand)),
		ByDay:     make([]SnapshotGroup, 0, len(usage.ByDay)),
		ByClient:  make(map[string]int, len(usage.ByClient)),
	}

	for _, cmd := range usage.ByCommand {
		out.ByCommand = append(out.ByCommand, SnapshotCommand{
			Value:    cmd.Value,
			Count:    cmd.Count,
			Failures: cmd.Failures,
		})
	}
	for _, day := range usage.ByDay {
		out.ByDay = append(out.ByDay, SnapshotGroup{
			Value: day.Value,
			Count: day.Count,
		})
	}
	for client, count := range usage.ByClient {
		out.ByClient[client] = count
	}

	return out, nil
}
