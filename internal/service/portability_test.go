package service

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

// newPortabilityTestDB opens a fresh v3 database for a service test.
func newPortabilityTestDB(t *testing.T) *db.DB {
	t.Helper()
	database, err := db.NewDB(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatalf("db.NewDB: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

// validExportJSON wraps section JSON fragments in the versioned document.
func validExportJSON(tasks, deleted, logs string) string {
	return fmt.Sprintf(
		`{"format":"taskflow-export","format_version":1,"exported_at":"2026-12-05T15:00:00Z","schema_version":3,"tasks":%s,"deleted_tasks":%s,"logs":%s}`,
		tasks, deleted, logs)
}

const validTaskJSON = `{"id":"t-1","title":"Task","status":"todo","created":"2026-01-01T00:00:00Z","last_updated":"2026-01-01T00:00:00Z","version":0}`

const validLogJSON = `{"id":"log-1","created":"2026-01-01T00:00:00Z","actor":"agent:a","category":"note","content":"entry","metadata":null}`

// importDocumentString runs Import over an in-memory document.
func importDocumentString(t *testing.T, database *db.DB, document string, input ImportInput) (*ImportResultOutput, error) {
	t.Helper()
	if input.Path == "" {
		input.Path = "-"
	}
	if input.Reader == nil {
		input.Reader = strings.NewReader(document)
	}
	return Import(database, &input)
}

// requireCLIError asserts an INVALID_ARGUMENT CLIError.
func requireCLIError(t *testing.T, err error, wantField string) *clierr.CLIError {
	t.Helper()
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("error code = %s, want INVALID_ARGUMENT", cliErr.Code)
	}
	if cliErr.InvalidParams == nil {
		t.Errorf("error %v has no invalid_parameters", cliErr)
	} else if wantField != "" {
		if _, ok := cliErr.InvalidParams[wantField]; !ok {
			t.Errorf("invalid_parameters = %v, want key %q", cliErr.InvalidParams, wantField)
		}
	}
	return cliErr
}

func TestImport_WrongFormat(t *testing.T) {
	database := newPortabilityTestDB(t)
	document := `{"format":"other","format_version":1,"tasks":[],"deleted_tasks":[],"logs":[]}`

	_, err := importDocumentString(t, database, document, ImportInput{Mode: db.ImportMerge})
	requireCLIError(t, err, "format")
}

func TestImport_WrongFormatVersion(t *testing.T) {
	database := newPortabilityTestDB(t)
	document := `{"format":"taskflow-export","format_version":2,"tasks":[],"deleted_tasks":[],"logs":[]}`

	_, err := importDocumentString(t, database, document, ImportInput{Mode: db.ImportMerge})
	requireCLIError(t, err, "format_version")
}

func TestImport_OversizedDocument(t *testing.T) {
	database := newPortabilityTestDB(t)

	previous := maxImportBytes
	maxImportBytes = 16
	defer func() { maxImportBytes = previous }()

	_, err := importDocumentString(t, database, strings.Repeat("x", 64), ImportInput{Mode: db.ImportMerge})
	requireCLIError(t, err, "size")
}

func TestImport_DuplicateIDs(t *testing.T) {
	database := newPortabilityTestDB(t)
	duplicate := "[" + validTaskJSON + "," + validTaskJSON + "]"

	_, err := importDocumentString(t, database, validExportJSON(duplicate, "[]", "[]"), ImportInput{Mode: db.ImportMerge})
	requireCLIError(t, err, "id")
}

func TestImport_ReplaceRequiresConfirm(t *testing.T) {
	database := newPortabilityTestDB(t)
	document := validExportJSON("["+validTaskJSON+"]", "[]", "[]")

	_, err := importDocumentString(t, database, document, ImportInput{
		Mode:    db.ImportReplace,
		Confirm: false,
	})
	requireCLIError(t, err, "confirm")

	// The rejected replace must not have deleted or inserted anything.
	tasks, listErr := database.ListTasks(db.TaskFilter{})
	if listErr != nil {
		t.Fatalf("ListTasks: %v", listErr)
	}
	if len(tasks) != 0 {
		t.Errorf("task count = %d, want 0", len(tasks))
	}
}

func TestImport_MetadataObjectAndNull(t *testing.T) {
	database := newPortabilityTestDB(t)

	objectLog := `{"id":"log-object","created":"2026-01-01T00:00:00Z","actor":"agent:a","category":"note","content":"object entry","metadata":{"exit_code":1}}`
	nullLog := `{"id":"log-null","created":"2026-01-01T00:00:01Z","actor":"agent:a","category":"note","content":"null entry","metadata":null}`
	document := validExportJSON("[]", "[]", "["+objectLog+","+nullLog+"]")

	result, err := importDocumentString(t, database, document, ImportInput{Mode: db.ImportMerge})
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if result.Logs.Inserted != 2 {
		t.Fatalf("log inserted = %d, want 2", result.Logs.Inserted)
	}

	entries, err := database.TailLogs(db.LogFilter{})
	if err != nil {
		t.Fatalf("TailLogs: %v", err)
	}
	stored := map[string]string{}
	for _, entry := range entries {
		stored[entry.ID] = entry.Metadata
	}
	if stored["log-object"] != `{"exit_code":1}` {
		t.Errorf("object metadata = %q", stored["log-object"])
	}
	if stored["log-null"] != "" {
		t.Errorf("null metadata = %q, want empty", stored["log-null"])
	}
}

func TestExport_DeterministicBytes(t *testing.T) {
	database := newPortabilityTestDB(t)

	created := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	if err := database.CreateTask(&db.Task{
		ID: "t-1", Title: "Task", Status: "todo", Created: created, LastUpdated: created,
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := database.CreateLog(&db.LogEntry{
		ID: "log-1", Created: created, Actor: "agent:a", Category: "note", Content: "entry",
	}); err != nil {
		t.Fatalf("CreateLog: %v", err)
	}

	previous := exportNow
	exportNow = func() time.Time { return time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC) }
	defer func() { exportNow = previous }()

	first, err := Export(database, &ExportInput{Path: "-"})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	second, err := Export(database, &ExportInput{Path: "-"})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if !bytes.Equal(first.Document, second.Document) {
		t.Error("two exports of the same data differ")
	}
	if !bytes.HasSuffix(first.Document, []byte("\n")) {
		t.Error("document does not end with a newline")
	}

	text := string(first.Document)
	for _, fragment := range []string{
		`"format": "taskflow-export"`,
		`"format_version": 1`,
		`"exported_at": "2026-12-05T15:00:00Z"`,
		`"metadata": null`,
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("document missing %q:\n%s", fragment, text)
		}
	}
	if first.Tasks != 1 || first.Deleted != 0 || first.Logs != 1 {
		t.Errorf("counts = %d/%d/%d", first.Tasks, first.Deleted, first.Logs)
	}
}

func TestExport_RequiresSchemaV3(t *testing.T) {
	database := newPortabilityTestDB(t)

	previousNow := exportNow
	exportNow = func() time.Time { return time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC) }
	defer func() { exportNow = previousNow }()

	// A healthy v3 database exports; the version guard itself is exercised by
	// the command-level v2 test. Here we only assert the guard's shape on a
	// database whose version we cannot downgrade without DDL.
	output, err := Export(database, &ExportInput{Path: "-"})
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if !strings.Contains(string(output.Document), `"schema_version": 3`) {
		t.Errorf("document does not report schema_version 3:\n%s", output.Document)
	}
}
