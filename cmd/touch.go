package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var touchJSON string

var touchCmd = &cobra.Command{
	Use:   "touch",
	Short: "Extend the lease of a task you own",
	Long: `Extend the lease of an in-progress task owned by the caller.

touch never changes the task status. It succeeds only when the task is
'in_progress', the stored owner equals the supplied actor, and the stored lease
has not expired. A different owner and an expired lease both return
RESOURCE_CONFLICT. Reset an expired task with reset-timedout and start it again.

The task can be specified as a JSON document via argument or stdin.
Fields: id (required), actor (required), lease_minutes (optional, integer 1-1440,
default 30), expected_version (optional, integer >= 0).`,
	Example: `  taskflow touch '{"id":"1","actor":"agent:a"}'
  taskflow touch '{"id":"1","actor":"agent:a","lease_minutes":60}'
  echo '{"id":"1","actor":"agent:a"}' | taskflow touch -`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		database := openDB()
		defer database.Close()

		doc := jsonDoc(touchJSON, args, "")

		id, err := service.GetIDField(doc)
		if err != nil {
			fatal(err)
		}

		actor, _ := service.GetStringFieldTrim(doc, "actor")
		if actor == "" {
			fatal(clierr.MissingArgumentError("actor", "actor is required to touch a task"))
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

		input := &service.TouchTaskInput{
			ID:              id,
			Actor:           actor,
			LeaseMinutes:    leaseMinutes,
			ExpectedVersion: expectedVersion,
		}

		result, err := service.TouchTask(database, input)
		if err != nil {
			fatal(err)
		}

		if jsonOutput() {
			emitTaskEnvelope("touch", result)
			return
		}
		printTouchResult(result)
	},
}

func init() {
	rootCmd.AddCommand(touchCmd)

	touchCmd.Flags().StringVarP(&touchJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
