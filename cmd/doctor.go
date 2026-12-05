package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/rwbaskette/taskflow/internal/anchor"
	"github.com/rwbaskette/taskflow/internal/service"
	"github.com/spf13/cobra"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Inspect database health without changing it",
	Long: `Run read-only health checks on the taskflow database and print a JSON
document. doctor never migrates, never writes a row, and never changes a pragma.
Checks, in order: anchor, database_open, quick_check, schema_version,
logs_fts_integrity, orphan_logs, sizes, writable.

Exit 0 when no check reports an error (warnings do not fail), exit 1 with the
document on stdout when any check reports an error, and exit 2 with plain text
when the anchor cannot be resolved, the database is missing, or the schema is
newer than this binary supports.`,
	Example: `  taskflow doctor
  TASKFLOW_DIR=/srv/taskflow taskflow doctor`,
	Args: cobra.NoArgs,
	Run:  runDoctor,
}

// resolveDoctorAnchorInfo resolves the anchor for the document's anchor check.
// It exits 2 through printAnchorError when the anchor cannot be resolved, so
// doctor never emits a JSON document for an anchor failure.
func resolveDoctorAnchorInfo() *service.AnchorInfo {
	if dir := os.Getenv("TASKFLOW_DIR"); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			abs = dir
		}
		return &service.AnchorInfo{
			Kind:       "env",
			AnchorPath: abs,
			DBPath:     filepath.Join(abs, "tasks.db"),
			Chain:      []string{},
		}
	}

	a, aerr := anchor.Resolve("")
	if aerr != nil {
		printAnchorError(aerr) // always exits 2
	}

	kind := "dir"
	if a.Kind == anchor.KindPointer {
		kind = "pointer"
	}
	return &service.AnchorInfo{
		Kind:          kind,
		AnchorPath:    a.AnchorPath,
		DBPath:        a.DBPath,
		Chain:         a.Chain,
		PointerTarget: a.PointerTarget,
		PointerStatus: a.PointerStatus,
	}
}

// runDoctor implements SPEC 8.15. The document on stdout is the product: an
// exit-1 result is never accompanied by a JSON error line on stderr.
func runDoctor(cmd *cobra.Command, args []string) {
	info := resolveDoctorAnchorInfo()

	// The TASKFLOW_DIR branch of db.DefaultDBPath is exempt from the missing
	// database stat-check (runtime commands auto-create there). doctor must
	// not create anything, so it reports the standard missing-database plain
	// text instead of failing later with a JSON error.
	if info.Kind == "env" {
		if _, statErr := os.Stat(info.DBPath); errors.Is(statErr, os.ErrNotExist) {
			printAnchorError(&anchor.AnchorError{
				Chain:       info.Chain,
				PointerPath: info.DBPath,
				Reason:      anchor.ReasonMissingDB,
			}) // always exits 2
		}
	}

	database := openReadOnly() // exits 2 on anchor/missing-DB/newer-schema

	out, err := service.Doctor(database, info, time.Now())
	if err != nil {
		database.Close()
		fatal(err)
	}
	database.Close()

	emitDocument(out)

	if out.Errors > 0 {
		os.Exit(1)
	}
	os.Exit(0)
}

func init() {
	rootCmd.AddCommand(doctorCmd)
}
