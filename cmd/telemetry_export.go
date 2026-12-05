package cmd

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
	"github.com/rwbaskette/taskflow/internal/telemetry"
)

var telemetryExportJSON string

var telemetryExportCmd = &cobra.Command{
	Use:   "export",
	Short: "Export the local usage counters to a file",
	Long: `Export the local usage counters as a versioned JSON document.

Fields: path (required; "-" writes to stdout) and force (optional boolean,
default false). An existing file is overwritten only with "force":true. The
database must be schema version 3; a version 2 database must be upgraded first
with taskflow init or any write command.

The document is written with two-space indentation and a trailing newline. The
collection is local; this command performs no network call.`,
	Example: `  taskflow telemetry export '{"path":"usage.json"}'
  taskflow telemetry export '{"path":"usage.json","force":true}'
  taskflow telemetry export '{"path":"-"}'`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		doc := jsonDoc(telemetryExportJSON, args, "")

		path, ok := service.GetStringFieldTrim(doc, "path")
		if !ok {
			fatal(&clierr.CLIError{
				Code:          clierr.ErrMissingArgument,
				Message:       "Missing required argument: path\nUsage: provide the output path, or \"-\" for stdout",
				MissingParams: []string{"path"},
			})
		}
		force := false
		if raw, exists := doc["force"]; exists {
			value, ok := service.GetBoolField(doc, "force")
			if !ok {
				fatal(&clierr.CLIError{
					Code:          clierr.ErrInvalidArgument,
					Message:       "The 'force' parameter must be a boolean.",
					InvalidParams: map[string]interface{}{"force": raw},
				})
			}
			force = value
		}

		database := openReadOnly()
		defer database.Close()

		version, err := database.SchemaVersion()
		if err != nil {
			fatal(err)
		}
		if version != 3 {
			fatal(&clierr.CLIError{
				Code:          clierr.ErrInvalidArgument,
				Message:       fmt.Sprintf("database schema version %d must be upgraded first; run taskflow init", version),
				InvalidParams: map[string]interface{}{"schema_version": version},
			})
		}

		snapshot, err := telemetry.Snapshot(database)
		if err != nil {
			fatal(err)
		}

		data, err := json.MarshalIndent(snapshot, "", "  ")
		if err != nil {
			fatal(err)
		}
		data = append(data, '\n')

		if path == "-" {
			fmt.Print(string(data))
			return
		}

		if !force {
			if _, statErr := os.Stat(path); statErr == nil {
				fatal(clierr.ResourceConflictError(
					fmt.Sprintf("%s already exists; pass \"force\":true to overwrite.", path),
					map[string]interface{}{"reason": "file_exists", "path": path}))
			}
		}

		if err := os.WriteFile(path, data, 0o644); err != nil {
			fatal(err)
		}

		if jsonOutput() {
			emitJSON(struct {
				Status      string `json:"status"`
				Operation   string `json:"operation"`
				Path        string `json:"path"`
				Invocations int    `json:"invocations"`
			}{
				Status:      "ok",
				Operation:   "telemetry-export",
				Path:        path,
				Invocations: snapshot.Totals.Invocations,
			})
			return
		}
		fmt.Printf("Exported %d invocations to %s\n", snapshot.Totals.Invocations, path)
	},
}

func init() {
	telemetryCmd.AddCommand(telemetryExportCmd)
	telemetryExportCmd.Flags().StringVarP(&telemetryExportJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
