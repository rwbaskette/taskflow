package cmd

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/service"
)

var importJSON string

var importCmd = &cobra.Command{
	Use:   "import",
	Short: "Import a taskflow export document",
	Long: `Import a taskflow export document in one transaction.

Fields: path (required; "-" means stdin), mode ("merge" default, "replace"),
on_conflict ("error" default, "skip"), and confirm (required true when mode is
"replace"). The document must carry format "taskflow-export" and
format_version 1, and must be at most 64 MiB.

"merge" inserts rows whose IDs are absent and applies on_conflict to an
existing ID. "replace" deletes every task and soft-deleted task first, then
inserts the document rows; log rows are never deleted and merge by ID. Import
always prints one compact JSON line and ignores --format.`,
	Example: `  taskflow import '{"path":"backup.json"}'
  taskflow import '{"path":"backup.json","mode":"merge","on_conflict":"skip"}'
  taskflow import '{"path":"backup.json","mode":"replace","confirm":true}'
  cat backup.json | taskflow import '{"path":"-"}'`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		doc := jsonDoc(importJSON, args, "")

		path, err := requiredStringField(doc, "path", `import requires a "path" (use "-" for stdin)`)
		if err != nil {
			fatal(err)
		}

		mode := db.ImportMode("")
		if raw, exists := doc["mode"]; exists {
			value, ok := raw.(string)
			if !ok {
				fatal(invalidStringField("mode", raw))
			}
			mode = db.ImportMode(value)
		}

		onConflict := db.ConflictPolicy("")
		if raw, exists := doc["on_conflict"]; exists {
			value, ok := raw.(string)
			if !ok {
				fatal(invalidStringField("on_conflict", raw))
			}
			onConflict = db.ConflictPolicy(value)
		}

		confirm := false
		if _, exists := doc["confirm"]; exists {
			value, ok := service.GetBoolField(doc, "confirm")
			if !ok {
				fatal(invalidBoolField("confirm", doc["confirm"]))
			}
			confirm = value
		}

		// import opens read-write, so a v2 database migrates to v3 before the
		// document is validated (SPEC 8.17).
		database := openDB()
		defer database.Close()

		input := &service.ImportInput{
			Path:       path,
			Mode:       mode,
			OnConflict: onConflict,
			Confirm:    confirm,
		}
		if path == "-" {
			input.Reader = os.Stdin
		}

		result, err := service.Import(database, input)
		if err != nil {
			fatal(err)
		}

		// import is always JSON and ignores --format.
		emitJSON(result)
	},
}

func init() {
	rootCmd.AddCommand(importCmd)

	importCmd.Flags().StringVarP(&importJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
