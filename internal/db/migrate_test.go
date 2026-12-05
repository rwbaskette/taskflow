package db

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// migrateTempDBPath returns a fresh tasks.db path under the test's TempDir.
// Every test works in its own TempDir; nothing here touches the real
// .taskflow/tasks.db.
func migrateTempDBPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "tasks.db")
}

// openRawSQLite opens a database/sql handle directly, bypassing NewDB. The
// "sqlite" driver is registered by package db's blank import. A single
// connection keeps PRAGMA and DDL ordering deterministic.
func openRawSQLite(t *testing.T, path string) *sql.DB {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("sql.Open(%q): %v", path, err)
	}
	conn.SetMaxOpenConns(1)
	conn.SetMaxIdleConns(1)
	if err := conn.Ping(); err != nil {
		conn.Close()
		t.Fatalf("ping raw sqlite %q: %v", path, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// userVersion reads PRAGMA user_version.
func userVersion(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var v int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatalf("read PRAGMA user_version: %v", err)
	}
	return v
}

// objectExists reports whether sqlite_master holds an object of the given kind
// ("table", "trigger", ...) and name.
func objectExists(t *testing.T, conn *sql.DB, kind, name string) bool {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?`, kind, name).Scan(&n); err != nil {
		t.Fatalf("inspect sqlite_master for %s %q: %v", kind, name, err)
	}
	return n > 0
}

// insertRawLog inserts a log row with fixed created/actor/category values so
// the AFTER INSERT trigger maintains logs_fts. CreateLog belongs to Milestone 2
// and does not exist yet; this raw INSERT exercises the same trigger path the
// M1 migration must set up.
func insertRawLog(t *testing.T, conn *sql.DB, id, content string) {
	t.Helper()
	_, err := conn.Exec(
		`INSERT INTO logs (id, created, actor, category, content) VALUES (?, ?, ?, ?, ?)`,
		id, "2026-01-01T00:00:00Z", "agent:tester", "note", content,
	)
	if err != nil {
		t.Fatalf("insert raw log %q: %v", id, err)
	}
}

// dumpRows runs query and returns each row as all columns joined with "|",
// with SQL NULL rendered as "<NULL>", so rows can be compared byte-for-byte.
func dumpRows(t *testing.T, conn *sql.DB, query string) []string {
	t.Helper()
	rows, err := conn.Query(query)
	if err != nil {
		t.Fatalf("dump query failed: %v", err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("dump columns: %v", err)
	}
	var out []string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("dump scan: %v", err)
		}
		parts := make([]string, len(cols))
		for i, v := range vals {
			if v.Valid {
				parts[i] = v.String
			} else {
				parts[i] = "<NULL>"
			}
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("dump rows: %v", err)
	}
	return out
}

// matchCount returns COUNT(*) over logs_fts for the given MATCH term.
func matchCount(t *testing.T, conn *sql.DB, term string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM logs_fts WHERE logs_fts MATCH ?`, term).Scan(&n); err != nil {
		t.Fatalf("MATCH %q: %v", term, err)
	}
	return n
}

