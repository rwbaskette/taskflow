package cmd

import (
	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var addJSON string

var addCmd = &cobra.Command{
	Use:   "add",
	Short: "Add a new task",
	Long:  "Add a new task to the task list.\n\nThe task can be specified as a JSON document via argument or stdin.\nFields: id, milestone, title, description, actor (all fields except description are required).",
	Example: `  task add '{"id":"1","title":"Implement login","milestone":"v1","description":"Add login"}'
  echo '{"id":"2","title":"Fix bug","milestone":"v1","description":"Fix memory leak"}' | task add -
  task add -`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		database := openDB()
		defer database.Close()

		doc := jsonDoc(addJSON, args, "")

		id, err := service.GetIDField(doc)
		if err != nil {
			fatal(err)
		}
		milestone, _ := service.GetStringFieldTrim(doc, "milestone")
		sprint, _ := service.GetStringFieldTrim(doc, "sprint")
		title, _ := service.GetStringFieldTrim(doc, "title")
		description, _ := service.GetStringFieldTrim(doc, "description")
		actor, _ := service.GetStringFieldTrim(doc, "actor")

		if err := clierr.ValidateSprint(sprint); err != nil {
			fatal(err)
		}

		task, err := service.AddTask(database, &service.AddTaskInput{
			ID:          id,
			Milestone:   milestone,
			Sprint:      sprint,
			Title:       title,
			Description: description,
			Actor:       actor,
		})
		if err != nil {
			fatal(err)
		}

		if jsonOutput() {
			emitTaskEnvelope("add", task)
			return
		}
		printTaskResult("added", task)
	},
}

func init() {
	rootCmd.AddCommand(addCmd)

	addCmd.Flags().StringVarP(&addJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
