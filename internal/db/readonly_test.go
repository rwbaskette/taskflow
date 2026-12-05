package db

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// taskTableHasColumn reports whether PRAGMA table_info reports a column with
// the given name on the given table.
func taskTableHasColumn(t *testing.T, conn *sql.DB, table, column string) bool {
	t.Helper()
	rows, err := conn.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		t.Fatalf("PRAGMA table_info(%s): %v", table, err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info(%s): %v", table, err)
		}
		if name == column {
			return true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table_info(%s): %v", table, err)
	}
	return false
}

// TestOpenReadOnly_NoMigration proves OpenReadOnly opens a v2 file read-only
// and never runs the v3 migration.
func TestOpenReadOnly_NoMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")

	raw := openRawSQLite(t, path)
	if _, err := raw.Exec(schemaV1); err != nil {
		t.Fatalf("apply schemaV1: %v", err)
	}
	if _, err := raw.Exec(schemaV2); err != nil {
		t.Fatalf("apply schemaV2: %v", err)
	}
	if _, err := raw.Exec("PRAGMA user_version = 2"); err != nil {
		t.Fatalf("stamp user_version = 2: %v", err)
	}
	// Windows requires the raw handle closed before reopening.
	if err := raw.Close(); err != nil {
		t.Fatalf("close raw v2 database: %v", err)
	}

	db, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly(v2) error = %v", err)
	}
	defer db.Close()

	if !db.ReadOnly() {
		t.Error("db.ReadOnly() = false, want true")
	}
	if got := db.ReadOnlyMode(); got != "ro" {
		t.Errorf("db.ReadOnlyMode() = %q, want \"ro\"", got)
	}
	version, err := db.SchemaVersion()
	if err != nil {
		t.Fatalf("db.SchemaVersion() error = %v", err)
	}
	if version != 2 {
		t.Errorf("db.SchemaVersion() = %d, want 2", version)
	}
	if objectExists(t, db.conn, "table", "usage_events") {
		t.Error("usage_events exists; OpenReadOnly ran the v3 migration")
	}
	if taskTableHasColumn(t, db.conn, "tasks", "version") {
		t.Error("tasks.version exists; OpenReadOnly ran the v3 migration")
	}

	if err := db.Close(); err != nil {
		t.Fatalf("close read-only handle: %v", err)
	}

	reopened := openRawSQLite(t, path)
	if got := userVersion(t, reopened); got != 2 {
		t.Errorf("user_version after read-only open = %d, want 2 (no upgrade)", got)
	}
	if err := reopened.Close(); err != nil {
		t.Fatalf("close verification handle: %v", err)
	}
}

// TestOpenReadOnly_MissingFile proves a missing file is an os.ErrNotExist
// error and is never created.
func TestOpenReadOnly_MissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")

	_, err := OpenReadOnly(path)
	if err == nil {
		t.Fatal("OpenReadOnly(missing) returned nil error")
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("OpenReadOnly(missing) error = %v, want os.ErrNotExist", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("os.Stat(%q) error = %v, want IsNotExist; call created the file", path, statErr)
	}
}

// TestOpenReadOnly_ImmutableFallback proves a read-only "ro" open failure
// retries once with immutable=1 and succeeds on a migrated v3 file.
func TestOpenReadOnly_ImmutableFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tasks.db")
	writer, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(migrated) error = %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close migrated database: %v", err)
	}

	old := readOnlyOpenHook
	defer func() { readOnlyOpenHook = old }()
	readOnlyOpenHook = func(mode string) error {
		if mode == "ro" {
			return errors.New("attempt to write a readonly database")
		}
		return nil
	}

	db, err := OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly(immutable fallback) error = %v", err)
	}
	defer db.Close()

	if got := db.ReadOnlyMode(); got != "immutable" {
		t.Errorf("db.ReadOnlyMode() = %q, want \"immutable\"", got)
	}
	if !db.ReadOnly() {
		t.Error("db.ReadOnly() = false, want true")
	}
	version, err := db.SchemaVersion()
	if err != nil {
		t.Fatalf("db.SchemaVersion() error = %v", err)
	}
	if version != 3 {
		t.Errorf("db.SchemaVersion() = %d, want 3", version)
	}
}