// TestMigrate_FreshDatabase verifies a brand-new file reaches the current
// schema, gets every table and trigger, and that the FTS round trip works.
func TestMigrate_FreshDatabase(t *testing.T) {
	path := migrateTempDBPath(t)
	database, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(fresh) error = %v", err)
	}
	defer database.Close()

	if got := userVersion(t, database.conn); got != schemaVersion {
		t.Fatalf("user_version = %d, want %d", got, schemaVersion)
	}

	for _, name := range []string{"tasks", "deleted_tasks", "logs", "logs_fts"} {
		if !objectExists(t, database.conn, "table", name) {
			t.Errorf("table %q does not exist after migration", name)
		}
	}
	for _, name := range []string{"logs_ai", "logs_ad", "logs_au"} {
		if !objectExists(t, database.conn, "trigger", name) {
			t.Errorf("trigger %q does not exist after migration", name)
		}
	}

	insertRawLog(t, database.conn, "log-0000000000000001", "linker error during build")
	if got := matchCount(t, database.conn, "linker"); got != 1 {
		t.Errorf("logs_fts MATCH 'linker' count = %d, want 1", got)
	}

	if _, err := database.conn.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('integrity-check')`); err != nil {
		t.Errorf("integrity-check failed: %v", err)
	}
}

// TestMigrate_LegacyV1FixtureUpgrade builds a real v1 database without NewDB,
// upgrades it, and confirms the legacy rows are byte-identical while the log
// tables and triggers appear.
func TestMigrate_LegacyV1FixtureUpgrade(t *testing.T) {
	path := migrateTempDBPath(t)
	raw := openRawSQLite(t, path)

	if _, err := raw.Exec(schemaV1); err != nil {
		t.Fatalf("apply v1 baseline: %v", err)
	}
	if _, err := raw.Exec(
		`INSERT INTO tasks (id, milestone, sprint, title, description, status, actor, blocked_by, created, last_updated) VALUES
		 ('task-1','m1','s1','First task','first description','todo','agent:tester',NULL,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'),
		 ('task-2','m1','s2','Second task','second description','in_progress','agent:tester','task-1','2026-01-02T00:00:00Z','2026-01-03T00:00:00Z')`,
	); err != nil {
		t.Fatalf("insert v1 tasks: %v", err)
	}
	if _, err := raw.Exec(
		`INSERT INTO deleted_tasks (id, milestone, sprint, title, description, status, actor, blocked_by, created, last_updated, deleted_on) VALUES
		 ('task-3','m1','s1','Deleted task','gone','done','agent:tester',NULL,'2026-01-01T00:00:00Z','2026-01-04T00:00:00Z','2026-01-04T00:00:00Z')`,
	); err != nil {
		t.Fatalf("insert v1 deleted task: %v", err)
	}

	if got := userVersion(t, raw); got != 0 {
		t.Fatalf("fixture user_version = %d, want 0 before upgrade", got)
	}

	const tasksQuery = `SELECT id, milestone, sprint, title, description, status, actor, blocked_by, created, last_updated FROM tasks ORDER BY id`
	const deletedQuery = `SELECT id, milestone, sprint, title, description, status, actor, blocked_by, created, last_updated, deleted_on FROM deleted_tasks ORDER BY id`
	wantTasks := dumpRows(t, raw, tasksQuery)
	wantDeleted := dumpRows(t, raw, deletedQuery)
	if len(wantTasks) != 2 {
		t.Fatalf("fixture tasks rows = %d, want 2", len(wantTasks))
	}
	if len(wantDeleted) != 1 {
		t.Fatalf("fixture deleted_tasks rows = %d, want 1", len(wantDeleted))
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close v1 fixture: %v", err)
	}

	database, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(upgrade) error = %v", err)
	}
	if got := userVersion(t, database.conn); got != schemaVersion {
		t.Fatalf("upgraded user_version = %d, want %d", got, schemaVersion)
	}
	for _, name := range []string{"logs", "logs_fts"} {
		if !objectExists(t, database.conn, "table", name) {
			t.Errorf("table %q missing after upgrade", name)
		}
	}
	if !objectExists(t, database.conn, "trigger", "logs_ai") {
		t.Error("trigger logs_ai missing after upgrade")
	}

	if got := dumpRows(t, database.conn, tasksQuery); !slices.Equal(got, wantTasks) {
		t.Errorf("tasks changed during upgrade:\n got %v\nwant %v", got, wantTasks)
	}
	if got := dumpRows(t, database.conn, deletedQuery); !slices.Equal(got, wantDeleted) {
		t.Errorf("deleted_tasks changed during upgrade:\n got %v\nwant %v", got, wantDeleted)
	}

	insertRawLog(t, database.conn, "log-0000000000000002", "upgrade linker note")
	if got := matchCount(t, database.conn, "linker"); got != 1 {
		t.Errorf("post-upgrade MATCH 'linker' count = %d, want 1", got)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close upgraded db: %v", err)
	}

	// Reopen: version stays 2 and the data is unchanged.
	reopened, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(reopen) error = %v", err)
	}
	defer reopened.Close()
	if got := userVersion(t, reopened.conn); got != schemaVersion {
		t.Fatalf("reopened user_version = %d, want %d", got, schemaVersion)
	}
	if got := dumpRows(t, reopened.conn, tasksQuery); !slices.Equal(got, wantTasks) {
		t.Errorf("tasks changed after reopen:\n got %v\nwant %v", got, wantTasks)
	}
	if got := dumpRows(t, reopened.conn, deletedQuery); !slices.Equal(got, wantDeleted) {
		t.Errorf("deleted_tasks changed after reopen:\n got %v\nwant %v", got, wantDeleted)
	}
}

// TestMigrate_ReopenRunsNoDDL proves the steady-state open performs no DDL.
// A dropped trigger would be recreated by a migration replay (every CREATE
// uses IF NOT EXISTS, but the runner keys off user_version). Because the file
// is stamped at version 2, reopening leaves the trigger absent and
// PRAGMA schema_version unchanged.
func TestMigrate_ReopenRunsNoDDL(t *testing.T) {
	path := migrateTempDBPath(t)
	database, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(initial) error = %v", err)
	}
	insertRawLog(t, database.conn, "log-0000000000000003", "no ddl on reopen")

	// Drop a trigger out of band. If NewDB replayed DDL on reopen, the
	// IF NOT EXISTS trigger statement would recreate it.
	if _, err := database.conn.Exec(`DROP TRIGGER logs_ai`); err != nil {
		t.Fatalf("drop trigger logs_ai: %v", err)
	}
	var schemaVersionBefore int
	if err := database.conn.QueryRow("PRAGMA schema_version").Scan(&schemaVersionBefore); err != nil {
		t.Fatalf("read PRAGMA schema_version: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close initial db: %v", err)
	}

	reopened, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(reopen) error = %v", err)
	}
	defer reopened.Close()

	if got := userVersion(t, reopened.conn); got != schemaVersion {
		t.Fatalf("reopened user_version = %d, want %d", got, schemaVersion)
	}
	var logCount int
	if err := reopened.conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE id = ?`, "log-0000000000000003").Scan(&logCount); err != nil {
		t.Fatalf("count seeded log: %v", err)
	}
	if logCount != 1 {
		t.Errorf("seeded log row count = %d, want 1", logCount)
	}
	if objectExists(t, reopened.conn, "trigger", "logs_ai") {
		t.Error("logs_ai was recreated on reopen; NewDB replayed DDL")
	}
	var schemaVersionAfter int
	if err := reopened.conn.QueryRow("PRAGMA schema_version").Scan(&schemaVersionAfter); err != nil {
		t.Fatalf("read PRAGMA schema_version after reopen: %v", err)
	}
	if schemaVersionAfter != schemaVersionBefore {
		t.Errorf("PRAGMA schema_version changed on reopen: before %d, after %d", schemaVersionBefore, schemaVersionAfter)
	}
}

