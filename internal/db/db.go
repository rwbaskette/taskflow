package db

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rwbaskette/taskflow/internal/anchor"

	_ "modernc.org/sqlite"
)

// DB represents a database connection with connection pooling
type DB struct {
	conn *sql.DB
	path string
	mode string // "rw", "ro", or "immutable"
}

// NewDB creates a new database connection with connection pooling
func NewDB(dbPath string) (*DB, error) {
	// Resolve the database path to an absolute path
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve database path: %w", err)
	}

	// Ensure the directory exists
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create database directory: %w", err)
	}

	// Open database connection with SQLite
	conn, err := sql.Open("sqlite", "file:"+absPath+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout("+strconv.Itoa(busyTimeoutMillis)+")&_pragma=cache_size(10000)&_pragma=time_format(sqlite)")
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// Configure connection pool settings: a single connection avoids
	// intra-process SQLite lock contention in short-lived CLI processes.
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(5 * time.Minute)

	// Verify the connection is valid
	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	// Create the DB instance
	database := &DB{
		conn: conn,
		path: absPath,
		mode: "rw",
	}

	// Run forward-only schema migrations. NewDB is the only entry point that
	// runs DDL; the steady-state path performs no writes once user_version is
	// current, so read-only CLI invocations avoid schema write locks.
	if err := applyMigrations(conn, migrations); err != nil {
		conn.Close()
		return nil, err
	}

	return database, nil
}

// readOnlyOpenHook is the package-level test seam for OpenReadOnly: when
// non-nil it is called with the mode about to be opened, and a non-nil result
// fails that open attempt before any DSN is used. It is nil in production.
var readOnlyOpenHook func(mode string) error

// OpenReadOnly opens an existing database without creating directories,
// without running migrations, and without any write pragma. It first tries
// mode=ro and retries once with immutable=1 when that open or the ping fails
// with a read-only or "unable to open database file" error.
func OpenReadOnly(dbPath string) (*DB, error) {
	absPath, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve database path: %w", err)
	}

	if _, err := os.Stat(absPath); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("database file %s does not exist: %w", absPath, os.ErrNotExist)
		}
		return nil, fmt.Errorf("failed to stat database file: %w", err)
	}

	database, err := openReadOnlyConn(absPath, "ro")
	if err == nil {
		return database, nil
	}

	if isReadOnlyOpenError(err) {
		database, retryErr := openReadOnlyConn(absPath, "immutable")
		if retryErr == nil {
			return database, nil
		}
		return nil, fmt.Errorf("failed to open database read-only: %w", retryErr)
	}

	return nil, fmt.Errorf("failed to open database read-only: %w", err)
}

// openReadOnlyConn opens one read-only connection in the given mode ("ro" or
// "immutable"), pings it, and refuses a schema newer than schemaVersion. Every
// error path closes the connection. No migration and no MkdirAll runs here.
func openReadOnlyConn(absPath, mode string) (*DB, error) {
	if readOnlyOpenHook != nil {
		if err := readOnlyOpenHook(mode); err != nil {
			return nil, err
		}
	}

	dsn := "file:" + absPath + "?mode=ro&_pragma=busy_timeout(" + strconv.Itoa(busyTimeoutMillis) + ")&_pragma=time_format(sqlite)"
	if mode == "immutable" {
		dsn += "&immutable=1"
	}

	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}

	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	conn.SetConnMaxLifetime(5 * time.Minute)

	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, err
	}

	var current int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&current); err != nil {
		conn.Close()
		return nil, fmt.Errorf("failed to read schema version: %w", err)
	}
	if current > schemaVersion {
		conn.Close()
		return nil, &SchemaTooNewError{Found: current, Supported: schemaVersion}
	}

	return &DB{conn: conn, path: absPath, mode: mode}, nil
}

// isReadOnlyOpenError reports the failures OpenReadOnly retries with
// immutable=1: a read-only filesystem or an unopenable database file.
func isReadOnlyOpenError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "readonly") ||
		strings.Contains(msg, "read-only") ||
		strings.Contains(msg, "unable to open database file")
}

