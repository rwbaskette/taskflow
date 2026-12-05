package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rwbaskette/taskflow/internal/anchor"
	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/service"
	"github.com/rwbaskette/taskflow/internal/telemetry"
	"github.com/rwbaskette/taskflow/internal/version"
	"github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
	Use:   "taskflow",
	Short: "A task management CLI tool",
	Long: `Task is a CLI tool for managing tasks with support for
adding, updating, completing, blocking, listing, and resetting tasks.

For more information, visit the project documentation.

Environment Variables:
  TASKFLOW_DIR  Custom directory for the database (default: .taskflow)
                  When set, the database will be created at $TASKFLOW_DIR/tasks.db
                  Example: TASKFLOW_DIR=/tmp/work/taskflow taskflow list`,
	Version: version.Version,
	Run: func(cmd *cobra.Command, args []string) {
		if len(args) == 0 {
			_ = cmd.Help()
		}
	},
}

func Execute() {
	if err := rootCmd.Execute(); err != nil {
		os.Exit(1)
	}
}

// fatal reports err via clierr.HandleError and exits. HandleError exits 1
// on every non-nil error (both the JSON and the marshal-fallback branches end
// in os.Exit(1); it returns only when err is nil). fatal is only ever called
// with a non-nil error, but the trailing os.Exit(1) keeps the helper
// provably noreturn regardless.
func fatal(err error) {
	recordFailure(err)
	clierr.HandleError(err)
	os.Exit(1) // unreachable for non-nil err; guarantees fatal never returns
}

// fatal2 prints err as a plain-text one-liner to stderr and exits 2. It is
// the init-style fatal path: human-readable text, exit code 2, no JSON.
func fatal2(err error) {
	fmt.Fprintf(os.Stderr, "taskflow: %v\n", err)
	os.Exit(2)
}

// openDB resolves the default database path and opens it, printing the
// section 6 error contract (exit 2) on anchor failures and the JSON error
// contract (exit 1) on open failures. It never returns on error: callers can
// rely on a non-nil *db.DB. openDB does not close the DB; callers defer
// database.Close().
func openDB() *db.DB {
	path, err := db.DefaultDBPath()
	if err != nil {
		printAnchorError(err) // always exits 2 (os.Exit(2) is its last statement)
		os.Exit(2)            // unreachable; keeps openDB provably noreturn here
	}
	resolvedDBPath = path
	database, err := db.NewDB(path)
	if err != nil {
		var schemaTooNew *db.SchemaTooNewError
		if errors.As(err, &schemaTooNew) {
			printSchemaTooNewError(schemaTooNew) // always exits 2
		}
		fatal(err)
	}
	return database
}

// openReadOnly mirrors openDB for the read-only commands (stats, doctor,
// export). It resolves the default database path, prints the section 6 error
// contract (exit 2) on anchor and missing-database failures, opens the
// database without migrations, and maps a schema-newer error to exit 2. It
// never returns on error; callers defer database.Close().
func openReadOnly() *db.DB {
	path, err := db.DefaultDBPath()
	if err != nil {
		printAnchorError(err) // always exits 2 (os.Exit(2) is its last statement)
		os.Exit(2)            // unreachable; keeps openReadOnly provably noreturn here
	}
	database, err := db.OpenReadOnly(path)
	if err != nil {
		var schemaTooNew *db.SchemaTooNewError
		if errors.As(err, &schemaTooNew) {
			printSchemaTooNewError(schemaTooNew) // always exits 2
		}
		fatal(err)
	}
	return database
}

// statusAliases maps the accepted status aliases (lowercase) to their
// canonical storable values (the canonical values are listed in
// db.ValidStatuses).
var statusAliases = map[string]string{
	"pending":     "todo",
	"in-progress": "in_progress",
	"inprogress":  "in_progress",
	"completed":   "done",
}

