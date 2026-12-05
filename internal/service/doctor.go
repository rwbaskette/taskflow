package service

// Doctor assembles the read-only health document of SPEC 8.15. It performs no
// data or schema write. The single exception is the FTS5 integrity-check
// statement, which SQLite rejects on a read-only handle: Doctor opens one
// short-lived read-write handle for that statement and skips the check when the
// handle cannot be opened.

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
)

// AnchorInfo is the anchor resolution the cmd layer hands to Doctor.
// Kind is one of "dir", "pointer", or "env".
type AnchorInfo struct {
	Kind          string
	AnchorPath    string
	DBPath        string
	Chain         []string
	PointerTarget string
	PointerStatus string
}

// DoctorCheck is one named health check in the doctor document.
type DoctorCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// DoctorDatabase is the database section of the doctor document.
type DoctorDatabase struct {
	Path            string `json:"path"`
	ReadOnlyMode    string `json:"read_only_mode"`
	SizeBytes       int64  `json:"size_bytes"`
	WALSizeBytes    int64  `json:"wal_size_bytes"`
	UserVersion     int    `json:"user_version"`
	ExpectedVersion int    `json:"expected_version"`
}

// DoctorOutput is the doctor document. Field order matches SPEC 8.15.
type DoctorOutput struct {
	Status   string         `json:"status"`
	Database DoctorDatabase `json:"database"`
	Checks   []DoctorCheck  `json:"checks"`
	Errors   int            `json:"errors"`
	Warnings int            `json:"warnings"`
}

// Doctor check status values.
const (
	checkOK      = "ok"
	checkWarning = "warning"
	checkError   = "error"
)

// doctorWALWarnBytes is the -wal size above which the sizes check warns
// (SPEC 8.15: 16 MiB).
const doctorWALWarnBytes int64 = 16 * 1024 * 1024

// Doctor runs the checks of SPEC 8.15 in their normative order and aggregates
// their statuses. now is reserved for time-relative checks; the current check
// set does not use it.
func Doctor(database *db.DB, anchorInfo *AnchorInfo, now time.Time) (*DoctorOutput, error) {
	if database == nil {
		return nil, fmt.Errorf("doctor: database handle is nil")
	}
	_ = now

	out := &DoctorOutput{
		Checks: []DoctorCheck{},
	}

	size, walSize, sizeErr := database.FileSizes()
	userVersion, versionErr := database.SchemaVersion()
	if versionErr != nil {
		userVersion = 0
	}

	out.Database = DoctorDatabase{
		Path:            database.Path(),
		ReadOnlyMode:    database.ReadOnlyMode(),
		SizeBytes:       size,
		WALSizeBytes:    walSize,
		UserVersion:     userVersion,
		ExpectedVersion: db.ExpectedSchemaVersion,
	}

	// 1. anchor: the cmd layer already resolved it; an anchor failure never
	// reaches this function.
	out.Checks = append(out.Checks, DoctorCheck{
		Name:   "anchor",
		Status: checkOK,
		Detail: doctorAnchorDetail(anchorInfo),
	})

	// 2. database_open: OpenReadOnly already succeeded before Doctor runs.
	mode := database.ReadOnlyMode()
	out.Checks = append(out.Checks, DoctorCheck{
		Name:   "database_open",
		Status: checkOK,
		Detail: "read-only mode " + mode,
	})

	// 3. quick_check on the read-only handle.
	quick := DoctorCheck{Name: "quick_check", Status: checkOK, Detail: "ok"}
	if err := database.QuickCheck(); err != nil {
		quick.Status = checkError
		quick.Detail = err.Error()
	}
	out.Checks = append(out.Checks, quick)

	// 4. schema_version against the supported version.
	schema := DoctorCheck{Name: "schema_version", Status: checkOK}
	switch {
	case versionErr != nil:
		schema.Status = checkError
		schema.Detail = versionErr.Error()
	case userVersion == db.ExpectedSchemaVersion:
		schema.Detail = fmt.Sprintf("schema version %d", userVersion)
	case userVersion < db.ExpectedSchemaVersion:
		schema.Status = checkWarning
		schema.Detail = fmt.Sprintf("schema version %d is lower than expected %d; upgrade needed", userVersion, db.ExpectedSchemaVersion)
	default:
		// OpenReadOnly refuses a newer schema, so this is defensive only.
		schema.Status = checkError
		schema.Detail = fmt.Sprintf("schema version %d is newer than supported %d", userVersion, db.ExpectedSchemaVersion)
	}
	out.Checks = append(out.Checks, schema)

	// 5. logs_fts_integrity, on a short-lived writable handle when possible.
	out.Checks = append(out.Checks, doctorFTSCheck(database.Path(), userVersion, versionErr))

	// 6. orphan_logs, skipped when the log tables do not exist.
	out.Checks = append(out.Checks, doctorOrphanCheck(database, userVersion, versionErr))

	// 7. sizes: byte sizes, page count, free pages.
	sizes := DoctorCheck{Name: "sizes", Status: checkOK}
	if sizeErr != nil {
		sizes.Status = checkError
		sizes.Detail = sizeErr.Error()
	} else {
		pageCount, freePages, pageErr := database.DoctorPageStats()
		switch {
		case pageErr != nil:
			sizes.Status = checkError
			sizes.Detail = pageErr.Error()
		case walSize > doctorWALWarnBytes:
			sizes.Status = checkWarning
			sizes.Detail = fmt.Sprintf("database %d bytes, wal %d bytes (above 16 MiB), %d pages, %d free", size, walSize, pageCount, freePages)
		default:
			sizes.Detail = fmt.Sprintf("database %d bytes, wal %d bytes, %d pages, %d free", size, walSize, pageCount, freePages)
		}
	}
	out.Checks = append(out.Checks, sizes)

	// 8. writable: file and directory modes from os.Stat only; no write.
	writable := DoctorCheck{Name: "writable", Status: checkOK}
	writable.Detail = doctorWritableDetail(database.Path())
	out.Checks = append(out.Checks, writable)

	for _, check := range out.Checks {
		switch check.Status {
		case checkError:
			out.Errors++
		case checkWarning:
			out.Warnings++
		}
	}

	switch {
	case out.Errors > 0:
		out.Status = checkError
	case out.Warnings > 0:
		out.Status = checkWarning
	default:
		out.Status = checkOK
	}

	return out, nil
}

