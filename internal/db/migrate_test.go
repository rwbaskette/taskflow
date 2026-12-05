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

// columnExists reports whether a table has a column with the given name.
func columnExists(t *testing.T, conn *sql.DB, table, column string) bool {
	t.Helper()
	rows, err := conn.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		t.Fatalf("read PRAGMA table_info(%s): %v", table, err)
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
			t.Fatalf("scan PRAGMA table_info(%s): %v", table, err)
		}
		if name == column {
			return true
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate PRAGMA table_info(%s): %v", table, err)
	}
	return false
}

// insertRawLog inserts a log row with fixed created/actor/category values so
// the AFTER INSERT trigger maintains logs_fts.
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

// The pre-v3 task projections name blocked_by; the post-upgrade projections
// alias block_reasons back to blocked_by so stored values compare directly.
const (
	v1TasksQuery     = `SELECT id, milestone, sprint, title, description, status, actor, blocked_by, created, last_updated FROM tasks ORDER BY id`
	v1DeletedQuery   = `SELECT id, milestone, sprint, title, description, status, actor, blocked_by, created, last_updated, deleted_on FROM deleted_tasks ORDER BY id`
	v3TasksQuery     = `SELECT id, milestone, sprint, title, description, status, actor, block_reasons AS blocked_by, created, last_updated FROM tasks ORDER BY id`
	v3DeletedQuery   = `SELECT id, milestone, sprint, title, description, status, actor, block_reasons AS blocked_by, created, last_updated, deleted_on FROM deleted_tasks ORDER BY id`
	v2SeedTasks      = `INSERT INTO tasks (id, milestone, sprint, title, description, status, actor, blocked_by, created, last_updated) VALUES ('task-1','m1','s1','First task','first description','todo','agent:tester',NULL,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z'), ('task-2','m1','s2','Second task','second description','in_progress','agent:tester','["waiting"]','2026-01-02T00:00:00Z','2026-01-03T00:00:00Z')`
	v2SeedDeleted    = `INSERT INTO deleted_tasks (id, milestone, sprint, title, description, status, actor, blocked_by, created, last_updated, deleted_on) VALUES ('task-3','m2','s3','Deleted task','gone','done','agent:other',NULL,'2026-01-01T00:00:00Z','2026-01-04T00:00:00Z','2026-01-05T00:00:00Z')`
	v2LogContent     = "linker error during build"
	v3WantTasks      = "task-1|m1|s1|First task|first description|todo|agent:tester|<NULL>|2026-01-01T00:00:00Z|2026-01-01T00:00:00Z"
	v3WantTasksTwo   = "task-2|m1|s2|Second task|second description|in_progress|agent:tester|[\"waiting\"]|2026-01-02T00:00:00Z|2026-01-03T00:00:00Z"
	v3WantDeleted    = "task-3|m2|s3|Deleted task|gone|done|agent:other|<NULL>|2026-01-01T00:00:00Z|2026-01-04T00:00:00Z|2026-01-05T00:00:00Z"
	v2FixtureLogID   = "log-0000000000000010"
	v1FixtureFirstID = "log-0000000000000002"
)

// buildV2Fixture writes a v2 database file without NewDB: the v1 baseline, the
// seeded task and deleted-task rows, the v2 log schema with one log row, and
// the version-2 stamp. It returns the pre-upgrade projections captured before
// the file is closed.
func buildV2Fixture(t *testing.T) (path string, wantTasks, wantDeleted []string) {
	t.Helper()
	path = migrateTempDBPath(t)
	raw := openRawSQLite(t, path)

	if _, err := raw.Exec(schemaV1); err != nil {
		t.Fatalf("apply v1 baseline: %v", err)
	}
	if _, err := raw.Exec(v2SeedTasks); err != nil {
		t.Fatalf("insert v2 tasks: %v", err)
	}
	if _, err := raw.Exec(v2SeedDeleted); err != nil {
		t.Fatalf("insert v2 deleted task: %v", err)
	}
	if _, err := raw.Exec(schemaV2); err != nil {
		t.Fatalf("apply v2 schema: %v", err)
	}
	insertRawLog(t, raw, v2FixtureLogID, v2LogContent)
	if _, err := raw.Exec("PRAGMA user_version = 2"); err != nil {
		t.Fatalf("stamp user_version = 2: %v", err)
	}

	if got := userVersion(t, raw); got != 2 {
		t.Fatalf("fixture user_version = %d, want 2 before upgrade", got)
	}
	wantTasks = dumpRows(t, raw, v1TasksQuery)
	wantDeleted = dumpRows(t, raw, v1DeletedQuery)
	if len(wantTasks) != 2 {
		t.Fatalf("fixture tasks rows = %d, want 2", len(wantTasks))
	}
	if len(wantDeleted) != 1 {
		t.Fatalf("fixture deleted_tasks rows = %d, want 1", len(wantDeleted))
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close v2 fixture: %v", err)
	}
	return path, wantTasks, wantDeleted
}

