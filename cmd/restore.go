package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/service"
)

var restoreJSON string

var restoreCmd = &cobra.Command{
	Use:   "restore",
	Short: "Restore a soft-deleted task",
	Long:  "Restore a soft-deleted task by moving it from the deleted_tasks table back into tasks.\n\nThe restored task keeps its stored status and block reasons, except that an in_progress snapshot becomes todo, and its version is incremented. A restored task never carries a lease. If a live task already uses the ID, the restore fails with RESOURCE_CONFLICT (id_in_use).",
	Example: `  task restore '{"id":"1"}'
  echo '{"id":"abc123"}' | task restore -
  task restore -`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		doc := jsonDoc(restoreJSON, args, "")

		id, err := service.GetIDField(doc)
		if err != nil {
			fatal(err)
		}

		database := openDB()
		defer database.Close()

		task, err := service.RestoreTask(database, &service.RestoreTaskInput{ID: id})
		if err != nil {
			fatal(err)
		}

		if jsonOutput() {
			emitTaskEnvelope("restore", task)
			return
		}
		fmt.Println("Task restored successfully:")
		fmt.Printf("  ID: %s\n", task.ID)
		fmt.Printf("  Title: %s\n", task.Title)
		fmt.Printf("  Status: %s\n", task.Status)
		fmt.Printf("  Version: %d\n", task.Version)
	},
}

func init() {
	rootCmd.AddCommand(restoreCmd)

	restoreCmd.Flags().StringVarP(&restoreJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
