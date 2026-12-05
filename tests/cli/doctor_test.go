//go:build integration

package cli_test

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

// doctorRawExec opens path directly with the pure-Go SQLite driver and runs
// each statement. The handle is closed before the test shells out, because
// Windows keeps the file locked otherwise.
func doctorRawExec(t *testing.T, path string, statements ...string) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("sql.Open(%q): %v", path, err)
	}
	conn.SetMaxOpenConns(1)
	if err := conn.Ping(); err != nil {
		conn.Close()
		t.Fatalf("ping raw sqlite %q: %v", path, err)
	}
	for _, stmt := range statements {
		if _, err := conn.Exec(stmt); err != nil {
			conn.Close()
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close raw sqlite %q: %v", path, err)
	}
}

// doctorSchemaSQL reads an embedded schema DDL file from the module tree.
func doctorSchemaSQL(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "internal", "db", "schema", name))
	if err != nil {
		t.Fatalf("read schema %s: %v", name, err)
	}
	return string(data)
}

// doctorOldFixture builds a v1 or v2 database at dir/tasks.db and returns the
// directory. It relies on the real DDL files so the fixture matches the schema.
func doctorOldFixture(t *testing.T, version int) string {
	t.Helper()
	dir := tempWorkdir(t)
	statements := []string{doctorSchemaSQL(t, "v1.sql")}
	if version >= 2 {
		statements = append(statements, doctorSchemaSQL(t, "v2.sql"))
	}
	statements = append(statements, fmt.Sprintf("PRAGMA user_version = %d", version))
	doctorRawExec(t, filepath.Join(dir, "tasks.db"), statements...)
	return dir
}

// doctorFileHash returns the SHA-256 of path and its modification time.
func doctorFileState(t *testing.T, path string) ([32]byte, os.FileInfo) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return sha256.Sum256(data), fi
}

func TestDoctor_HealthyDatabase(t *testing.T) {
	workdir := tempWorkdir(t)
	initProject(t, workdir)
	r := runCLI(t, workdir, "add", `{"id":"doc-1","title":"Doctor task","description":"desc","milestone":"v1"}`)
	if r.exitCode != 0 {
		t.Fatalf("setup: add failed (exit %d): %s", r.exitCode, r.combined)
	}

	r = runCLI(t, workdir, "doctor")
	if r.exitCode != 0 {
		t.Fatalf("doctor exit = %d, want 0; output:\n%s", r.exitCode, r.combined)
	}
	if r.stderr != "" {
		t.Errorf("doctor wrote to stderr: %q", r.stderr)
	}
	for _, fragment := range []string{
		`"status": "ok"`,
		`"name": "anchor"`,
		`"name": "database_open"`,
		`"name": "quick_check"`,
		`"name": "schema_version"`,
		`"name": "logs_fts_integrity"`,
		`"name": "orphan_logs"`,
		`"name": "sizes"`,
		`"name": "writable"`,
		`"read_only_mode"`,
		`"errors": 0`,
		`"warnings": 0`,
	} {
		assertContains(t, r.stdout, fragment, "healthy doctor document")
	}
	assertContains(t, r.stdout, `"user_version": 3`, "healthy doctor document")
	assertContains(t, r.stdout, `"expected_version": 3`, "healthy doctor document")
}

