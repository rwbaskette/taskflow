package cmd

import (
	"github.com/spf13/cobra"
)

var telemetryCmd = &cobra.Command{
	Use:   "telemetry",
	Short: "Local usage telemetry",
	Long: `Inspect and export the local, content-free usage counters.

Telemetry is recorded only by allowlisted write commands and is stored in the
same database. It contains counts only: no content, path, task ID, actor,
session ID, hostname, or device identifier. Set TASKFLOW_NO_TELEMETRY=1 to
disable recording. Nothing is ever sent over a network.`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
}

func init() {
	rootCmd.AddCommand(telemetryCmd)
}
