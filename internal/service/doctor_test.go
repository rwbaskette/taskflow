package service

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
)

// doctorCreateV3 creates a normal (schema v3) database with one task and one
// log row that references it.
func doctorCreateV3(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	writable, err := db.NewDB(path)
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	if err := writable.CreateTask(&db.Task{ID: "1", Title: "Task 1", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := writable.CreateLog(&db.LogEntry{Actor: "tester", Content: "log for task 1", Category: "note", TaskID: "1"}); err != nil {
		t.Fatalf("CreateLog: %v", err)
	}
	if err := writable.Close(); err != nil {
		t.Fatalf("close writable handle: %v", err)
	}
	return path
}

// doctorRawExec opens path directly and runs each statement. The caller must
// not hold another handle on Windows.
func doctorRawExec(t *testing.T, path string, statements ...string) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	conn.SetMaxOpenConns(1)
	if err := conn.Ping(); err != nil {
		conn.Close()
		t.Fatalf("ping raw sqlite: %v", err)
	}
	for _, stmt := range statements {
		if _, err := conn.Exec(stmt); err != nil {
			conn.Close()
			t.Fatalf("exec %q: %v", stmt, err)
		}
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close raw handle: %v", err)
	}
}

// doctorSchemaFixture builds a database file at the given schema version from
// the real embedded DDL files, so the fixture cannot drift from the schema.
func doctorSchemaFixture(t *testing.T, version int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")

	readSchema := func(name string) string {
		data, err := os.ReadFile(filepath.Join("..", "db", "schema", name))
		if err != nil {
			t.Fatalf("read schema %s: %v", name, err)
		}
		return string(data)
	}

	statements := []string{readSchema("v1.sql")}
	if version >= 2 {
		statements = append(statements, readSchema("v2.sql"))
	}
	statements = append(statements, fmt.Sprintf("PRAGMA user_version = %d", version))
	doctorRawExec(t, path, statements...)
	return path
}

// doctorReadOnly opens path read-only for one Doctor call.
func doctorReadOnly(t *testing.T, path string) *db.DB {
	t.Helper()
	handle, err := db.OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	t.Cleanup(func() { _ = handle.Close() })
	return handle
}

// doctorInfo builds the AnchorInfo the cmd layer would pass in.
func doctorInfo(path string) *AnchorInfo {
	return &AnchorInfo{
		Kind:       "dir",
		AnchorPath: filepath.Dir(path),
		DBPath:     path,
		Chain:      []string{filepath.Dir(path)},
	}
}

// doctorRun opens a read-only handle, runs Doctor, and closes the handle.
func doctorRun(t *testing.T, path string) *DoctorOutput {
	t.Helper()
	handle := doctorReadOnly(t, path)
	out, err := Doctor(handle, doctorInfo(path), time.Now())
	if err != nil {
		t.Fatalf("Doctor: %v", err)
	}
	return out
}

// doctorCheck returns the named check, failing when it is absent.
func doctorCheck(t *testing.T, out *DoctorOutput, name string) DoctorCheck {
	t.Helper()
	for _, check := range out.Checks {
		if check.Name == name {
			return check
		}
	}
	t.Fatalf("check %q not found in %+v", name, out.Checks)
	return DoctorCheck{}
}

func TestDoctor_HealthyDocument(t *testing.T) {
	path := doctorCreateV3(t)
	out := doctorRun(t, path)

	if out.Status != "ok" {
		t.Errorf("Status = %q, want ok; checks: %+v", out.Status, out.Checks)
	}
	if out.Errors != 0 || out.Warnings != 0 {
		t.Errorf("errors=%d warnings=%d, want 0 and 0; checks: %+v", out.Errors, out.Warnings, out.Checks)
	}

	wantNames := []string{
		"anchor", "database_open", "quick_check", "schema_version",
		"logs_fts_integrity", "orphan_logs", "sizes", "writable",
	}
	if len(out.Checks) != len(wantNames) {
		t.Fatalf("len(Checks) = %d, want %d", len(out.Checks), len(wantNames))
	}
	for i, name := range wantNames {
		if out.Checks[i].Name != name {
			t.Errorf("Checks[%d].Name = %q, want %q", i, out.Checks[i].Name, name)
		}
		if out.Checks[i].Status != "ok" {
			t.Errorf("Checks[%d] (%s).Status = %q, want ok; detail: %s", i, name, out.Checks[i].Status, out.Checks[i].Detail)
		}
	}

	if out.Database.UserVersion != 3 || out.Database.ExpectedVersion != 3 {
		t.Errorf("database versions = %d/%d, want 3/3", out.Database.UserVersion, out.Database.ExpectedVersion)
	}
	if out.Database.Path != path {
		t.Errorf("Database.Path = %q, want %q", out.Database.Path, path)
	}
	if out.Database.ReadOnlyMode == "" {
		t.Error("Database.ReadOnlyMode is empty")
	}
	if out.Database.SizeBytes <= 0 {
		t.Errorf("Database.SizeBytes = %d, want > 0", out.Database.SizeBytes)
	}

	anchor := doctorCheck(t, out, "anchor")
	if !strings.Contains(anchor.Detail, "directory anchor at "+filepath.Join(filepath.Dir(path), ".taskflow")) {
		t.Errorf("anchor detail = %q, want the .taskflow anchor path", anchor.Detail)
	}
	open := doctorCheck(t, out, "database_open")
	if !strings.Contains(open.Detail, out.Database.ReadOnlyMode) {
		t.Errorf("database_open detail = %q, want the read-only mode %q", open.Detail, out.Database.ReadOnlyMode)
	}
}

func TestDoctor_DocumentShapeJSON(t *testing.T) {
	path := doctorCreateV3(t)
	out := doctorRun(t, path)

	data, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	doc := string(data)

	// Top-level field order is part of the document contract.
	order := []string{`"status"`, `"database"`, `"checks"`, `"errors"`, `"warnings"`}
	last := -1
	for _, key := range order {
		idx := strings.Index(doc, key)
		if idx < 0 {
			t.Fatalf("marshaled document missing %s: %s", key, doc)
		}
		if idx < last {
			t.Errorf("key %s appears before an earlier key: %s", key, doc)
		}
		last = idx
	}

	for _, key := range []string{"read_only_mode", "size_bytes", "wal_size_bytes", "user_version", "expected_version"} {
		if !strings.Contains(doc, `"`+key+`"`) {
			t.Errorf("marshaled document missing snake_case key %q: %s", key, doc)
		}
	}
	for _, forbidden := range []string{"ReadOnlyMode", "SizeBytes", "UserVersion", "Warnings"} {
		if strings.Contains(doc, forbidden) {
			t.Errorf("marshaled document contains PascalCase key %q: %s", forbidden, doc)
		}
	}
}

func TestDoctor_OrphanWarning(t *testing.T) {
	path := doctorCreateV3(t)
	// A second log row whose task never existed makes exactly one orphan.
	writable, err := db.NewDB(path)
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	if err := writable.CreateLog(&db.LogEntry{Actor: "tester", Content: "ghost reference", Category: "note", TaskID: "ghost"}); err != nil {
		writable.Close()
		t.Fatalf("CreateLog: %v", err)
	}
	if err := writable.Close(); err != nil {
		t.Fatalf("close writable handle: %v", err)
	}

	out := doctorRun(t, path)
	if out.Status != "warning" {
		t.Errorf("Status = %q, want warning", out.Status)
	}
	if out.Errors != 0 || out.Warnings != 1 {
		t.Errorf("errors=%d warnings=%d, want 0 and 1; checks: %+v", out.Errors, out.Warnings, out.Checks)
	}
	orphan := doctorCheck(t, out, "orphan_logs")
	if orphan.Status != "warning" {
		t.Errorf("orphan_logs status = %q, want warning", orphan.Status)
	}
	if !strings.Contains(orphan.Detail, "1 log entries reference missing tasks") {
		t.Errorf("orphan_logs detail = %q, want the SPEC 8.15 sentence", orphan.Detail)
	}
}

func TestDoctor_ErrorClassification(t *testing.T) {
	path := doctorCreateV3(t)
	// Corrupt the FTS index: the integrity check must report an error, which
	// makes the top-level status "error".
	doctorRawExec(t, path, "DELETE FROM logs_fts_data")

	out := doctorRun(t, path)
	if out.Status != "error" {
		t.Errorf("Status = %q, want error", out.Status)
	}
	if out.Errors < 1 {
		t.Errorf("Errors = %d, want at least 1; checks: %+v", out.Errors, out.Checks)
	}
	fts := doctorCheck(t, out, "logs_fts_integrity")
	if fts.Status != "error" {
		t.Errorf("logs_fts_integrity status = %q, want error", fts.Status)
	}
}

func TestDoctor_V2WarnsButRunsFTSAndOrphans(t *testing.T) {
	path := doctorSchemaFixture(t, 2)

	out := doctorRun(t, path)
	if out.Database.UserVersion != 2 {
		t.Errorf("UserVersion = %d, want 2", out.Database.UserVersion)
	}
	if out.Status != "warning" {
		t.Errorf("Status = %q, want warning", out.Status)
	}
	if out.Errors != 0 {
		t.Errorf("Errors = %d, want 0", out.Errors)
	}
	schema := doctorCheck(t, out, "schema_version")
	if schema.Status != "warning" {
		t.Errorf("schema_version status = %q, want warning", schema.Status)
	}
	if fts := doctorCheck(t, out, "logs_fts_integrity"); fts.Status != "ok" {
		t.Errorf("logs_fts_integrity = %+v, want ok (the check must run at v2)", fts)
	}
	if orphan := doctorCheck(t, out, "orphan_logs"); orphan.Status != "ok" {
		t.Errorf("orphan_logs = %+v, want ok (the check must run at v2)", orphan)
	}

	// Doctor must not upgrade the file it reports on.
	var version int
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer conn.Close()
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

func TestDoctor_V1SkipsFTSAndOrphans(t *testing.T) {
	path := doctorSchemaFixture(t, 1)

	out := doctorRun(t, path)
	if out.Database.UserVersion != 1 {
		t.Errorf("UserVersion = %d, want 1", out.Database.UserVersion)
	}
	if out.Status != "warning" {
		t.Errorf("Status = %q, want warning", out.Status)
	}
	if out.Errors != 0 {
		t.Errorf("Errors = %d, want 0", out.Errors)
	}
	if out.Warnings != 3 {
		t.Errorf("Warnings = %d, want 3 (schema plus both skips); checks: %+v", out.Warnings, out.Checks)
	}
	fts := doctorCheck(t, out, "logs_fts_integrity")
	if fts.Status != "warning" || fts.Detail != "skipped: logs_fts does not exist" {
		t.Errorf("logs_fts_integrity = %+v, want warning with the v1 skip detail", fts)
	}
	orphan := doctorCheck(t, out, "orphan_logs")
	if orphan.Status != "warning" || !strings.HasPrefix(orphan.Detail, "skipped:") {
		t.Errorf("orphan_logs = %+v, want warning with a skip detail", orphan)
	}

	// The v1 file must stay v1 and gain no log tables.
	var version int
	conn, err := sql.Open("sqlite", "file:"+path)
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
	var logsObjects int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name IN ('logs', 'logs_fts')`).Scan(&logsObjects); err != nil {
		t.Fatalf("inspect sqlite_master: %v", err)
	}
	if logsObjects != 0 {
		t.Errorf("log tables exist after doctor on a v1 file (%d objects)", logsObjects)
	}
}
