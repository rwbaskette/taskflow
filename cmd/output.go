package cmd

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/service"
)

const (
	// FormatText is the default human-readable output mode.
	FormatText = "text"
	// FormatJSON selects machine JSON documents.
	FormatJSON = "json"
)

// formatFlag holds the value of the persistent --format flag.
var formatFlag string

// outputFormat resolves the output mode: the --format flag, then the
// TASKFLOW_FORMAT environment variable, then text. Values are case-sensitive.
func outputFormat() string {
	if formatFlag != "" {
		return formatFlag
	}
	if env := os.Getenv("TASKFLOW_FORMAT"); env != "" {
		return env
	}
	return FormatText
}

// jsonOutput reports whether the resolved output mode is JSON.
func jsonOutput() bool {
	return outputFormat() == FormatJSON
}

// emitJSON writes one compact JSON line to stdout.
func emitJSON(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		fatal(err)
	}
	fmt.Println(string(data))
}

// emitDocument writes a two-space-indented JSON document to stdout.
func emitDocument(v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fatal(err)
	}
	fmt.Println(string(data))
}

// validateOutputFormat raises INVALID_ARGUMENT for an unknown output mode. It
// runs before any command's Run, so an invalid format fails before any
// database or file access.
func validateOutputFormat() {
	format := outputFormat()
	if format != FormatText && format != FormatJSON {
		fatal(&clierr.CLIError{
			Code:          clierr.ErrInvalidArgument,
			Message:       fmt.Sprintf("Invalid output format '%s'; valid values are text and json", format),
			InvalidParams: map[string]interface{}{"format": format},
		})
	}
}

// emitTaskEnvelope prints the shared state-changing success document.
func emitTaskEnvelope(operation string, task *db.Task) {
	emitJSON(service.TaskEnvelope{
		Status:    "ok",
		Operation: operation,
		Task:      service.TaskToItem(*task),
	})
}

// emitDeleteEnvelope prints the delete success document.
func emitDeleteEnvelope(result *service.DeleteTaskResult) {
	emitJSON(service.DeleteEnvelope{
		Status:    "ok",
		Operation: "delete",
		ID:        result.ID,
		Title:     result.Title,
		DeletedOn: service.FormatTime(result.DeletedOn),
	})
}

func init() {
	rootCmd.PersistentFlags().StringVar(&formatFlag, "format", "", "Output format: text or json (default text; env TASKFLOW_FORMAT)")
	rootCmd.PersistentPreRun = func(cmd *cobra.Command, args []string) {
		validateOutputFormat()
	}
}