// canonicalStatus returns the canonical storable status for the given value:
// the alias's canonical value for an alias, the lowercased value unchanged
// for an already-canonical status, and "" for anything else ("all" included,
// which is a list-only concept and must never be stored).
func canonicalStatus(status string) string {
	s := strings.ToLower(strings.TrimSpace(status))
	if slices.Contains(db.ValidStatuses, s) {
		return s
	}
	return statusAliases[s]
}

// normalizeStatus validates the status via clierr.ValidateStatus (exiting
// via fatal on error), maps it to its canonical storable value, and returns
// it. An accepted value with no canonical mapping (only "all") is fatal.
func normalizeStatus(status string) string {
	if err := clierr.ValidateStatus(status); err != nil {
		fatal(err)
	}
	canonical := canonicalStatus(status)
	if canonical == "" {
		fatal(clierr.ValidationError("status",
			fmt.Sprintf("'%s' is not a valid task status", status),
			"Valid statuses: "+strings.Join(db.ValidStatuses, ", ")))
	}
	return canonical
}

// validateOptionalTaskFields validates the already-extracted optional task
// field values (title, milestone, actor), exiting via fatal on the first
// invalid value. Empty values are treated as absent and are valid; the
// callers extract the fields with service.GetStringFieldTrim, which trims
// each value and reports empty ones as absent. Status is not validated here:
// callers normalize it with normalizeStatus. Shared by update and complete.
func validateOptionalTaskFields(title, milestone, actor string) {
	if title != "" {
		if err := clierr.ValidateTitle(title); err != nil {
			fatal(err)
		}
	}
	if milestone != "" {
		if err := clierr.ValidateMilestone(milestone); err != nil {
			fatal(err)
		}
	}
	if actor != "" {
		if err := clierr.ValidateActor(actor); err != nil {
			fatal(err)
		}
	}
}

// jsonDoc parses the shared JSON document argument: the -j/--json flag wins,
// then args[0]; when both are empty, emptyDefault is used ("{}" for the
// tolerant commands list and reset) or MissingArgumentError is fatal (the
// strict commands). ParseJSONFromArg handles the "-" stdin convention.
// Like openDB, it never returns on error: callers can rely on a non-nil doc.
func jsonDoc(flagVal string, args []string, emptyDefault string) map[string]interface{} {
	arg := flagVal
	if arg == "" && len(args) > 0 {
		arg = args[0]
	}
	if arg == "" {
		if emptyDefault == "" {
			fatal(clierr.MissingArgumentError("json", "provide JSON document via argument or stdin"))
		}
		arg = emptyDefault
	}
	doc, err := service.ParseJSONFromArg(arg)
	if err != nil {
		fatal(err)
	}
	return doc
}

// printTaskResult prints the shared success report for add and update.
func printTaskResult(verb string, task *db.Task) {
	fmt.Println("Task " + verb + " successfully:")
	fmt.Printf("  ID: %s\n", task.ID)
	fmt.Printf("  Title: %s\n", task.Title)
	fmt.Printf("  Description: %s\n", task.Description)
	fmt.Printf("  Milestone: %s\n", task.Milestone)
	if task.Actor != "" {
		fmt.Printf("  Actor: %s\n", task.Actor)
	}
	fmt.Printf("  Status: %s\n", task.Status)
}

// printStatusResult prints the short success report (ID, Title, Status only)
// shared by block, complete, and unblock.
func printStatusResult(verb string, task *db.Task) {
	fmt.Println("Task " + verb + " successfully:")
	fmt.Printf("  ID: %s\n", task.ID)
	fmt.Printf("  Title: %s\n", task.Title)
	fmt.Printf("  Status: %s\n", task.Status)
}

