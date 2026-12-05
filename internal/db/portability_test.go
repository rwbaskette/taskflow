package db

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"
)

// fixedPortabilityTime is a stable clock for deterministic export assertions.
var fixedPortabilityTime = time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)

// insertTaskRow seeds an exact task row, including a non-zero version and block
// reasons, so import/export can be compared byte for byte.
func insertTaskRow(t *testing.T, database *DB, task Task) {
	t.Helper()
	blockReasons, err := json.Marshal(task.BlockReasons)
	if err != nil {
		t.Fatalf("marshal block reasons: %v", err)
	}
	_, err = database.conn.Exec(`
		INSERT INTO tasks (id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, lease_until)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)
	`,
		task.ID, task.Milestone, task.Sprint, task.Title, task.Description,
		task.Status, task.Actor, string(blockReasons),
		task.Created.UTC().Format(time.RFC3339),
		task.LastUpdated.UTC().Format(time.RFC3339),
		task.Version,
	)
	if err != nil {
		t.Fatalf("insert task %q: %v", task.ID, err)
	}
}

// insertDeletedTaskRow seeds an exact deleted-task snapshot.
func insertDeletedTaskRow(t *testing.T, database *DB, deleted DeletedTask) {
	t.Helper()
	blockReasons, err := json.Marshal(deleted.BlockReasons)
	if err != nil {
		t.Fatalf("marshal block reasons: %v", err)
	}
	_, err = database.conn.Exec(`
		INSERT INTO deleted_tasks (id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, deleted_on)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		deleted.ID, deleted.Milestone, deleted.Sprint, deleted.Title, deleted.Description,
		deleted.Status, deleted.Actor, string(blockReasons),
		deleted.Created.UTC().Format(time.RFC3339),
		deleted.LastUpdated.UTC().Format(time.RFC3339),
		deleted.Version,
		deleted.DeletedOn.UTC().Format(time.RFC3339),
	)
	if err != nil {
		t.Fatalf("insert deleted task %q: %v", deleted.ID, err)
	}
}

// seedLogRow appends one exact log row through CreateLog (which keeps a
// supplied ID and created value).
func seedLogRow(t *testing.T, database *DB, entry LogEntry) {
	t.Helper()
	e := entry
	if err := database.CreateLog(&e); err != nil {
		t.Fatalf("CreateLog(%q): %v", entry.ID, err)
	}
}

// taskIDs returns the IDs in slice order.
func taskIDs(tasks []Task) []string {
	ids := make([]string, len(tasks))
	for i, task := range tasks {
		ids[i] = task.ID
	}
	return ids
}

func deletedTaskIDs(tasks []DeletedTask) []string {
	ids := make([]string, len(tasks))
	for i, task := range tasks {
		ids[i] = task.ID
	}
	return ids
}

func logEntryIDs(entries []LogEntry) []string {
	ids := make([]string, len(entries))
	for i, entry := range entries {
		ids[i] = entry.ID
	}
	return ids
}

func TestImportExport_RoundTrip(t *testing.T) {
	source := setupTestDB(t)
	defer teardownTestDB(t, source)

	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	insertTaskRow(t, source, Task{
		ID: "t-1", Milestone: "v1", Sprint: "s1", Title: "First", Description: "one",
		Status: "blocked", Actor: "agent:a", BlockReasons: []string{"waiting"},
		Created: created, LastUpdated: created.Add(time.Hour), Version: 3,
	})
	insertTaskRow(t, source, Task{
		ID: "t-2", Title: "Second", Description: "two", Status: "todo",
		Created: created, LastUpdated: created, Version: 0,
	})
	insertDeletedTaskRow(t, source, DeletedTask{
		Task: Task{
			ID: "d-1", Title: "Deleted", Status: "todo",
			Created: created, LastUpdated: created, Version: 2,
		},
		DeletedOn: created.Add(2 * time.Hour),
	})
	seedLogRow(t, source, LogEntry{
		ID: "log-0000000000000001", Created: created, Actor: "build-agent",
		Category: "note", Content: "first entry",
	})
	seedLogRow(t, source, LogEntry{
		ID: "log-0000000000000002", Created: created.Add(time.Minute), Actor: "build-agent",
		TaskID: "t-1", Category: "error", Content: "second entry", Metadata: `{"exit_code":1}`,
	})

	doc, err := source.ReadExportDocument(fixedPortabilityTime)
	if err != nil {
		t.Fatalf("ReadExportDocument: %v", err)
	}
	if doc.Format != "taskflow-export" || doc.FormatVersion != 1 || doc.SchemaVersion != 3 {
		t.Fatalf("document header = %q/%d/%d", doc.Format, doc.FormatVersion, doc.SchemaVersion)
	}
	if !doc.ExportedAt.Equal(fixedPortabilityTime) {
		t.Errorf("ExportedAt = %v, want %v", doc.ExportedAt, fixedPortabilityTime)
	}
	if len(doc.Tasks) != 2 || len(doc.DeletedTasks) != 1 || len(doc.Logs) != 2 {
		t.Fatalf("counts = %d/%d/%d, want 2/1/2", len(doc.Tasks), len(doc.DeletedTasks), len(doc.Logs))
	}
	for _, task := range doc.Tasks {
		if task.LeaseUntil != nil {
			t.Errorf("exported task %q carries a lease", task.ID)
		}
	}

	target := setupTestDB(t)
	defer teardownTestDB(t, target)

	result, err := target.ImportExportDocument(doc, ImportMerge, ConflictError)
	if err != nil {
		t.Fatalf("ImportExportDocument: %v", err)
	}
	if result.Tasks.Inserted != 2 || result.DeletedTasks.Inserted != 1 || result.Logs.Inserted != 2 {
		t.Fatalf("inserted = %+v/%+v/%+v", result.Tasks, result.DeletedTasks, result.Logs)
	}

	roundTrip, err := target.ReadTask("t-1")
	if err != nil {
		t.Fatalf("ReadTask t-1: %v", err)
	}
	if roundTrip.Version != 3 || roundTrip.Status != "blocked" || roundTrip.Actor != "agent:a" {
		t.Errorf("t-1 = version %d status %q actor %q", roundTrip.Version, roundTrip.Status, roundTrip.Actor)
	}
	if !reflect.DeepEqual(roundTrip.BlockReasons, []string{"waiting"}) {
		t.Errorf("t-1 block reasons = %v", roundTrip.BlockReasons)
	}
	if roundTrip.LeaseUntil != nil {
		t.Errorf("imported task %q has a lease", roundTrip.ID)
	}

	logs, err := target.TailLogs(LogFilter{})
	if err != nil {
		t.Fatalf("TailLogs: %v", err)
	}
	if len(logs) != 2 {
		t.Fatalf("log count = %d, want 2", len(logs))
	}
	byID := map[string]LogEntry{}
	for _, entry := range logs {
		byID[entry.ID] = entry
	}
	second := byID["log-0000000000000002"]
	if second.Metadata != `{"exit_code":1}` || second.TaskID != "t-1" || second.Content != "second entry" {
		t.Errorf("imported log = %+v", second)
	}
}

func TestImportReplace_KeepsLogs(t *testing.T) {
	target := setupTestDB(t)
	defer teardownTestDB(t, target)

	created := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	insertTaskRow(t, target, Task{
		ID: "old-1", Title: "Old", Status: "todo",
		Created: created, LastUpdated: created,
	})
	seedLogRow(t, target, LogEntry{
		ID: "log-existing00000001", Created: created, Actor: "agent:a",
		Category: "note", Content: "pre-existing",
	})

	doc := &ExportDocument{
		Tasks: []Task{{
			ID: "new-1", Title: "New", Status: "todo",
			Created: created, LastUpdated: created, Version: 4,
		}},
		Logs: []LogEntry{{
			ID: "log-document00000001", Created: created, Actor: "agent:b",
			Category: "note", Content: "from document",
		}},
	}

	result, err := target.ImportExportDocument(doc, ImportReplace, ConflictSkip)
	if err != nil {
		t.Fatalf("ImportExportDocument: %v", err)
	}
	if result.Tasks.Inserted != 1 || result.Logs.Inserted != 1 {
		t.Fatalf("result = %+v", result)
	}

	var notFound *TaskNotFoundError
	if _, err := target.ReadTask("old-1"); !errors.As(err, &notFound) {
		t.Errorf("old-1 read error = %v, want TaskNotFoundError", err)
	}
	if _, err := target.ReadTask("new-1"); err != nil {
		t.Errorf("new-1 read error = %v", err)
	}

	logs, err := target.TailLogs(LogFilter{})
	if err != nil {
		t.Fatalf("TailLogs: %v", err)
	}
	ids := logEntryIDs(logs)
	if len(ids) != 2 {
		t.Fatalf("logs = %v, want the pre-existing and the document row", ids)
	}
	found := map[string]bool{}
	for _, id := range ids {
		found[id] = true
	}
	if !found["log-existing00000001"] || !found["log-document00000001"] {
		t.Errorf("logs = %v, want both IDs", ids)
	}
}

func TestImportMerge_OnConflictError(t *testing.T) {
	target := setupTestDB(t)
	defer teardownTestDB(t, target)

	created := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	insertTaskRow(t, target, Task{
		ID: "dup", Title: "Original", Status: "todo",
		Created: created, LastUpdated: created,
	})

	doc := &ExportDocument{
		Tasks: []Task{
			{ID: "dup", Title: "Replacement", Status: "todo", Created: created, LastUpdated: created, Version: 1},
			{ID: "fresh", Title: "Fresh", Status: "todo", Created: created, LastUpdated: created, Version: 0},
		},
	}

	_, err := target.ImportExportDocument(doc, ImportMerge, ConflictError)
	var exists *TaskAlreadyExistsError
	if !errors.As(err, &exists) {
		t.Fatalf("error = %v, want *TaskAlreadyExistsError", err)
	}
	if exists.ID != "dup" {
		t.Errorf("conflict ID = %q, want dup", exists.ID)
	}

	stored, readErr := target.ReadTask("dup")
	if readErr != nil {
		t.Fatalf("ReadTask dup: %v", readErr)
	}
	if stored.Title != "Original" {
		t.Errorf("dup title = %q, want Original", stored.Title)
	}
	var notFound *TaskNotFoundError
	if _, readErr := target.ReadTask("fresh"); !errors.As(readErr, &notFound) {
		t.Errorf("fresh read error = %v, want TaskNotFoundError (rolled back)", readErr)
	}
}

func TestImportMerge_OnConflictSkip(t *testing.T) {
	target := setupTestDB(t)
	defer teardownTestDB(t, target)

	created := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	insertTaskRow(t, target, Task{
		ID: "dup", Title: "Original", Status: "todo",
		Created: created, LastUpdated: created,
	})

	doc := &ExportDocument{
		Tasks: []Task{
			{ID: "dup", Title: "Replacement", Status: "todo", Created: created, LastUpdated: created, Version: 1},
			{ID: "fresh", Title: "Fresh", Status: "todo", Created: created, LastUpdated: created, Version: 0},
		},
	}

	result, err := target.ImportExportDocument(doc, ImportMerge, ConflictSkip)
	if err != nil {
		t.Fatalf("ImportExportDocument: %v", err)
	}
	if result.Tasks.Inserted != 1 || result.Tasks.Skipped != 1 {
		t.Errorf("tasks = %+v, want 1 inserted and 1 skipped", result.Tasks)
	}

	stored, err := target.ReadTask("dup")
	if err != nil {
		t.Fatalf("ReadTask dup: %v", err)
	}
	if stored.Title != "Original" {
		t.Errorf("dup title = %q, want Original (skip leaves the row alone)", stored.Title)
	}
	if _, err := target.ReadTask("fresh"); err != nil {
		t.Errorf("ReadTask fresh: %v", err)
	}
}

func TestImport_RollsBackOnBadRow(t *testing.T) {
	target := setupTestDB(t)
	defer teardownTestDB(t, target)

	created := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	doc := &ExportDocument{
		Tasks: []Task{
			{ID: "ok-1", Title: "Valid", Status: "todo", Created: created, LastUpdated: created},
			{ID: "ok-1", Title: "Duplicate", Status: "todo", Created: created, LastUpdated: created},
		},
	}

	_, err := target.ImportExportDocument(doc, ImportMerge, ConflictError)
	if err == nil {
		t.Fatal("expected the duplicate row to fail the transaction")
	}

	var notFound *TaskNotFoundError
	if _, readErr := target.ReadTask("ok-1"); !errors.As(readErr, &notFound) {
		t.Errorf("ok-1 read error = %v, want TaskNotFoundError after rollback", readErr)
	}
	tasks, listErr := target.ListTasks(TaskFilter{})
	if listErr != nil {
		t.Fatalf("ListTasks: %v", listErr)
	}
	if len(tasks) != 0 {
		t.Errorf("task count = %d, want 0", len(tasks))
	}
}

func TestReadExportDocument_DeterministicOrder(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	created := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	lastUpdated := created.Add(time.Hour)
	for _, id := range []string{"c", "a", "b"} {
		insertTaskRow(t, database, Task{
			ID: id, Title: id, Status: "todo", Created: created, LastUpdated: lastUpdated,
		})
	}
	deletedOn := time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC)
	insertDeletedTaskRow(t, database, DeletedTask{
		Task:      Task{ID: "d-old", Title: "old", Status: "todo", Created: created, LastUpdated: lastUpdated},
		DeletedOn: deletedOn,
	})
	insertDeletedTaskRow(t, database, DeletedTask{
		Task:      Task{ID: "d-new-b", Title: "new-b", Status: "todo", Created: created, LastUpdated: lastUpdated},
		DeletedOn: deletedOn.Add(time.Hour),
	})
	insertDeletedTaskRow(t, database, DeletedTask{
		Task:      Task{ID: "d-new-a", Title: "new-a", Status: "todo", Created: created, LastUpdated: lastUpdated},
		DeletedOn: deletedOn.Add(time.Hour),
	})
	seedLogRow(t, database, LogEntry{ID: "log-z", Created: created.Add(2 * time.Hour), Actor: "a", Category: "note", Content: "z"})
	seedLogRow(t, database, LogEntry{ID: "log-a", Created: created.Add(time.Hour), Actor: "a", Category: "note", Content: "a"})
	seedLogRow(t, database, LogEntry{ID: "log-b", Created: created.Add(time.Hour), Actor: "a", Category: "note", Content: "b"})

	first, err := database.ReadExportDocument(fixedPortabilityTime)
	if err != nil {
		t.Fatalf("ReadExportDocument: %v", err)
	}
	second, err := database.ReadExportDocument(fixedPortabilityTime)
	if err != nil {
		t.Fatalf("ReadExportDocument: %v", err)
	}

	if got := taskIDs(first.Tasks); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("task order = %v, want [a b c]", got)
	}
	if got := deletedTaskIDs(first.DeletedTasks); !reflect.DeepEqual(got, []string{"d-new-a", "d-new-b", "d-old"}) {
		t.Errorf("deleted order = %v, want [d-new-a d-new-b d-old]", got)
	}
	if got := logEntryIDs(first.Logs); !reflect.DeepEqual(got, []string{"log-a", "log-b", "log-z"}) {
		t.Errorf("log order = %v, want [log-a log-b log-z]", got)
	}
	if !reflect.DeepEqual(first, second) {
		t.Error("two reads of the same data are not identical")
	}
}
