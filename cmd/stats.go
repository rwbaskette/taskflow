package cmd

// The stats command reports read-only aggregate counts (SPEC 8.14). It opens
// the database with openReadOnly, never migrates, and never writes. The output
// is always an indented JSON document and ignores --format.

import (
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/rwbaskette/taskflow/internal/service"
	"github.com/rwbaskette/taskflow/internal/telemetry"
)

var statsCmd = &cobra.Command{
	Use:   "stats",
	Short: "Show aggregate task, log, and database counts",
	Long: `Show read-only aggregate counts for the project database.

The document includes task counts by status, milestone, sprint, and actor,
task age buckets, lease counts, deleted-task and log totals, and database file
facts. The database is opened read-only, so stats never migrates and never
writes.

On a schema version 2 database, stats reports what is available and prints a
one-line warning to stderr: the database needs an upgrade.`,
	Example: `  taskflow stats`,
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		database := openReadOnly()
		defer database.Close()

		output, err := service.Stats(database, time.Now().UTC(), telemetry.Enabled())
		if err != nil {
			fatal(err)
		}

		if output.SchemaVersion == 2 {
			fmt.Fprintln(os.Stderr, "taskflow: schema version 2 needs an upgrade; run any write command or taskflow init")
		}

		emitDocument(output)
	},
}

func init() {
	rootCmd.AddCommand(statsCmd)
}
