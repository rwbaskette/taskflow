package db

import (
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
)

// The schema is embedded as one file per forward-only migration. NewDB is the
// only DDL entry point: no cmd/ code and no other package executes schema DDL.
// Migrations are forward-only; a database stamped with a newer version than
// schemaVersion is refused, never downgraded or touched.
//
// Each migration runs inside a single transaction together with its
// PRAGMA user_version stamp, so a crash mid-migration rolls back both the DDL
// and the stamp. A database is either fully at version N or fully at N-1.

//go:embed schema/v1.sql
var schemaV1 string

//go:embed schema/v2.sql
var schemaV2 string

//go:embed schema/v3.sql
var schemaV3 string

// schemaVersion is the schema version this binary creates and supports.
const schemaVersion = 3

// sqliteDriverDescription names the SQLite driver and version used in the
// FTS5-unavailable error message. Keep in sync with go.mod.
const sqliteDriverDescription = "modernc.org/sqlite v1.50.1"

// migration is one forward-only schema step. version is the value stamped into
// PRAGMA user_version after sql applies successfully.
type migration struct {
	version int
	name    string
	sql     string
}

// baselineMigration stamps the pre-migration schema (tasks, deleted_tasks, and
// their indexes) as version 1. Its SQL is idempotent, so it repairs a partially
// created legacy file and is a no-op on a normal v1 database.
var baselineMigration = migration{version: 1, name: "baseline", sql: schemaV1}

// migrations lists every forward-only migration in ascending version order.
// Append a new entry for a future schema change; the runner and the legacy
// version-0 special case stay unchanged.
var migrations = []migration{
	baselineMigration,
	{version: 2, name: "logs", sql: schemaV2},
	{version: 3, name: "concurrency", sql: schemaV3},
}

// applyMigrations brings conn up to schemaVersion using forward-only
// migrations. It reads PRAGMA user_version, refuses a database that is newer
// than schemaVersion, applies the idempotent v1 baseline once for version 0,
// then applies every migration whose version is greater than the current one.
// Each applied migration and its version stamp commit atomically.
func applyMigrations(conn *sql.DB, migs []migration) error {
	var current int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&current); err != nil {
		return fmt.Errorf("failed to read schema version: %w", err)
	}

	if current > schemaVersion {
		return &SchemaTooNewError{Found: current, Supported: schemaVersion}
	}

	// Version 0 is a brand-new empty file or a database created before the
	// versioning scheme. Applying the idempotent baseline repairs a partial
	// legacy file and stamps it at version 1.
	if current == 0 {
		if _, err := conn.Exec(baselineMigration.sql); err != nil {
			return fmt.Errorf("failed to apply schema migration %d (%s): %w", baselineMigration.version, baselineMigration.name, err)
		}
		if _, err := conn.Exec(fmt.Sprintf("PRAGMA user_version = %d", baselineMigration.version)); err != nil {
			return fmt.Errorf("failed to stamp schema migration %d (%s): %w", baselineMigration.version, baselineMigration.name, err)
		}
		current = baselineMigration.version
	}

	for _, m := range migs {
		if m.version > current {
			if err := applyMigration(conn, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// applyMigration runs one migration and stamps its version inside the same
// transaction, so the DDL and the stamp commit or roll back together.
func applyMigration(conn *sql.DB, m migration) error {
	tx, err := conn.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin schema migration %d (%s): %w", m.version, m.name, err)
	}
	if _, err := tx.Exec(m.sql); err != nil {
		_ = tx.Rollback()
		return migrationError(m, err)
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", m.version)); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("failed to stamp schema migration %d (%s): %w", m.version, m.name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit schema migration %d (%s): %w", m.version, m.name, err)
	}
	return nil
}

// migrationError wraps a migration failure. When the failure is a missing FTS5
// module, it names the driver and version and wraps ErrFTS5Unavailable so
// errors.Is(err, ErrFTS5Unavailable) is true.
func migrationError(m migration, err error) error {
	if isFTS5ModuleMissing(err) {
		return fmt.Errorf("failed to apply schema migration %d (%s): %s does not provide FTS5: %w: %w",
			m.version, m.name, sqliteDriverDescription, ErrFTS5Unavailable, err)
	}
	return fmt.Errorf("failed to apply schema migration %d (%s): %w", m.version, m.name, err)
}

// isFTS5ModuleMissing reports whether err is SQLite's missing-FTS5-module
// error. It is nil-safe and case-insensitive.
func isFTS5ModuleMissing(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "no such module: fts5")
}
