package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/service"
)

var resetJSON string

var resetCmd = &cobra.Command{
	Use:   "reset-timedout",
	Short: "Reset timed out tasks to todo status",
	Long:  "Find in-progress tasks that are timed out and reset them to todo status.\n\nA task with an active lease is reset only when that lease has expired. The minutes value applies only to tasks without a lease: an unleased task is reset when it has been in progress longer than the specified timeout.",
	Example: `  task reset-timedout '{"minutes":30}'
  echo '{"minutes":60}' | task reset-timedout -
  task reset-timedout -`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		doc := jsonDoc(resetJSON, args, "{}")

		resetTimeoutMinutes := 30
		if v, ok := service.GetNumberField(doc, "minutes"); ok {
			resetTimeoutMinutes = int(v)
		}

		if resetTimeoutMinutes <= 0 {
			fatal(errors.New("timeout minutes must be a positive integer"))
		}

		database := openDB()
		defer database.Close()

		resetTasks, err := service.ResetTimedOut(database, resetTimeoutMinutes)
		if err != nil {
			fatal(err)
		}

		if jsonOutput() {
			emitResetDocument(resetTasks)
			return
		}

		if len(resetTasks) == 0 {
			fmt.Println("No tasks were timed out.")
			return
		}

		fmt.Printf("Reset %d timed out task(s) to todo status:\n", len(resetTasks))
		for _, task := range resetTasks {
			fmt.Printf("  - %s: %s (was in progress since %s) (owner: %s)\n",
				task.ID,
				task.Title,
				task.PreviousLastUpdated.Format("2006-01-02 15:04:05"),
				task.PreviousOwner)
		}
	},
}

// resetTaskItem is one reset entry in the JSON success document.
type resetTaskItem struct {
	ID                  string `json:"id"`
	Title               string `json:"title"`
	PreviousOwner       string `json:"previous_owner"`
	PreviousStatus      string `json:"previous_status"`
	PreviousLastUpdated string `json:"previous_last_updated"`
	PreviousVersion     int64  `json:"previous_version"`
	Status              string `json:"status"`
	Version             int64  `json:"version"`
}

// resetDocument is the reset-timedout JSON success document.
type resetDocument struct {
	Status    string          `json:"status"`
	Operation string          `json:"operation"`
	Count     int             `json:"count"`
	Tasks     []resetTaskItem `json:"tasks"`
}

// emitResetDocument prints the reset-timedout JSON success document.
func emitResetDocument(results []db.ResetTaskResult) {
	items := make([]resetTaskItem, 0, len(results))
	for _, result := range results {
		items = append(items, resetTaskItem{
			ID:                  result.ID,
			Title:               result.Title,
			PreviousOwner:       result.PreviousOwner,
			PreviousStatus:      result.PreviousStatus,
			PreviousLastUpdated: service.FormatTime(result.PreviousLastUpdated),
			PreviousVersion:     result.PreviousVersion,
			Status:              result.Status,
			Version:             result.Version,
		})
	}
	emitJSON(resetDocument{
		Status:    "ok",
		Operation: "reset-timedout",
		Count:     len(items),
		Tasks:     items,
	})
}

func init() {
	rootCmd.AddCommand(resetCmd)

	resetCmd.Flags().StringVarP(&resetJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