// printStartResult prints the claim report for start: ID, title, status, lease
// owner, and the lease deadline in RFC3339.
func printStartResult(task *db.Task) {
	fmt.Println("Task started successfully:")
	fmt.Printf("  ID: %s\n", task.ID)
	fmt.Printf("  Title: %s\n", task.Title)
	fmt.Printf("  Status: %s\n", task.Status)
	fmt.Printf("  Owner: %s\n", task.Actor)
	leaseUntil := ""
	if task.LeaseUntil != nil {
		leaseUntil = task.LeaseUntil.UTC().Format(time.RFC3339)
	}
	fmt.Printf("  Lease Until: %s\n", leaseUntil)
}

// printTouchResult prints the lease-extension report for touch: ID, owner, and
// the new lease deadline in RFC3339.
func printTouchResult(task *db.Task) {
	fmt.Println("Task touched successfully:")
	fmt.Printf("  ID: %s\n", task.ID)
	fmt.Printf("  Owner: %s\n", task.Actor)
	leaseUntil := ""
	if task.LeaseUntil != nil {
		leaseUntil = task.LeaseUntil.UTC().Format(time.RFC3339)
	}
	fmt.Printf("  Lease Until: %s\n", leaseUntil)
}

// parseExpectedVersion parses the optional expected_version field for the
// commands that accept it. It returns nil when the key is absent and exits via
// fatal with INVALID_ARGUMENT when the value is not an integer >= 0.
func parseExpectedVersion(doc map[string]interface{}) *int64 {
	raw, exists := doc["expected_version"]
	if !exists {
		return nil
	}

	version, ok := service.GetIntField(doc, "expected_version")
	if !ok || version < 0 {
		fatal(&clierr.CLIError{
			Code:          clierr.ErrInvalidArgument,
			Message:       "The 'expected_version' parameter must be an integer greater than or equal to 0.",
			InvalidParams: map[string]interface{}{"expected_version": raw},
		})
	}

	return &version
}

// pointerReasonText maps an anchor reason to the section 6 pointer-error
// reason text.
func pointerReasonText(reason string) string {
	switch reason {
	case anchor.ReasonMalformed:
		return "malformed"
	case anchor.ReasonDangling:
		return "dangling (target missing)"
	case anchor.ReasonWrongType:
		return "wrong target type"
	default:
		return reason
	}
}

// renderAnchorError renders the section 6 error contract in plain text (no
// color, no JSON; agents parse plain text). It returns the full multi-line
// message including a trailing newline, so `where` can print stdout before
// the same rendering goes to stderr with exit 2.
func renderAnchorError(err error) string {
	var aerr *anchor.AnchorError
	if !errors.As(err, &aerr) {
		// Defensive: not an anchor error. Plain text, exit 2 path.
		return fmt.Sprintf("taskflow: %s\n", err.Error())
	}

	switch {
	case errors.Is(err, anchor.ErrNotFound):
		// The chain from AnchorError ends at the filesystem root; the
		// printer annotates the stop reason itself (AnchorError has no
		// StopReason field).
		var b strings.Builder
		fmt.Fprint(&b, "taskflow: no .taskflow anchor found\nsearched:\n")
		printChain(&b, aerr.Chain, "(filesystem root reached, no .taskflow)")
		if len(aerr.Chain) == 1 && filepath.IsAbs(aerr.Chain[0]) {
			// A not-found chain of length one with an absolute start dir means
			// the walk started at the filesystem root: the launcher ran with
			// the root as its working directory and no anchor can exist above
			// it. (A length-one chain can also come from a non-absolute start
			// fallback such as "." when os.Getwd fails; the IsAbs check keeps
			// the note off that case.) Print the actual start dir, portable
			// across volume roots.
			fmt.Fprintf(&b, "note: the search started at the filesystem root; the process that started taskflow ran with cwd=%s and no anchor can exist above it; fix the launcher's working directory or set TASKFLOW_DIR\n", aerr.Chain[0])
		}
		fmt.Fprint(&b, "remedy: run `taskflow init` in the project root (--target <path> shares one DB across checkouts)\n")
		fmt.Fprint(&b, "or set TASKFLOW_DIR to override\n")
		return b.String()

	case aerr.Reason == anchor.ReasonMissingDB:
		// The anchor resolved but the DB file is gone (deleted by hand, or a
		// pointer to an anchor home whose tasks.db is absent). PointerPath
		// carries the missing DB path here, set by db.DefaultDBPath.
		return fmt.Sprintf("taskflow: %s is missing\nremedy: run `taskflow init` to create or repair the database\n", aerr.PointerPath)

	case errors.Is(err, anchor.ErrDanglingPointer):
		b := fmt.Sprintf("taskflow: %s is %s\n", aerr.PointerPath, pointerReasonText(aerr.Reason))
		b += "remedy: run `taskflow init` to create or repair the database\n"
		return b

	default:
		// malformed or wrong-type
		b := fmt.Sprintf("taskflow: %s is %s\n", aerr.PointerPath, pointerReasonText(aerr.Reason))
		b += "remedy: fix by hand, or run `taskflow init --force` below it to shadow it\n"
		return b
	}
}