// TestApplyMigrations_RollbackOnFailure confirms a failing migration rolls back
// its own DDL and stamp while the earlier baseline stamp survives.
func TestApplyMigrations_RollbackOnFailure(t *testing.T) {
	path := migrateTempDBPath(t)
	raw := openRawSQLite(t, path)

	broken := migration{
		version: 2,
		name:    "broken",
		sql:     "CREATE TABLE should_rollback (id TEXT);\nTHIS IS NOT VALID SQL;",
	}
	err := applyMigrations(raw, []migration{baselineMigration, broken})
	if err == nil {
		t.Fatal("applyMigrations with broken SQL returned nil error")
	}
	if !strings.Contains(err.Error(), "2") {
		t.Errorf("error %q does not mention migration version 2", err.Error())
	}

	if got := userVersion(t, raw); got != 1 {
		t.Errorf("user_version = %d, want 1 (baseline stamp kept, failed stamp rolled back)", got)
	}
	if objectExists(t, raw, "table", "should_rollback") {
		t.Error("should_rollback exists; failed migration was not rolled back")
	}
	if !objectExists(t, raw, "table", "tasks") {
		t.Error("tasks missing; baseline did not apply before the failing migration")
	}
}

// TestMigrate_RejectsNewerSchema confirms a newer database is refused without
// any DDL, and that NewDB closes its connection on refusal (checked on Windows
// by removing the file after the refusal).
func TestMigrate_RejectsNewerSchema(t *testing.T) {
	path := migrateTempDBPath(t)
	raw := openRawSQLite(t, path)
	if _, err := raw.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatalf("stamp user_version = 99: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close stamped db: %v", err)
	}

	_, err := NewDB(path)
	if err == nil {
		t.Fatal("NewDB on user_version = 99 returned nil error")
	}
	var tooNew *SchemaTooNewError
	if !errors.As(err, &tooNew) {
		t.Fatalf("NewDB error = %v, want *SchemaTooNewError", err)
	}
	if tooNew.Found != 99 {
		t.Errorf("SchemaTooNewError.Found = %d, want 99", tooNew.Found)
	}
	if tooNew.Supported != schemaVersion {
		t.Errorf("SchemaTooNewError.Supported = %d, want %d", tooNew.Supported, schemaVersion)
	}

	check := openRawSQLite(t, path)
	if got := userVersion(t, check); got != 99 {
		t.Errorf("user_version changed to %d, want 99 (no DDL against newer schema)", got)
	}
	if objectExists(t, check, "table", "logs") {
		t.Error("logs table was created against a newer schema")
	}
	if err := check.Close(); err != nil {
		t.Fatalf("close verification connection: %v", err)
	}

	// A successful remove proves NewDB closed its connection on refusal. This
	// is the Windows file-lock check.
	if err := os.Remove(path); err != nil {
		t.Fatalf("os.Remove(%q) after refusal = %v; NewDB did not close its connection", path, err)
	}
}

