package service

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/rwbaskette/taskflow/internal/db"
)

// TestStats_UsageSection checks that the usage section is present at v3, is
// zero-filled when empty, and still reports historical counts when recording
// is disabled.
func TestStats_UsageSection(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	now := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	output, err := Stats(database, now, true)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if output.Usage == nil {
		t.Fatal("expected a usage section at schema version 3")
	}
	if output.Usage.Total != 0 || output.Usage.Failures != 0 {
		t.Errorf("expected zero usage, got %+v", output.Usage)
	}
	if output.Usage.ByCommand == nil || output.Usage.ByDay == nil || output.Usage.ByClient == nil {
		t.Errorf("expected empty non-nil collections, got %+v", output.Usage)
	}

	if err := database.RecordUsage("2026-12-05", "add", true, "", "cli"); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	// Enabled=false still shows the historical row, with enabled=false.
	output, err = Stats(database, now, false)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if output.Usage.Enabled {
		t.Error("expected enabled=false")
	}
	if output.Usage.Total != 1 {
		t.Errorf("expected total 1, got %d", output.Usage.Total)
	}

	data, err := json.Marshal(output)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(data), `"usage":{"enabled":false,"total":1`) {
		t.Errorf("unexpected usage document: %s", data)
	}
}

// TestStats_UsageOmittedOnV2 checks the v2 omission using a raw v2 fixture.
func TestStats_UsageOmittedOnV2(t *testing.T) {
	database := setupV2TestDB(t)
	defer database.Close()

	output, err := Stats(database, time.Now().UTC(), true)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if output.SchemaVersion != 2 {
		t.Fatalf("expected schema version 2, got %d", output.SchemaVersion)
	}
	if output.Usage != nil {
		t.Errorf("expected no usage section on v2, got %+v", output.Usage)
	}
}

// setupV2TestDB builds a raw v2 database (tasks, deleted_tasks, logs) and
// opens it without running the v3 migration.
func setupV2TestDB(t *testing.T) *db.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "v2.db")

	sqlDB, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open v2 fixture: %v", err)
	}
	statements := []string{
		`CREATE TABLE tasks (id TEXT PRIMARY KEY, milestone TEXT, sprint TEXT, title TEXT NOT NULL, description TEXT, status TEXT NOT NULL DEFAULT 'todo', actor TEXT, blocked_by TEXT, created TEXT NOT NULL, last_updated TEXT NOT NULL)`,
		`CREATE TABLE deleted_tasks (id TEXT PRIMARY KEY, milestone TEXT, sprint TEXT, title TEXT NOT NULL, description TEXT, status TEXT NOT NULL DEFAULT 'todo', actor TEXT, blocked_by TEXT, created TEXT NOT NULL, last_updated TEXT NOT NULL, deleted_on TEXT NOT NULL)`,
		`CREATE TABLE logs (id TEXT PRIMARY KEY, created TEXT NOT NULL, actor TEXT NOT NULL, task_id TEXT, category TEXT NOT NULL, content TEXT NOT NULL, metadata TEXT)`,
		`PRAGMA user_version = 2`,
	}
	for _, statement := range statements {
		if _, err := sqlDB.Exec(statement); err != nil {
			_ = sqlDB.Close()
			t.Fatalf("fixture statement failed: %v\n%s", err, statement)
		}
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("close v2 fixture: %v", err)
	}

	database, err := db.OpenReadWriteNoMigrate(path)
	if err != nil {
		t.Fatalf("open v2 fixture without migration: %v", err)
	}
	return database
}
