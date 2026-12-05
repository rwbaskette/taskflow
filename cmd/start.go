package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var startJSON string

var startCmd = &cobra.Command{
	Use:   "start",
	Short: "Claim a todo task and start work on it",
	Long: `Claim a 'todo' task atomically and set a lease for the caller.

start is the only claim operation: one guarded database write moves the task
from 'todo' to 'in_progress', records the actor as the lease owner, and sets the
lease deadline. The database decides the winner, so two agents that start the
same task cannot both succeed. Use start rather than update with
status 'in_progress'; update is last-write-wins and does not create a lease.

The task can be specified as a JSON document via argument or stdin.
Fields: id (required), actor (required), lease_minutes (optional, integer 1-1440,
default 30), expected_version (optional, integer >= 0).`,
	Example: `  taskflow start '{"id":"1","actor":"agent:a"}'
  taskflow start '{"id":"1","actor":"agent:a","lease_minutes":60}'
  echo '{"id":"1","actor":"agent:a"}' | taskflow start -`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		database := openDB()
		defer database.Close()

		doc := jsonDoc(startJSON, args, "")

		id, err := service.GetIDField(doc)
		if err != nil {
			fatal(err)
		}

		actor, _ := service.GetStringFieldTrim(doc, "actor")
		if actor == "" {
			fatal(clierr.MissingArgumentError("actor", "actor is required to start a task"))
		}

		leaseMinutes := service.DefaultLeaseMinutes
		if raw, exists := doc["lease_minutes"]; exists {
			value, ok := service.GetIntField(doc, "lease_minutes")
			if !ok || value < 1 || value > service.MaxLeaseMinutes {
				fatal(&clierr.CLIError{
					Code:          clierr.ErrInvalidArgument,
					Message:       fmt.Sprintf("The 'lease_minutes' parameter must be an integer between 1 and %d.", service.MaxLeaseMinutes),
					InvalidParams: map[string]interface{}{"lease_minutes": raw},
				})
			}
			leaseMinutes = int(value)
		}

		expectedVersion := parseExpectedVersion(doc)

		input := &service.StartTaskInput{
			ID:              id,
			Actor:           actor,
			LeaseMinutes:    leaseMinutes,
			ExpectedVersion: expectedVersion,
		}

		result, err := service.StartTask(database, input)
		if err != nil {
			fatal(err)
		}

		if jsonOutput() {
			emitTaskEnvelope("start", result)
			return
		}
		printStartResult(result)
	},
}

func init() {
	rootCmd.AddCommand(startCmd)

	startCmd.Flags().StringVarP(&startJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