// ReadOnly reports whether this handle is read-only.
func (db *DB) ReadOnly() bool {
	return db.ReadOnlyMode() != "rw"
}

// ReadOnlyMode returns the open mode: "rw", "ro", or "immutable".
func (db *DB) ReadOnlyMode() string {
	if db == nil || db.mode == "" {
		return "rw"
	}
	return db.mode
}

// SchemaVersion returns the database's PRAGMA user_version.
func (db *DB) SchemaVersion() (int, error) {
	if db == nil || db.conn == nil {
		return 0, ErrNilDB
	}
	var version int
	if err := db.conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return 0, fmt.Errorf("failed to read schema version: %w", err)
	}
	return version, nil
}

// Close closes the database connection
func (db *DB) Close() error {
	if db.conn != nil {
		return db.conn.Close()
	}
	return nil
}

// Path returns the absolute path to the database file
func (db *DB) Path() string {
	return db.path
}

// FileSizes returns the byte sizes of the database file and its -wal file. A
// missing -wal file is reported as zero.
func (db *DB) FileSizes() (size int64, walSize int64, err error) {
	if db == nil {
		return 0, 0, ErrNilDB
	}
	fi, err := os.Stat(db.path)
	if err != nil {
		return 0, 0, err
	}
	size = fi.Size()
	walInfo, walErr := os.Stat(db.path + "-wal")
	if walErr == nil {
		walSize = walInfo.Size()
	} else if !os.IsNotExist(walErr) {
		return 0, 0, walErr
	}
	return size, walSize, nil
}

// DefaultDBPath resolves the database path (taskflow-init-anchor.md sections
// 3 and 9):
//
//  1. TASKFLOW_DIR set and non-empty: abs($TASKFLOW_DIR/tasks.db). The walk is
//     skipped entirely; env always wins; contract unchanged (the DB is
//     auto-created there, as before).
//  2. Otherwise the anchor walk (internal/anchor.Resolve from the
//     symlink-resolved cwd). A directory anchor or a valid pointer anchor
//     yields its DBPath. No DB is created here.
//
// On failure it returns ("", err). A dangling pointer maps to an *AnchorError
// with Reason "dangling" and the pointer file path, so runtime commands fail
// with the section 6 pointer-error contract; it never silently auto-creates a
// dangling target (design section 2); the *AnchorError is built from the
// Reason constant, matching the package's own conventions. Not-found,
// malformed, and wrong-type errors are returned as Resolve produced them.
//
// Walk branch only: after a successful Resolve the resolved DBPath is
// stat-checked. When the DB file is missing (deleted by hand, or a pointer to
// an existing anchor home whose tasks.db is absent), it returns an
// *AnchorError with Reason "missing-db" and the DB path instead of the path,
// so runtime commands never silently auto-create an empty DB over a deleted
// one (design section 3: "No DB is created. Only taskflow init creates or
// repairs."). The TASKFLOW_DIR env branch above is exempt by design.
func DefaultDBPath() (string, error) {
	if dir := os.Getenv("TASKFLOW_DIR"); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			abs = dir
		}
		return filepath.Join(abs, "tasks.db"), nil
	}

	a, aerr := anchor.Resolve("")
	if aerr != nil {
		return "", aerr
	}
	if a.PointerStatus == anchor.StatusDangling {
		return "", &anchor.AnchorError{
			Chain:       a.Chain,
			PointerPath: filepath.Join(a.AnchorPath, ".taskflow"),
			Reason:      anchor.ReasonDangling,
		}
	}
	// The anchor resolved; the DB file itself may still be gone. NewDB would
	// silently auto-create an empty DB here, which section 3 forbids.
	if _, serr := os.Stat(a.DBPath); os.IsNotExist(serr) {
		return "", &anchor.AnchorError{
			Chain:       a.Chain,
			PointerPath: a.DBPath,
			Reason:      anchor.ReasonMissingDB,
		}
	}
	return a.DBPath, nil
}
