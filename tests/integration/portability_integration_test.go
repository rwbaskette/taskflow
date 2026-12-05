package integration

import (
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
)

// TestExportImportIntegration exports a populated database, then replace-imports
// the same document. The task tables are rebuilt from the document; log rows
// are never deleted, so the pre-existing log is reported as skipped.
func TestExportImportIntegration(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	created := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	for _, id := range []string{"task-a", "task-b"} {
		if err := cfg.DB.CreateTask(&db.Task{
			ID: id, Title: id, Description: "detail", Status: "todo",
			Created: created, LastUpdated: created,
		}); err != nil {
			t.Fatalf("CreateTask %s: %v", id, err)
		}
	}
	if err := cfg.DB.CreateLog(&db.LogEntry{
		ID: "log-integration00001", Created: created, Actor: "agent:a",
		Category: "note", Content: "integration entry",
	}); err != nil {
		t.Fatalf("CreateLog: %v", err)
	}

	document, err := cfg.DB.ReadExportDocument(time.Now().UTC())
	if err != nil {
		t.Fatalf("ReadExportDocument: %v", err)
	}
	if len(document.Tasks) != 2 || len(document.Logs) != 1 {
		t.Fatalf("export counts = %d tasks, %d logs", len(document.Tasks), len(document.Logs))
	}

	result, err := cfg.DB.ImportExportDocument(document, db.ImportReplace, db.ConflictError)
	if err != nil {
		t.Fatalf("ImportExportDocument: %v", err)
	}
	if result.Tasks.Inserted != 2 {
		t.Errorf("tasks inserted = %d, want 2", result.Tasks.Inserted)
	}
	if result.DeletedTasks.Inserted != 0 {
		t.Errorf("deleted tasks inserted = %d, want 0", result.DeletedTasks.Inserted)
	}
	if result.Logs.Inserted != 0 || result.Logs.Skipped != 1 {
		t.Errorf("logs inserted/skipped = %d/%d, want 0/1", result.Logs.Inserted, result.Logs.Skipped)
	}

	tasks, err := cfg.DB.ListTasks(db.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks: %v", err)
	}
	if len(tasks) != 2 {
		t.Errorf("task count = %d, want 2", len(tasks))
	}

	logs, err := cfg.DB.TailLogs(db.LogFilter{})
	if err != nil {
		t.Fatalf("TailLogs: %v", err)
	}
	if len(logs) != 1 {
		t.Errorf("log count = %d, want 1", len(logs))
	}
}
