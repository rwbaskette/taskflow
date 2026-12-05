package cmd

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"
)

var logSearchJSON string

var logSearchCmd = &cobra.Command{
	Use:   "search",
	Short: "Find log entries; results are excerpts only",
	Long: `Find a small, ranked, filtered window of log entries.

Results are excerpts only: each result carries a short excerpt and
content_length, never the full content. Use tail to read full entries.

The log is append-only: entries cannot be edited or deleted. The log records
process facts (what ran, what failed, what was decided and why) and must not
duplicate git diffs or file contents.

Categories: build, test, error, decision, note.

Filters: query, category, actor, task_id, since, until, limit, offset.
limit defaults to 20 and must be between 1 and 100. offset defaults to 0 and
must be between 0 and 100000. An empty document lists the newest entries.

JSON is optional: pass a document with -j/--json, as a positional argument, or
on stdin with -. The default document is {}.

Output is indented JSON with entries, total, limit, offset, and has_more.

Never write secrets, credentials, tokens, or personal data to the log: it is
plaintext in the project database.`,
	Example: `  taskflow log search '{"query":"linker error","category":"build","task_id":"12"}'
  taskflow log search '{"query":"fts5","since":"2026-11-01T00:00:00Z","limit":5,"offset":5}'
  taskflow log search '{}'    # newest 20 entries, excerpt only`,
	Args: cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		// openDB runs first so anchor failures keep the plain-text exit-2
		// contract (SPEC 10.1), before any JSON argument handling.
		database := openDB()
		defer database.Close()

		// JSON is optional; "{}" yields the default listing. jsonDoc also
		// treats an empty argument as absent and owns the "-" stdin case.
		doc := jsonDoc(logSearchJSON, args, "{}")

		query, _ := service.GetStringFieldTrim(doc, "query")
		category, _ := service.GetStringFieldTrim(doc, "category")
		actor, _ := service.GetStringFieldTrim(doc, "actor")
		taskID, _ := service.GetStringFieldTrim(doc, "task_id")
		since, _ := service.GetStringFieldTrim(doc, "since")
		until, _ := service.GetStringFieldTrim(doc, "until")

		// An explicit 0 is present but meaningless: the service reads 0 as
		// "not supplied" and would silently apply the default. Reject it here
		// so the caller hears about the mistake. Range checks stay in the
		// service; this layer decides key presence and rejects non-integer
		// values before they can be truncated.
		limit, limitSet := logOptionalIntField(doc, "limit")
		if limitSet && limit == 0 {
			fatal(&clierr.CLIError{
				Code:          clierr.ErrInvalidArgument,
				Message:       "limit must be an integer between 1 and 100",
				InvalidParams: map[string]interface{}{"limit": 0},
			})
		}

		// offset 0 is the documented default, so a present zero is passed
		// through unchanged; the service rejects negative and oversized
		// values.
		offset, _ := logOptionalIntField(doc, "offset")

		result, err := service.SearchLogs(database, &service.SearchLogsInput{
			Query:    query,
			Category: category,
			Actor:    actor,
			TaskID:   taskID,
			Since:    since,
			Until:    until,
			Limit:    limit,
			Offset:   offset,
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

// logOptionalIntField extracts an optional integer field. The present flag
// reports key presence, not value, so callers can reject an explicit 0 that
// the service layer would otherwise treat as "not supplied". A present value
// that is not an integer JSON number is INVALID_ARGUMENT.
func logOptionalIntField(doc map[string]interface{}, field string) (value int, present bool) {
	raw, exists := doc[field]
	if !exists {
		return 0, false
	}

	// JSON numbers decode to float64. Values outside int32 are rejected before
	// the conversion so the result cannot overflow on any platform.
	const (
		logInt32Min = -2147483648
		logInt32Max = 2147483647
	)

	num, ok := raw.(float64)
	if !ok || math.Trunc(num) != num || num < logInt32Min || num > logInt32Max {
		fatal(&clierr.CLIError{
			Code:          clierr.ErrInvalidArgument,
			Message:       field + " must be an integer",
			InvalidParams: map[string]interface{}{field: raw},
		})
	}

	return int(num), true
}

func init() {
	logCmd.AddCommand(logSearchCmd)

	logSearchCmd.Flags().StringVarP(&logSearchJSON, "json", "j", "", "JSON document (use '-' for stdin)")
}
