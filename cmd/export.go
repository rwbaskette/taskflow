package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var exportJSON string

var exportCmd = &cobra.Command{
	Use:   "export",
	Short: "Export tasks, deleted tasks, and logs as a JSON document",
	Long: `Export the whole project as one versioned JSON document.

The document contains every task, every soft-deleted task, and every log entry.
usage_events is excluded, and exported tasks carry no lease state. Use "-" as
the path to write the document to stdout in either output format.

An existing file is overwritten only when the "force" field is true. The export
document contains full task and log content, so treat it as sensitive as the
database.`,
	Example: `  taskflow export '{"path":"backup.json"}'
  taskflow export '{"path":"backup.json","force":true}'
  taskflow export '{"path":"-"}' > backup.json
  taskflow export '{"path":"-","force":false}' --format json`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		doc := jsonDoc(exportJSON, args, "")

		path, err := requiredStringField(doc, "path", `export requires a "path" (use "-" for stdout)`)
		if err != nil {
			fatal(err)
		}

		force := false
		if _, exists := doc["force"]; exists {
			value, ok := service.GetBoolField(doc, "force")
			if !ok {
				fatal(invalidBoolField("force", doc["force"]))
			}
			force = value
		}

		database := openReadOnly()
		defer database.Close()

		output, err := service.Export(database, &service.ExportInput{Path: path, Force: force})
		if err != nil {
			fatal(err)
		}

		if path == "-" {
			_, _ = os.Stdout.Write(output.Document)
			return
		}

		if jsonOutput() {
			emitJSON(struct {
				Status       string `json:"status"`
				Operation    string `json:"operation"`
				Path         string `json:"path"`
				Tasks        int    `json:"tasks"`
				DeletedTasks int    `json:"deleted_tasks"`
				Logs         int    `json:"logs"`
			}{
				Status:       "ok",
				Operation:    "export",
				Path:         path,
				Tasks:        output.Tasks,
				DeletedTasks: output.Deleted,
				Logs:         output.Logs,
			})
			return
		}

		fmt.Printf("Exported %s, %s, and %s to %s\n",
			countNoun(output.Tasks, "task", "tasks"),
			countNoun(output.Deleted, "deleted task", "deleted tasks"),
			countEntryNoun(output.Logs),
			path)
	},
}

// requiredStringField extracts a required non-empty string field. A missing
// key yields MISSING_ARGUMENT; a non-string or whitespace-only value yields
// INVALID_ARGUMENT.
func requiredStringField(doc map[string]interface{}, field, usage string) (string, error) {
	raw, exists := doc[field]
	if !exists {
		return "", clierr.MissingArgumentError(field, usage)
	}
	value, ok := raw.(string)
	if !ok {
		return "", invalidStringField(field, raw)
	}
	if strings.TrimSpace(value) == "" {
		return "", invalidStringField(field, raw)
	}
	return value, nil
}

// invalidStringField builds an INVALID_ARGUMENT error for a non-string field.
func invalidStringField(field string, value interface{}) *clierr.CLIError {
	return &clierr.CLIError{
		Code:          clierr.ErrInvalidArgument,
		Message:       fmt.Sprintf("The '%s' parameter must be a non-empty string.", field),
		InvalidParams: map[string]interface{}{field: value},
	}
}

// invalidBoolField builds an INVALID_ARGUMENT error for a non-boolean field.
func invalidBoolField(field string, value interface{}) *clierr.CLIError {
	return &clierr.CLIError{
		Code:          clierr.ErrInvalidArgument,
		Message:       fmt.Sprintf("The '%s' parameter must be a boolean.", field),
		InvalidParams: map[string]interface{}{field: value},
	}
}

// countNoun renders "<n> <singular>" for one and "<n> <plural>" otherwise.
func countNoun(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

// countEntryNoun renders the log-entry count with the correct plural.
func countEntryNoun(n int) string {
	if n == 1 {
		return fmt.Sprintf("%d log entry", n)
	}
	return fmt.Sprintf("%d log entries", n)
}

func init() {
	rootCmd.AddCommand(exportCmd)

	exportCmd.Flags().StringVarP(&exportJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
