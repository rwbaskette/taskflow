package db

// This file holds the read-only database primitives `taskflow doctor` uses
// (SPEC 8.15). Nothing here writes a row or a pragma in normal operation; the
// only write-capable helper is OpenReadWriteNoMigrate, which service/doctor.go
// uses for the FTS5 integrity-check statement alone.
//
// The page_count and freelist_count helpers are private and carry a
// doctor-specific prefix because internal/db/stats.go is owned by a different
// branch and may define helpers with the same SQL.

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ExpectedSchemaVersion is the schema version this binary supports, exposed
// for the doctor document's expected_version field without duplicating the
// constant in a higher layer.
const ExpectedSchemaVersion = schemaVersion

// QuickCheck runs PRAGMA quick_check on this handle. It returns nil only when
// SQLite answers with the single row "ok". Any other row set, including a
// file-is-not-a-database error, is reported as an error.
func (db *DB) QuickCheck() error {
	if db == nil || db.conn == nil {
		return ErrNilDB
	}

	rows, err := db.conn.Query("PRAGMA quick_check")
	if err != nil {
		return fmt.Errorf("quick_check failed: %w", err)
	}
	defer rows.Close()

	var results []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("quick_check failed: %w", err)
		}
		results = append(results, line)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("quick_check failed: %w", err)
	}

	if len(results) == 1 && strings.EqualFold(strings.TrimSpace(results[0]), "ok") {
		return nil
	}
	if len(results) == 0 {
		return fmt.Errorf("quick_check returned no rows")
	}
	return fmt.Errorf("quick_check: %s", strings.Join(results, "; "))
}

// LogsFTSIntegrityCheck runs the FTS5 integrity-check command against the
// logs_fts index. SQLite rejects this command on a read-only handle, so the
// caller must pass a read-write handle. The statement verifies the index
// against the logs content table and changes no row.
func (db *DB) LogsFTSIntegrityCheck() error {
	if db == nil || db.conn == nil {
		return ErrNilDB
	}
	if _, err := db.execWrite("INSERT INTO logs_fts(logs_fts) VALUES('integrity-check')"); err != nil {
		return fmt.Errorf("logs_fts integrity-check failed: %w", err)
	}
	return nil
}

// CountOrphanLogs returns the number of log rows whose task_id is non-empty
// but has no matching row in the live tasks table. A task in deleted_tasks is
// not a live task, so a log that still points at a deleted task counts as an
// orphan; SPEC 8.15 classifies this as a warning, never an error.
func (db *DB) CountOrphanLogs() (int, error) {
	if db == nil || db.conn == nil {
		return 0, ErrNilDB
	}

	var count int
	err := db.conn.QueryRow(`
		SELECT COUNT(*) FROM logs
		WHERE task_id IS NOT NULL
		  AND TRIM(task_id) <> ''
		  AND task_id NOT IN (SELECT id FROM tasks)
	`).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count orphan logs: %w", err)
	}
	return count, nil
}

// DoctorPageStats returns PRAGMA page_count and PRAGMA freelist_count values
// for the doctor sizes check. The helper names are unique to this file.
func (db *DB) DoctorPageStats() (pageCount int64, freePages int64, err error) {
	if db == nil || db.conn == nil {
		return 0, 0, ErrNilDB
	}
	pageCount, err = doctorPageCount(db.conn)
	if err != nil {
		return 0, 0, err
	}
	freePages, err = doctorFreePages(db.conn)
	if err != nil {
		return 0, 0, err
	}
	return pageCount, freePages, nil
}

// doctorPageCount reads PRAGMA page_count.
func doctorPageCount(conn *sql.DB) (int64, error) {
	var n int64
	if err := conn.QueryRow("PRAGMA page_count").Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to read page_count: %w", err)
	}
	return n, nil
}

// doctorFreePages reads PRAGMA freelist_count.
func doctorFreePages(conn *sql.DB) (int64, error) {
	var n int64
	if err := conn.QueryRow("PRAGMA freelist_count").Scan(&n); err != nil {
		return 0, fmt.Errorf("failed to read freelist_count: %w", err)
	}
	return n, nil
}

// OpenReadWriteNoMigrate opens an existing database read-write without running
// any DDL. It exists for the doctor FTS integrity check on a schema version
// older than the binary's, where db.NewDB would apply a migration. Only the
// doctor's short-lived integrity check may use it; no migration and no
// directory creation runs here.
func OpenReadWriteNoMigrate(dbPath string) (*DB, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve database path: %w", err)
	}

	dsn := "file:" + absPath + "?_pragma=busy_timeout(" + strconv.Itoa(busyTimeoutMillis) + ")&_pragma=time_format(sqlite)"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open database read-write: %w", err)
	}

	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(5 * time.Minute)

	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to open database read-write: %w", err)
	}

	return &DB{conn: conn, path: absPath, mode: "rw"}, nil
}
