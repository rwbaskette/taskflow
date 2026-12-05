package cmd

import (
	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var updateJSON string

var updateCmd = &cobra.Command{
	Use:   "update",
	Short: "Update an existing task",
	Long:  "Update an existing task by its ID.\n\nThe update can be specified as a JSON document via argument or stdin.\nFields: id (required), title, description, status, milestone, actor, expected_version.\nexpected_version alone is a legal no-op write that bumps the version.",
	Example: `  task update '{"id":"1","title":"New title"}'
  echo '{"id":"1","status":"in_progress"}' | task update -
  task update -`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		database := openDB()
		defer database.Close()

		doc := jsonDoc(updateJSON, args, "")

		id, err := service.GetIDField(doc)
		if err != nil {
			fatal(err)
		}
		title, hasTitle := service.GetStringFieldTrim(doc, "title")
		description, hasDesc := service.GetStringFieldTrim(doc, "description")
		status, hasStatus := service.GetStringFieldTrim(doc, "status")
		milestone, hasMilestone := service.GetStringFieldTrim(doc, "milestone")
		sprint, hasSprint := service.GetStringFieldTrim(doc, "sprint")
		actor, hasActor := service.GetStringFieldTrim(doc, "actor")
		expectedVersion := parseExpectedVersion(doc)
		hasExpectedVersion := expectedVersion != nil

		validateOptionalTaskFields(title, milestone, actor)

		if hasStatus {
			status = normalizeStatus(status)
		}

		if !hasTitle && !hasDesc && !hasStatus && !hasMilestone && !hasSprint && !hasActor && !hasExpectedVersion {
			fatal(clierr.MissingArgumentError("update field", "at least one of title, description, status, milestone, sprint, actor, or expected_version is required in JSON"))
		}

		input := &service.UpdateTaskInput{
			ID:              id,
			Title:           title,
			Description:     description,
			Milestone:       milestone,
			Sprint:          sprint,
			Status:          status,
			Actor:           actor,
			ExpectedVersion: expectedVersion,
		}

		result, err := service.UpdateTask(database, input)
		if err != nil {
			fatal(err)
		}

		if jsonOutput() {
			emitTaskEnvelope("update", result)
			return
		}
		printTaskResult("updated", result)
	},
}

func init() {
	rootCmd.AddCommand(updateCmd)

	updateCmd.Flags().StringVarP(&updateJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