// printAnchorError prints the section 6 error contract to stderr in plain
// text and exits 2 directly. Anchor errors must never go through
// clierr.HandleError (JSON, exit 1); they render as plain text here.
func printAnchorError(err error) {
	fmt.Fprint(os.Stderr, renderAnchorError(err))
	os.Exit(2)
}

// printSchemaTooNewError reports a database schema created by a newer taskflow
// binary. It follows the init-style contract: plain text on stderr, exit 2, and
// an explicit upgrade instruction. This binary never runs DDL against a newer
// schema.
func printSchemaTooNewError(err *db.SchemaTooNewError) {
	fmt.Fprintf(os.Stderr, "taskflow: database schema version %d is newer than the supported version %d\n", err.Found, err.Supported)
	fmt.Fprintf(os.Stderr, "remedy: upgrade the taskflow binary; this binary supports schema version %d\n", err.Supported)
	os.Exit(2)
}

// activeOperation is the canonical operation name of the running command
// (SPEC 10.4); resolvedDBPath is set by openDB.
var (
	activeOperation string
	resolvedDBPath  string
)

// telemetryAllowlist names the write commands that record one usage row.
var telemetryAllowlist = map[string]bool{
	"add": true, "update": true, "start": true, "touch": true,
	"complete": true, "block": true, "unblock": true, "delete": true,
	"restore": true, "reset-timedout": true, "log-add": true,
	"batch": true, "import": true,
}

// canonicalOperationName maps a Cobra command to its canonical operation name:
// "taskflow log add" becomes "log-add"; the root command maps to "root".
func canonicalOperationName(cmd *cobra.Command) string {
	path := strings.TrimSpace(strings.TrimPrefix(cmd.CommandPath(), "taskflow"))
	if path == "" {
		return "root"
	}
	return strings.ReplaceAll(path, " ", "-")
}

// recordTelemetry records one allowlisted usage row. It is a no-op for read
// commands, for the root command, and before a database path is known.
func recordTelemetry(success bool, errorCode string) {
	if resolvedDBPath == "" || !telemetryAllowlist[activeOperation] {
		return
	}
	telemetry.Record(resolvedDBPath, activeOperation, success, errorCode, telemetry.Client())
}

// recordFailure records the failed allowlisted invocation. Commands that fail
// before openDB have no path and record nothing.
func recordFailure(err error) {
	code := "UNEXPECTED_ERROR"
	var cliErr *clierr.CLIError
	if errors.As(err, &cliErr) {
		code = string(cliErr.Code)
	}
	recordTelemetry(false, code)
}

func init() {
	rootCmd.PersistentPreRun = func(cmd *cobra.Command, args []string) {
		activeOperation = canonicalOperationName(cmd)
		validateOutputFormat()
	}
	rootCmd.PersistentPostRun = func(cmd *cobra.Command, args []string) {
		// batch records its own single row.
		if activeOperation == "batch" {
			return
		}
		recordTelemetry(true, "")
	}
}
