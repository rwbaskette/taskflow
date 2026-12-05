package cmd

import (
	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var blockJSON string

var blockCmd = &cobra.Command{
	Use:   "block",
	Short: "Block a task",
	Long: `Block a task by providing its ID and a reason.

A blocked task cannot be worked on until it is unblocked. block accepts tasks
in 'todo' or 'in_progress' status, appends the reason to the task's block
reasons, and clears any lease; the description is never changed. Use
'task list' to find task IDs.

Fields: id (required), reason (required, 1-500 bytes), expected_version
(optional, integer >= 0).`,
	Example: `  task block '{"id":"1","reason":"Waiting for API documentation"}'
  task block '{"id":"1","reason":"Waiting for API documentation","expected_version":2}'
  echo '{"id":"abc123","reason":"Dependency not available"}' | task block -
  task block -`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		database := openDB()
		defer database.Close()

		doc := jsonDoc(blockJSON, args, "")

		id, err := service.GetIDField(doc)
		if err != nil {
			fatal(err)
		}
		reason, _ := service.GetStringFieldTrim(doc, "reason")

		// GetStringFieldTrim already trims and reports an empty reason as
		// absent, so an empty value here means the reason is missing.
		if reason == "" {
			fatal(clierr.MissingArgumentError("reason", "reason is required in JSON document"))
		}

		expectedVersion := parseExpectedVersion(doc)

		result, err := service.BlockTask(database, &service.BlockTaskInput{
			ID:              id,
			Reason:          reason,
			ExpectedVersion: expectedVersion,
		})
		if err != nil {
			fatal(err)
		}

		if jsonOutput() {
			emitTaskEnvelope("block", result)
			return
		}
		printStatusResult("blocked", result)
	},
}

func init() {
	rootCmd.AddCommand(blockCmd)

	blockCmd.Flags().StringVarP(&blockJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