func TestDoctor_CorruptedDatabase(t *testing.T) {
	workdir := tempWorkdir(t)
	initProject(t, workdir)
	dbPath := filepath.Join(workdir, ".taskflow", "tasks.db")

	data := readFileBytes(t, dbPath)
	if len(data) < 12288 {
		t.Fatalf("database is only %d bytes; cannot corrupt a later page", len(data))
	}
	// Keep the SQLite header (page 1, including user_version) intact and
	// scramble bytes on a later page, so OpenReadOnly still succeeds while
	// quick_check sees a broken b-tree.
	end := 4608
	if end > len(data) {
		end = len(data)
	}
	for i := 4096; i < end; i++ {
		data[i] = 0xAA
	}
	if err := os.WriteFile(dbPath, data, 0o644); err != nil {
		t.Fatalf("corrupt database: %v", err)
	}

	r := runCLI(t, workdir, "doctor")
	if r.exitCode != 1 {
		t.Fatalf("doctor exit = %d, want 1; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stdout, `"status": "error"`, "corrupted doctor document")
	assertContains(t, r.stdout, `"name": "quick_check"`, "corrupted doctor document")
	if idx := strings.Index(r.stdout, `"name": "quick_check"`); idx >= 0 {
		tail := r.stdout[idx:]
		if next := strings.Index(tail, `"name"`); next > 0 {
			tail = tail[:next]
		}
		assertContains(t, tail, `"status": "error"`, "corrupted quick_check check")
	}
	assertNotContains(t, r.stderr, `"error_code"`, "corrupted doctor must not emit a JSON error line")
}

func TestDoctor_MissingDatabase(t *testing.T) {
	dir := tempWorkdir(t)

	r := runCLIWithEnv(t, dir, []string{"TASKFLOW_DIR=" + dir}, "doctor")
	if r.exitCode != 2 {
		t.Fatalf("doctor exit = %d, want 2; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stderr, "is missing", "missing-database doctor")
	assertContains(t, r.stderr, "remedy: run `taskflow init`", "missing-database doctor")
	if strings.TrimSpace(r.stdout) != "" {
		t.Errorf("doctor emitted stdout for a missing database: %q", r.stdout)
	}
}

func TestDoctor_NewerSchema(t *testing.T) {
	workdir := tempWorkdir(t)
	initProject(t, workdir)
	doctorRawExec(t, filepath.Join(workdir, ".taskflow", "tasks.db"), "PRAGMA user_version = 4")

	r := runCLI(t, workdir, "doctor")
	if r.exitCode != 2 {
		t.Fatalf("doctor exit = %d, want 2; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stderr, "database schema version 4 is newer than the supported version 3", "newer-schema doctor")
	assertContains(t, r.stderr, "remedy: upgrade the taskflow binary", "newer-schema doctor")
	if strings.TrimSpace(r.stdout) != "" {
		t.Errorf("doctor emitted stdout for a newer schema: %q", r.stdout)
	}
	assertNotContains(t, r.stderr, "{", "newer-schema doctor must be plain text")
}

func TestDoctor_V2WarnsAndKeepsVersion(t *testing.T) {
	dir := doctorOldFixture(t, 2)
	dbPath := filepath.Join(dir, "tasks.db")

	r := runCLIWithEnv(t, dir, []string{"TASKFLOW_DIR=" + dir}, "doctor")
	if r.exitCode != 0 {
		t.Fatalf("doctor exit = %d, want 0; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stdout, `"status": "warning"`, "v2 doctor document")
	assertContains(t, r.stdout, `"user_version": 2`, "v2 doctor document")
	if idx := strings.Index(r.stdout, `"name": "schema_version"`); idx >= 0 {
		tail := r.stdout[idx:]
		if next := strings.Index(tail, `"name"`); next > 0 {
			tail = tail[:next]
		}
		assertContains(t, tail, `"status": "warning"`, "v2 schema_version check")
	}
	// The FTS and orphan checks still run at v2; they are not skipped.
	if idx := strings.Index(r.stdout, `"name": "logs_fts_integrity"`); idx >= 0 {
		tail := r.stdout[idx:]
		if next := strings.Index(tail, `"name"`); next > 0 {
			tail = tail[:next]
		}
		assertContains(t, tail, `"status": "ok"`, "v2 logs_fts_integrity check")
	}
	assertNotContains(t, r.stdout, "skipped: logs_fts does not exist", "v2 doctor document")

	// No migration: the file must still be v2 and have no tasks.version.
	conn, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer conn.Close()
	var version int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != 2 {
		t.Errorf("user_version after doctor = %d, want 2 (doctor migrated the file)", version)
	}
	rows, err := conn.Query("PRAGMA table_info(tasks)")
	if err != nil {
		t.Fatalf("PRAGMA table_info: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			cid, notnull, pk int
			name, ctype      string
			dflt             sql.NullString
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		if name == "version" {
			t.Error("tasks.version exists; doctor ran the v3 migration")
		}
	}
}

func TestDoctor_V1SkipsLogChecks(t *testing.T) {
	dir := doctorOldFixture(t, 1)

	r := runCLIWithEnv(t, dir, []string{"TASKFLOW_DIR=" + dir}, "doctor")
	if r.exitCode != 0 {
		t.Fatalf("doctor exit = %d, want 0; output:\n%s", r.exitCode, r.combined)
	}
	assertContains(t, r.stdout, `"user_version": 1`, "v1 doctor document")
	assertContains(t, r.stdout, "skipped: logs_fts does not exist", "v1 doctor document")
	assertContains(t, r.stdout, `"name": "orphan_logs"`, "v1 doctor document")
	assertNotContains(t, r.stdout, `"name": "logs_fts_integrity", "status": "ok"`, "v1 must skip the FTS check")

	var version int
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer conn.Close()
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != 1 {
		t.Errorf("user_version after doctor = %d, want 1", version)
	}
}

func TestDoctor_DoesNotMutateDatabase(t *testing.T) {
	workdir := tempWorkdir(t)
	initProject(t, workdir)
	r := runCLI(t, workdir, "add", `{"id":"doc-keep","title":"Keep me","description":"desc","milestone":"v1"}`)
	if r.exitCode != 0 {
		t.Fatalf("setup: add failed (exit %d): %s", r.exitCode, r.combined)
	}
	r = runCLI(t, workdir, "log", "add", `{"actor":"tester","content":"mutability probe","task_id":"doc-keep"}`)
	if r.exitCode != 0 {
		t.Fatalf("setup: log add failed (exit %d): %s", r.exitCode, r.combined)
	}

	dbPath := filepath.Join(workdir, ".taskflow", "tasks.db")
	beforeHash, beforeInfo := doctorFileState(t, dbPath)

	r = runCLI(t, workdir, "doctor")
	if r.exitCode != 0 {
		t.Fatalf("doctor exit = %d, want 0; output:\n%s", r.exitCode, r.combined)
	}

	afterHash, afterInfo := doctorFileState(t, dbPath)
	if beforeHash != afterHash {
		t.Error("doctor changed the database file content")
	}
	if !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		t.Errorf("doctor changed the database mtime: before %v, after %v", beforeInfo.ModTime(), afterInfo.ModTime())
	}

	conn, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer conn.Close()
	var version int
	if err := conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != 3 {
		t.Errorf("user_version after doctor = %d, want 3", version)
	}
	var taskRows int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM tasks WHERE id = 'doc-keep'`).Scan(&taskRows); err != nil {
		t.Fatalf("count task rows: %v", err)
	}
	if taskRows != 1 {
		t.Errorf("task row count = %d, want 1", taskRows)
	}
	var logRows int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&logRows); err != nil {
		t.Fatalf("count log rows: %v", err)
	}
	if logRows != 1 {
		t.Errorf("log row count = %d, want 1", logRows)
	}
}
