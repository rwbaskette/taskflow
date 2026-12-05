package cmd

import (
	"github.com/spf13/cobra"
)

var logCmd = &cobra.Command{
	Use:   "log",
	Short: "Append to and read the append-only project log",
	Long: `The log is an append-only project log stored in the taskflow database.
It records process facts: what ran, what failed, and what was decided and why.
Git records what the code became, so do not duplicate git diffs or file
contents in the log; git already stores those.

Entries are append-only: they cannot be edited or deleted.

Never write secrets, credentials, tokens, or personal data to the log: it is
plaintext in the project database.

Every subcommand takes JSON as a positional argument, with -j/--json, or from
stdin with -. add requires a document; search and tail default to {}.

Categories: build, test, error, decision, note (default: note).
The actor and content fields are required.

Subcommands:
  add     Append one process fact.
  search  Find entries; results are excerpts only.
  tail    Read the newest entries; results are full entries.`,
	Example: `  taskflow log add '{"actor":"build-agent","category":"error","content":"go build failed: undefined: sqlite3.FTS5"}'
  taskflow log add -j '{"actor":"reviewer","category":"decision","content":"use external-content FTS5 with triggers"}'
  echo '{"actor":"build-agent","content":"switched to user_version migrations"}' | taskflow log add -`,
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
}

func init() {
	rootCmd.AddCommand(logCmd)
}
