package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var logTailJSON string

var logTailCmd = &cobra.Command{
	Use:   "tail",
	Short: "Read the newest log entries; results are full entries",
	Long: `Read the newest log entries for a scope, with full content.

Results are full entries: each result carries the complete content, and
metadata is included as a JSON string when present. Use search to read
excerpts or to page through results.

Entries are newest first. There is no offset: use search for paging.

The log is append-only: entries cannot be edited or deleted. The log records
process facts (what ran, what failed, what was decided and why) and must not
duplicate git diffs or file contents.

Categories: build, test, error, decision, note.

Filters: category, actor, task_id, since, until, and limit. limit defaults to
10 and must be between 1 and 100.

JSON is optional: pass a document with -j/--json, as a positional argument, or
on stdin with -. The default document is {}.

Output is indented JSON with entries, count, limit, and has_more.

Never write secrets, credentials, tokens, or personal data to the log: it is
plaintext in the project database.`,
	Example: `  taskflow log tail '{}'
  taskflow log tail '{"task_id":"12","category":"error","limit":5}'`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		// openDB runs first so anchor failures keep the plain-text exit-2
		// contract (SPEC 10.1), before any JSON argument handling.
		database := openDB()
		defer database.Close()

		// JSON is optional; "{}" yields the newest entries with the default
		// limit. jsonDoc owns the "-" stdin case.
		doc := jsonDoc(logTailJSON, args, "{}")

		category, _ := service.GetStringFieldTrim(doc, "category")
		actor, _ := service.GetStringFieldTrim(doc, "actor")
		taskID, _ := service.GetStringFieldTrim(doc, "task_id")
		since, _ := service.GetStringFieldTrim(doc, "since")
		until, _ := service.GetStringFieldTrim(doc, "until")

		// An explicit 0 would be read by the service as "not supplied" and
		// silently become the default 10. Reject it so the caller hears about
		// the mistake. Range checks stay in the service.
		limit, limitSet := logOptionalIntField(doc, "limit")
		if limitSet && limit == 0 {
			fatal(&clierr.CLIError{
				Code:          clierr.ErrInvalidArgument,
				Message:       "limit must be an integer between 1 and 100",
				InvalidParams: map[string]interface{}{"limit": 0},
			})
		}

		result, err := service.TailLogs(database, &service.TailLogsInput{
			Category: category,
			Actor:    actor,
			TaskID:   taskID,
			Since:    since,
			Until:    until,
			Limit:    limit,
		})
		if err != nil {
			fatal(err)
		}

		out, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			fatal(err)
		}
		fmt.Println(string(out))
	},
}

func init() {
	logCmd.AddCommand(logTailCmd)

	logTailCmd.Flags().StringVarP(&logTailJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