// doctorAnchorDetail renders the anchor check detail for the resolved kind.
func doctorAnchorDetail(info *AnchorInfo) string {
	if info == nil {
		return "no anchor information"
	}
	switch info.Kind {
	case "dir":
		return "directory anchor at " + filepath.Join(info.AnchorPath, ".taskflow")
	case "pointer":
		pointerPath := filepath.Join(info.AnchorPath, ".taskflow")
		if info.PointerTarget != "" {
			return "pointer anchor at " + pointerPath + " -> " + info.PointerTarget
		}
		return "pointer anchor at " + pointerPath
	case "env":
		return "TASKFLOW_DIR override at " + info.AnchorPath
	default:
		return "anchor at " + info.AnchorPath
	}
}

// doctorFTSCheck runs the logs_fts integrity check. It is skipped below schema
// version 2, and skipped when the short-lived writable handle cannot be opened
// (read-only filesystem, lock, permissions). At the current schema version
// NewDB executes no DDL; for an older schema the no-migrate opener is used so
// doctor never upgrades the file it reports on.
func doctorFTSCheck(path string, userVersion int, versionErr error) DoctorCheck {
	check := DoctorCheck{Name: "logs_fts_integrity", Status: checkOK, Detail: "ok"}
	if versionErr != nil {
		check.Status = checkWarning
		check.Detail = "skipped: database is read-only"
		return check
	}
	if userVersion < 2 {
		check.Status = checkWarning
		check.Detail = "skipped: logs_fts does not exist"
		return check
	}

	writable, err := openDoctorWritable(path, userVersion)
	if err != nil {
		check.Status = checkWarning
		check.Detail = "skipped: database is read-only"
		return check
	}
	defer writable.Close()

	if err := writable.LogsFTSIntegrityCheck(); err != nil {
		check.Status = checkError
		check.Detail = err.Error()
	}
	return check
}

// openDoctorWritable opens the one short-lived writable handle doctor may use.
func openDoctorWritable(path string, userVersion int) (*db.DB, error) {
	if userVersion >= db.ExpectedSchemaVersion {
		return db.NewDB(path)
	}
	return db.OpenReadWriteNoMigrate(path)
}

// doctorOrphanCheck counts non-empty logs.task_id values without a live task.
func doctorOrphanCheck(database *db.DB, userVersion int, versionErr error) DoctorCheck {
	check := DoctorCheck{Name: "orphan_logs", Status: checkOK, Detail: "no orphan log entries"}
	if versionErr != nil {
		check.Status = checkWarning
		check.Detail = "skipped: logs do not exist"
		return check
	}
	if userVersion < 2 {
		check.Status = checkWarning
		check.Detail = "skipped: logs do not exist"
		return check
	}

	orphans, err := database.CountOrphanLogs()
	if err != nil {
		check.Status = checkError
		check.Detail = err.Error()
		return check
	}
	if orphans > 0 {
		check.Status = checkWarning
		check.Detail = fmt.Sprintf("%d log entries reference missing tasks", orphans)
	}
	return check
}

// doctorWritableDetail reports the database file and directory modes from
// os.Stat only. A stat failure is described inline; the check itself performs
// no write and stays ok.
func doctorWritableDetail(path string) string {
	fileMode := "unknown"
	if fi, err := os.Stat(path); err == nil {
		fileMode = fmt.Sprintf("%#o", fi.Mode().Perm())
	}
	dirMode := "unknown"
	if fi, err := os.Stat(filepath.Dir(path)); err == nil {
		dirMode = fmt.Sprintf("%#o", fi.Mode().Perm())
	}
	return fmt.Sprintf("file mode %s, directory mode %s", fileMode, dirMode)
}
