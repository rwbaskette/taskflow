package db

import (
	"strings"
	"testing"
)

// doctorTestDB opens a fresh writable database in its own TempDir and registers
// a close for test cleanup.
func doctorTestDB(t *testing.T) *DB {
	t.Helper()
	database, err := NewDB(t.TempDir() + "/tasks.db")
	if err != nil {
		t.Fatalf("NewDB: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// doctorTestTask creates one todo task with the given ID.
func doctorTestTask(t *testing.T, database *DB, id string) {
	t.Helper()
	if err := database.CreateTask(&Task{ID: id, Title: "Task " + id, Status: "todo"}); err != nil {
		t.Fatalf("CreateTask(%q): %v", id, err)
	}
}

// doctorTestLog appends one log row with the given task ID reference.
func doctorTestLog(t *testing.T, database *DB, taskID string) {
	t.Helper()
	if err := database.CreateLog(&LogEntry{
		Actor:    "tester",
		Content:  "content for " + taskID,
		Category: "note",
		TaskID:   taskID,
	}); err != nil {
		t.Fatalf("CreateLog(task_id=%q): %v", taskID, err)
	}
}

func TestQuickCheck_OK(t *testing.T) {
	database := doctorTestDB(t)

	if err := database.QuickCheck(); err != nil {
		t.Errorf("QuickCheck() on a healthy database = %v, want nil", err)
	}
}

func TestLogsFTSIntegrityCheck_OK(t *testing.T) {
	database := doctorTestDB(t)
	doctorTestTask(t, database, "1")
	doctorTestLog(t, database, "1")

	if err := database.LogsFTSIntegrityCheck(); err != nil {
		t.Errorf("LogsFTSIntegrityCheck() on a healthy index = %v, want nil", err)
	}
}

func TestLogsFTSIntegrityCheck_DetectsCorruption(t *testing.T) {
	database := doctorTestDB(t)
	doctorTestLog(t, database, "")

	// Delete the FTS index's internal data blobs directly. That is genuine
	// index corruption: the structure no longer parses, which integrity-check
	// reports.
	if _, err := database.conn.Exec("DELETE FROM logs_fts_data"); err != nil {
		t.Fatalf("corrupt logs_fts_data: %v", err)
	}

	err := database.LogsFTSIntegrityCheck()
	if err == nil {
		t.Fatal("LogsFTSIntegrityCheck() after emptying the index = nil, want an error")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "integrity") && !strings.Contains(strings.ToLower(err.Error()), "malformed") {
		t.Errorf("LogsFTSIntegrityCheck() error = %q, want an integrity/malformed diagnostic", err)
	}
}

func TestCountOrphanLogs_OK(t *testing.T) {
	database := doctorTestDB(t)
	doctorTestTask(t, database, "1")
	doctorTestLog(t, database, "1")

	got, err := database.CountOrphanLogs()
	if err != nil {
		t.Fatalf("CountOrphanLogs() error = %v", err)
	}
	if got != 0 {
		t.Errorf("CountOrphanLogs() = %d, want 0 for a log that references a live task", got)
	}
}

func TestCountOrphanLogs_MissingAndDeletedTasks(t *testing.T) {
	database := doctorTestDB(t)
	doctorTestTask(t, database, "1")
	doctorTestLog(t, database, "1")     // live task: not an orphan
	doctorTestLog(t, database, "ghost") // never existed: orphan
	doctorTestLog(t, database, "")      // empty task_id: not an orphan

	got, err := database.CountOrphanLogs()
	if err != nil {
		t.Fatalf("CountOrphanLogs() error = %v", err)
	}
	if got != 1 {
		t.Fatalf("CountOrphanLogs() = %d, want 1 (the ghost reference)", got)
	}

	// Soft delete moves the row to deleted_tasks, so the task's log reference
	// is no longer backed by the live tasks table.
	if _, err := database.SoftDeleteTask("1"); err != nil {
		t.Fatalf("SoftDeleteTask(1): %v", err)
	}
	got, err = database.CountOrphanLogs()
	if err != nil {
		t.Fatalf("CountOrphanLogs() after delete error = %v", err)
	}
	if got != 2 {
		t.Errorf("CountOrphanLogs() after delete = %d, want 2 (ghost plus the deleted task)", got)
	}
}

func TestDoctorPageStats_OK(t *testing.T) {
	database := doctorTestDB(t)

	pageCount, freePages, err := database.DoctorPageStats()
	if err != nil {
		t.Fatalf("DoctorPageStats() error = %v", err)
	}
	if pageCount <= 0 {
		t.Errorf("DoctorPageStats() pageCount = %d, want > 0", pageCount)
	}
	if freePages < 0 {
		t.Errorf("DoctorPageStats() freePages = %d, want >= 0", freePages)
	}
}

func TestExpectedSchemaVersion(t *testing.T) {
	if ExpectedSchemaVersion != 3 {
		t.Errorf("ExpectedSchemaVersion = %d, want 3", ExpectedSchemaVersion)
	}
}