// TestMigrate_FreshDatabase verifies a brand-new file reaches the current
// schema, gets every table, trigger, and v3 column, and that the FTS round
// trip works.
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
	if schemaVersion != 3 {
		t.Fatalf("schemaVersion = %d, want 3", schemaVersion)
	}

	for _, name := range []string{"tasks", "deleted_tasks", "logs", "logs_fts", "usage_events"} {
		if !objectExists(t, database.conn, "table", name) {
			t.Errorf("table %q does not exist after migration", name)
		}
	}
	for _, name := range []string{"logs_ai", "logs_ad", "logs_au"} {
		if !objectExists(t, database.conn, "trigger", name) {
			t.Errorf("trigger %q does not exist after migration", name)
		}
	}
	for _, name := range []string{"idx_tasks_status_version", "idx_tasks_lease_until"} {
		if !objectExists(t, database.conn, "index", name) {
			t.Errorf("index %q does not exist after migration", name)
		}
	}

	for _, column := range []string{"version", "lease_until", "block_reasons"} {
		if !columnExists(t, database.conn, "tasks", column) {
			t.Errorf("tasks.%s does not exist after migration", column)
		}
	}
	if columnExists(t, database.conn, "tasks", "blocked_by") {
		t.Error("tasks.blocked_by still exists after the v3 rename")
	}
	for _, column := range []string{"version", "block_reasons"} {
		if !columnExists(t, database.conn, "deleted_tasks", column) {
			t.Errorf("deleted_tasks.%s does not exist after migration", column)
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
// upgrades it, and confirms the legacy rows are preserved apart from the
// renamed column and the new defaults (version 0, lease_until NULL).
func TestMigrate_LegacyV1FixtureUpgrade(t *testing.T) {
	path := migrateTempDBPath(t)
	raw := openRawSQLite(t, path)

	if _, err := raw.Exec(schemaV1); err != nil {
		t.Fatalf("apply v1 baseline: %v", err)
	}
	if _, err := raw.Exec(v2SeedTasks); err != nil {
		t.Fatalf("insert v1 tasks: %v", err)
	}
	if _, err := raw.Exec(v2SeedDeleted); err != nil {
		t.Fatalf("insert v1 deleted task: %v", err)
	}

	if got := userVersion(t, raw); got != 0 {
		t.Fatalf("fixture user_version = %d, want 0 before upgrade", got)
	}

	wantTasks := dumpRows(t, raw, v1TasksQuery)
	wantDeleted := dumpRows(t, raw, v1DeletedQuery)
	if !slices.Equal(wantTasks, []string{v3WantTasks, v3WantTasksTwo}) {
		t.Fatalf("fixture tasks = %v, want the seeded rows", wantTasks)
	}
	if !slices.Equal(wantDeleted, []string{v3WantDeleted}) {
		t.Fatalf("fixture deleted_tasks = %v, want the seeded row", wantDeleted)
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
	for _, name := range []string{"logs", "logs_fts", "usage_events"} {
		if !objectExists(t, database.conn, "table", name) {
			t.Errorf("table %q missing after upgrade", name)
		}
	}
	if !objectExists(t, database.conn, "trigger", "logs_ai") {
		t.Error("trigger logs_ai missing after upgrade")
	}

	if got := dumpRows(t, database.conn, v3TasksQuery); !slices.Equal(got, wantTasks) {
		t.Errorf("tasks changed during upgrade:\n got %v\nwant %v", got, wantTasks)
	}
	if got := dumpRows(t, database.conn, v3DeletedQuery); !slices.Equal(got, wantDeleted) {
		t.Errorf("deleted_tasks changed during upgrade:\n got %v\nwant %v", got, wantDeleted)
	}
	for _, query := range []string{
		`SELECT COUNT(*) FROM tasks WHERE version <> 0 OR lease_until IS NOT NULL`,
		`SELECT COUNT(*) FROM deleted_tasks WHERE version <> 0`,
	} {
		var bad int
		if err := database.conn.QueryRow(query).Scan(&bad); err != nil {
			t.Fatalf("check new column defaults: %v", err)
		}
		if bad != 0 {
			t.Errorf("%d upgraded rows do not carry version 0 / NULL lease", bad)
		}
	}

	if err := database.Close(); err != nil {
		t.Fatalf("close upgraded db: %v", err)
	}

	// Reopen: the version stays current and the data is unchanged.
	reopened, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(reopen) error = %v", err)
	}
	defer reopened.Close()
	if got := userVersion(t, reopened.conn); got != schemaVersion {
		t.Fatalf("reopened user_version = %d, want %d", got, schemaVersion)
	}
	if got := dumpRows(t, reopened.conn, v3TasksQuery); !slices.Equal(got, wantTasks) {
		t.Errorf("tasks changed after reopen:\n got %v\nwant %v", got, wantTasks)
	}
	if got := dumpRows(t, reopened.conn, v3DeletedQuery); !slices.Equal(got, wantDeleted) {
		t.Errorf("deleted_tasks changed after reopen:\n got %v\nwant %v", got, wantDeleted)
	}
}

// TestMigrate_V2ToV3PreservesRows upgrades a v2 file that holds tasks, a
// deleted task, and a log, and asserts every stored value survives, the new
// columns take their defaults, and logs_fts still matches.
func TestMigrate_V2ToV3PreservesRows(t *testing.T) {
	path, wantTasks, wantDeleted := buildV2Fixture(t)

	database, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(v2 upgrade) error = %v", err)
	}
	defer database.Close()

	if got := userVersion(t, database.conn); got != schemaVersion {
		t.Fatalf("upgraded user_version = %d, want %d", got, schemaVersion)
	}
	if !objectExists(t, database.conn, "table", "usage_events") {
		t.Error("usage_events missing after v2 to v3 upgrade")
	}

	if got := dumpRows(t, database.conn, v3TasksQuery); !slices.Equal(got, wantTasks) {
		t.Errorf("tasks changed during v2 to v3 upgrade:\n got %v\nwant %v", got, wantTasks)
	}
	if got := dumpRows(t, database.conn, v3DeletedQuery); !slices.Equal(got, wantDeleted) {
		t.Errorf("deleted_tasks changed during v2 to v3 upgrade:\n got %v\nwant %v", got, wantDeleted)
	}

	var versionSum int
	if err := database.conn.QueryRow(`SELECT COALESCE(SUM(version), 0) FROM tasks`).Scan(&versionSum); err != nil {
		t.Fatalf("sum task versions: %v", err)
	}
	if versionSum != 0 {
		t.Errorf("task version sum = %d, want 0 on upgraded rows", versionSum)
	}
	var leased int
	if err := database.conn.QueryRow(`SELECT COUNT(*) FROM tasks WHERE lease_until IS NOT NULL`).Scan(&leased); err != nil {
		t.Fatalf("count leased tasks: %v", err)
	}
	if leased != 0 {
		t.Errorf("leased rows = %d, want 0", leased)
	}

	if got := dumpRows(t, database.conn, `SELECT id, actor, category, content FROM logs ORDER BY id`); !slices.Equal(got, []string{v2FixtureLogID + "|agent:tester|note|" + v2LogContent}) {
		t.Errorf("logs changed during upgrade: %v", got)
	}
	if got := matchCount(t, database.conn, "linker"); got != 1 {
		t.Errorf("post-upgrade MATCH 'linker' count = %d, want 1", got)
	}
}

// TestMigrate_V3RenamesBlockReasons seeds the pre-v3 blocked_by value and reads
// it back through the renamed block_reasons column.
func TestMigrate_V3RenamesBlockReasons(t *testing.T) {
	path := migrateTempDBPath(t)
	raw := openRawSQLite(t, path)
	if _, err := raw.Exec(schemaV1); err != nil {
		t.Fatalf("apply v1 baseline: %v", err)
	}
	if _, err := raw.Exec(
		`INSERT INTO tasks (id, title, status, blocked_by, created, last_updated) VALUES ('blocked-1','Waiting task','blocked','["waiting"]','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatalf("seed blocked_by row: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close v1 fixture: %v", err)
	}

	database, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB(upgrade) error = %v", err)
	}
	defer database.Close()

	if columnExists(t, database.conn, "tasks", "blocked_by") {
		t.Error("tasks.blocked_by still exists after the v3 rename")
	}
	var reasons sql.NullString
	if err := database.conn.QueryRow(`SELECT block_reasons FROM tasks WHERE id = 'blocked-1'`).Scan(&reasons); err != nil {
		t.Fatalf("read block_reasons: %v", err)
	}
	if !reasons.Valid || reasons.String != `["waiting"]` {
		t.Errorf("block_reasons = %v, want [\"waiting\"]", reasons)
	}
}

// TestMigrate_ReopenRunsNoDDL proves the steady-state open performs no DDL. A
// dropped trigger would be recreated by a migration replay (every CREATE uses
// IF NOT EXISTS, but the runner keys off user_version). Because the file is
// stamped at version 3, reopening leaves the trigger absent and PRAGMA
// schema_version unchanged.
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

// TestApplyMigrations_RollbackOnFailure confirms a failing v3 migration rolls
// back its own DDL and stamp while the earlier v2 stamp survives.
func TestApplyMigrations_RollbackOnFailure(t *testing.T) {
	path := migrateTempDBPath(t)
	raw := openRawSQLite(t, path)

	broken := migration{
		version: 3,
		name:    "broken",
		sql:     "CREATE TABLE should_rollback (id TEXT);\nTHIS IS NOT VALID SQL;",
	}
	err := applyMigrations(raw, []migration{
		baselineMigration,
		{version: 2, name: "logs", sql: schemaV2},
		broken,
	})
	if err == nil {
		t.Fatal("applyMigrations with broken SQL returned nil error")
	}
	if !strings.Contains(err.Error(), "3") {
		t.Errorf("error %q does not mention migration version 3", err.Error())
	}

	if got := userVersion(t, raw); got != 2 {
		t.Errorf("user_version = %d, want 2 (v2 stamp kept, failed v3 stamp rolled back)", got)
	}
	if objectExists(t, raw, "table", "should_rollback") {
		t.Error("should_rollback exists; failed migration was not rolled back")
	}
	if objectExists(t, raw, "table", "usage_events") {
		t.Error("usage_events exists; failed migration was not rolled back")
	}
	if !objectExists(t, raw, "table", "tasks") || !objectExists(t, raw, "table", "logs") {
		t.Error("earlier migrations did not apply before the failing migration")
	}
}

// TestMigrate_RejectsNewerSchema confirms a newer database is refused without
// any DDL, and that NewDB closes its connection on refusal (checked on Windows
// by removing the file after the refusal).
func TestMigrate_RejectsNewerSchema(t *testing.T) {
	path := migrateTempDBPath(t)
	raw := openRawSQLite(t, path)
	if _, err := raw.Exec("PRAGMA user_version = 4"); err != nil {
		t.Fatalf("stamp user_version = 4: %v", err)
	}
	if err := raw.Close(); err != nil {
		t.Fatalf("close stamped db: %v", err)
	}

	_, err := NewDB(path)
	if err == nil {
		t.Fatal("NewDB on user_version = 4 returned nil error")
	}
	var tooNew *SchemaTooNewError
	if !errors.As(err, &tooNew) {
		t.Fatalf("NewDB error = %v, want *SchemaTooNewError", err)
	}
	if tooNew.Found != 4 {
		t.Errorf("SchemaTooNewError.Found = %d, want 4", tooNew.Found)
	}
	if tooNew.Supported != schemaVersion {
		t.Errorf("SchemaTooNewError.Supported = %d, want %d", tooNew.Supported, schemaVersion)
	}

	check := openRawSQLite(t, path)
	if got := userVersion(t, check); got != 4 {
		t.Errorf("user_version changed to %d, want 4 (no DDL against newer schema)", got)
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

// TestMigrate_RerunV1SQLOnV3IsHarmless confirms the idempotent v1 DDL can be
// replayed against an already-migrated database without changing the version or
// breaking the FTS index.
func TestMigrate_RerunV1SQLOnV3IsHarmless(t *testing.T) {
	path := migrateTempDBPath(t)
	database, err := NewDB(path)
	if err != nil {
		t.Fatalf("NewDB error = %v", err)
	}
	defer database.Close()

	if _, err := database.conn.Exec(schemaV1); err != nil {
		t.Fatalf("replay schemaV1 on v3 database: %v", err)
	}
	if got := userVersion(t, database.conn); got != schemaVersion {
		t.Errorf("user_version = %d after replay, want %d", got, schemaVersion)
	}

	insertRawLog(t, database.conn, "log-0000000000000004", "replayed baseline linker")
	if got := matchCount(t, database.conn, "linker"); got != 1 {
		t.Errorf("MATCH 'linker' count after replay = %d, want 1", got)
	}
}