// TestMigrationError_MapsFTS5Unavailable checks the FTS5 error mapping and that
// ordinary SQL errors are not misclassified.
func TestMigrationError_MapsFTS5Unavailable(t *testing.T) {
	m := migration{version: 2, name: "logs"}
	original := errors.New("SQL logic error: no such module: fts5 (1)")
	err := migrationError(m, original)

	if !errors.Is(err, ErrFTS5Unavailable) {
		t.Errorf("migrationError(FTS5) does not satisfy errors.Is(ErrFTS5Unavailable): %v", err)
	}
	if !errors.Is(err, original) {
		t.Errorf("migrationError(FTS5) does not wrap the original error: %v", err)
	}
	msg := err.Error()
	for _, want := range []string{"modernc.org/sqlite", "v1.50.1", "2"} {
		if !strings.Contains(msg, want) {
			t.Errorf("migrationError(FTS5) message %q missing %q", msg, want)
		}
	}

	generic := migrationError(m, errors.New("near \"BOGUS\": syntax error"))
	if errors.Is(generic, ErrFTS5Unavailable) {
		t.Errorf("generic syntax error wrongly mapped to ErrFTS5Unavailable: %v", generic)
	}
}

// TestMigrate_RerunV1SQLOnV2IsHarmless confirms the idempotent v1 DDL can be
// replayed against an already-migrated database without changing the version or
// breaking the FTS index.
func TestMigrate_RerunV1SQLOnV2IsHarmless(t *testing.T) {
	path := migrateTempDBPath(t)
	database, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB error = %v", err)
	}
	defer database.Close()

	if _, err := database.conn.Exec(schemaV1); err != nil {
		t.Fatalf("replay schemaV1 on v2 database: %v", err)
	}
	if got := userVersion(t, database.conn); got != schemaVersion {
		t.Errorf("user_version = %d after replay, want %d", got, schemaVersion)
	}

	insertRawLog(t, database.conn, "log-0000000000000004", "replayed baseline linker")
	if got := matchCount(t, database.conn, "linker"); got != 1 {
		t.Errorf("MATCH 'linker' count after replay = %d, want 1", got)
	}
}
