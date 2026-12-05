package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var listJSON string

var listCmd = &cobra.Command{
	Use:   "list",
	Short: "List all tasks",
	Long:  "List all tasks with optional filters.\n\nYou can filter by milestone, status, actor, or block reason to find specific tasks.",
	Example: `  task list '{}'
  task list '{"milestone":"sprint-1"}'
  task list '{"status":"todo","actor":"john"}'
  task list '{"block_reason":"waiting on API"}'
  task list '{"sort_by":"status"}'
  task list '{"limit":10,"offset":0}'
  task list '{"deleted":true}'
  task list '{"id":"task-123"}'`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		doc := jsonDoc(listJSON, args, "{}")

		deleted := false
		if raw, exists := doc["deleted"]; exists {
			value, ok := service.GetBoolField(doc, "deleted")
			if !ok {
				fatal(&clierr.CLIError{
					Code:          clierr.ErrInvalidArgument,
					Message:       "The 'deleted' parameter must be a boolean.",
					InvalidParams: map[string]interface{}{"deleted": raw},
				})
			}
			deleted = value
		}

		listFilterMilestone, _ := service.GetStringFieldTrim(doc, "milestone")
		listFilterActor, _ := service.GetStringFieldTrim(doc, "actor")
		listFilterID, _ := service.GetStringFieldTrim(doc, "id")
		listFilterSprint, _ := service.GetStringFieldTrim(doc, "sprint")
		listFilterQuery, _ := service.GetStringFieldTrim(doc, "query")
		listSortBy, _ := service.GetStringFieldTrim(doc, "sort_by")

		// status accepts a single string or an array of strings. A nil slice
		// means "no status filter"; an explicit empty array is a non-nil empty
		// slice and is rejected by the service. Aliases, "all", the cap, and
		// duplicates are handled by service.ListTasks.
		var listStatuses []string
		if raw, exists := doc["status"]; exists {
			switch value := raw.(type) {
			case string:
				listStatuses = []string{value}
			case []interface{}:
				statuses := make([]string, 0, len(value))
				for _, elem := range value {
					str, ok := elem.(string)
					if !ok {
						fatal(&clierr.CLIError{
							Code:          clierr.ErrInvalidArgument,
							Message:       "The 'status' parameter must be a string or an array of strings.",
							InvalidParams: map[string]interface{}{"status": raw},
						})
					}
					statuses = append(statuses, str)
				}
				listStatuses = statuses
			default:
				fatal(&clierr.CLIError{
					Code:          clierr.ErrInvalidArgument,
					Message:       "The 'status' parameter must be a string or an array of strings.",
					InvalidParams: map[string]interface{}{"status": raw},
				})
			}
		}

		limit := service.DefaultListLimit
		if raw, exists := doc["limit"]; exists {
			value, ok := service.GetIntField(doc, "limit")
			if !ok {
				fatal(&clierr.CLIError{
					Code:          clierr.ErrInvalidArgument,
					Message:       "The 'limit' parameter must be an integer.",
					InvalidParams: map[string]interface{}{"limit": raw},
				})
			}
			limit = int(value)
		}

		offset := 0
		if raw, exists := doc["offset"]; exists {
			value, ok := service.GetIntField(doc, "offset")
			if !ok {
				fatal(&clierr.CLIError{
					Code:          clierr.ErrInvalidArgument,
					Message:       "The 'offset' parameter must be an integer.",
					InvalidParams: map[string]interface{}{"offset": raw},
				})
			}
			offset = int(value)
		}

		input := &service.ListTasksInput{
			ID:        listFilterID,
			Milestone: listFilterMilestone,
			Sprint:    listFilterSprint,
			Actor:     listFilterActor,
			Statuses:  listStatuses,
			Query:     listFilterQuery,
			SortBy:    listSortBy,
			Limit:     limit,
			Offset:    offset,
			Deleted:   deleted,
		}

		// block_reason is a case-insensitive substring match on the stored
		// block reasons; '%', '_', and '\' are literal. The service escapes the
		// value for LIKE ... ESCAPE '\'.
		if raw, exists := doc["block_reason"]; exists {
			s, isString := raw.(string)
			if !isString {
				fatal(&clierr.CLIError{
					Code:          clierr.ErrInvalidArgument,
					Message:       "The 'block_reason' parameter must be a string.",
					InvalidParams: map[string]interface{}{"block_reason": raw},
				})
			}
			input.BlockReason = s
		}

		database := openDB()
		defer database.Close()

		result, err := service.ListTasks(database, input)
		if err != nil {
			fatal(err)
		}

		renderListResult(result)
	},
}

// renderListResult prints the list result as two-space indented JSON.
func renderListResult(result *service.ListTaskResult) {
	jsonData, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		fatal(err)
	}

	fmt.Println(string(jsonData))
}

func init() {
	rootCmd.AddCommand(listCmd)

	listCmd.Flags().StringVarP(&listJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
