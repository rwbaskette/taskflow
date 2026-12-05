package service

import (
	"errors"
	"testing"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

// TestRestoreTask_Success restores a soft-deleted task and checks that the
// restored row is live again with status 'todo' and a bumped version.
func TestRestoreTask_Success(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{
		ID:          "svc-restore-1",
		Title:       "Restore",
		Status:      "todo",
		Description: "d",
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.SoftDeleteTask("svc-restore-1"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}

	restored, err := RestoreTask(database, &RestoreTaskInput{ID: "svc-restore-1"})
	if err != nil {
		t.Fatalf("RestoreTask: %v", err)
	}
	if restored.ID != "svc-restore-1" {
		t.Errorf("ID = %q, want %q", restored.ID, "svc-restore-1")
	}
	if restored.Status != "todo" {
		t.Errorf("Status = %q, want %q", restored.Status, "todo")
	}
	if restored.Version != 1 {
		t.Errorf("Version = %d, want 1", restored.Version)
	}

	stored, err := database.ReadTask("svc-restore-1")
	if err != nil {
		t.Fatalf("ReadTask after restore: %v", err)
	}
	if stored.ID != "svc-restore-1" {
		t.Errorf("stored ID = %q, want %q", stored.ID, "svc-restore-1")
	}
}

// TestRestoreTask_ConflictMapping pins the RESOURCE_CONFLICT id_in_use mapping
// when a live row already uses the soft-deleted task's ID.
func TestRestoreTask_ConflictMapping(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "svc-conflict-1", Title: "Conflict", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.SoftDeleteTask("svc-conflict-1"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}
	if err := database.CreateTask(&db.Task{ID: "svc-conflict-1", Title: "Conflict Again", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask (recreate): %v", err)
	}

	_, err := RestoreTask(database, &RestoreTaskInput{ID: "svc-conflict-1"})
	if err == nil {
		t.Fatal("RestoreTask: expected conflict error, got nil")
	}
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("RestoreTask error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrResourceConflict {
		t.Errorf("Code = %v, want %v", cliErr.Code, clierr.ErrResourceConflict)
	}
	wantMsg := "Task svc-conflict-1 already exists in tasks; delete it before restoring."
	if cliErr.Message != wantMsg {
		t.Errorf("Message = %q, want %q", cliErr.Message, wantMsg)
	}
	if cliErr.Conflict["reason"] != "id_in_use" {
		t.Errorf("conflict reason = %v, want %q", cliErr.Conflict["reason"], "id_in_use")
	}
	if cliErr.Conflict["id"] != "svc-conflict-1" {
		t.Errorf("conflict id = %v, want %q", cliErr.Conflict["id"], "svc-conflict-1")
	}
}

// TestRestoreTask_MissingID covers the missing-input and missing-snapshot
// paths: an empty ID is MISSING_ARGUMENT and an unknown ID is
// RESOURCE_NOT_FOUND.
func TestRestoreTask_MissingID(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if _, err := RestoreTask(database, nil); err == nil {
		t.Fatal("RestoreTask(nil): expected error, got nil")
	} else {
		var cliErr *clierr.CLIError
		if !errors.As(err, &cliErr) || cliErr.Code != clierr.ErrMissingArgument {
			t.Errorf("RestoreTask(nil) = %v, want MISSING_ARGUMENT", err)
		}
	}

	for _, id := range []string{"", "   "} {
		_, err := RestoreTask(database, &RestoreTaskInput{ID: id})
		var cliErr *clierr.CLIError
		if !errors.As(err, &cliErr) {
			t.Fatalf("RestoreTask(%q) = %v, want *clierr.CLIError", id, err)
		}
		if cliErr.Code != clierr.ErrMissingArgument {
			t.Errorf("RestoreTask(%q) code = %v, want %v", id, cliErr.Code, clierr.ErrMissingArgument)
		}
	}

	_, err := RestoreTask(database, &RestoreTaskInput{ID: "svc-ghost"})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("RestoreTask(unknown) = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrResourceNotFound {
		t.Errorf("RestoreTask(unknown) code = %v, want %v", cliErr.Code, clierr.ErrResourceNotFound)
	}
}

// TestListTasks_DeletedBranch covers the deleted branch envelope, the
// unaffected live branch, and pagination metadata.
func TestListTasks_DeletedBranch(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	for _, id := range []string{"svc-l1", "svc-l2", "svc-l3"} {
		if err := database.CreateTask(&db.Task{ID: id, Title: id, Status: "todo"}); err != nil {
			t.Fatalf("CreateTask %s: %v", id, err)
		}
	}
	for _, id := range []string{"svc-l1", "svc-l3"} {
		if _, err := database.SoftDeleteTask(id); err != nil {
			t.Fatalf("SoftDeleteTask %s: %v", id, err)
		}
	}

	deleted, err := ListTasks(database, &ListTasksInput{Deleted: true, Limit: DefaultListLimit})
	if err != nil {
		t.Fatalf("ListTasks(deleted): %v", err)
	}
	if !deleted.Deleted {
		t.Error("Deleted = false, want true")
	}
	if deleted.Total != 2 {
		t.Errorf("Total = %d, want 2", deleted.Total)
	}
	if len(deleted.Tasks) != 2 {
		t.Errorf("len(Tasks) = %d, want 2", len(deleted.Tasks))
	}
	for _, item := range deleted.Tasks {
		if item.DeletedOn == "" {
			t.Errorf("task %s DeletedOn is empty, want set", item.ID)
		}
	}
	if deleted.Limit != 20 {
		t.Errorf("Limit = %d, want 20", deleted.Limit)
	}
	if deleted.Offset != 0 {
		t.Errorf("Offset = %d, want 0", deleted.Offset)
	}
	if deleted.HasMore {
		t.Error("HasMore = true, want false")
	}

	live, err := ListTasks(database, &ListTasksInput{Limit: DefaultListLimit})
	if err != nil {
		t.Fatalf("ListTasks(live): %v", err)
	}
	if live.Deleted {
		t.Error("live Deleted = true, want false")
	}
	if live.Total != 1 {
		t.Errorf("live Total = %d, want 1", live.Total)
	}
	if len(live.Tasks) != 1 {
		t.Fatalf("live len(Tasks) = %d, want 1", len(live.Tasks))
	}
	if live.Tasks[0].ID != "svc-l2" {
		t.Errorf("live Tasks[0].ID = %q, want %q", live.Tasks[0].ID, "svc-l2")
	}
	if live.Tasks[0].DeletedOn != "" {
		t.Errorf("live Tasks[0].DeletedOn = %q, want empty", live.Tasks[0].DeletedOn)
	}

	paged, err := ListTasks(database, &ListTasksInput{Deleted: true, Limit: 1})
	if err != nil {
		t.Fatalf("ListTasks(deleted, limit 1): %v", err)
	}
	if len(paged.Tasks) != 1 {
		t.Errorf("paged len(Tasks) = %d, want 1", len(paged.Tasks))
	}
	if paged.Total != 2 {
		t.Errorf("paged Total = %d, want 2", paged.Total)
	}
	if !paged.HasMore {
		t.Error("paged HasMore = false, want true")
	}
}

// TestListTasks_DeletedByID covers the single-ID deleted lookup and its
// RESOURCE_NOT_FOUND path.
func TestListTasks_DeletedByID(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "svc-l1", Title: "svc-l1", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.SoftDeleteTask("svc-l1"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}

	result, err := ListTasks(database, &ListTasksInput{Deleted: true, ID: "svc-l1"})
	if err != nil {
		t.Fatalf("ListTasks(deleted, id): %v", err)
	}
	if result.Total != 1 {
		t.Errorf("Total = %d, want 1", result.Total)
	}
	if len(result.Tasks) != 1 {
		t.Fatalf("len(Tasks) = %d, want 1", len(result.Tasks))
	}
	if result.Tasks[0].ID != "svc-l1" {
		t.Errorf("Tasks[0].ID = %q, want %q", result.Tasks[0].ID, "svc-l1")
	}
	if !result.Deleted {
		t.Error("Deleted = false, want true")
	}
	if result.Tasks[0].DeletedOn == "" {
		t.Error("DeletedOn is empty, want set")
	}
	if result.Limit != 1 {
		t.Errorf("Limit = %d, want 1", result.Limit)
	}
	if result.HasMore {
		t.Error("HasMore = true, want false")
	}

	_, err = ListTasks(database, &ListTasksInput{Deleted: true, ID: "svc-missing"})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("ListTasks(missing) = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrResourceNotFound {
		t.Errorf("ListTasks(missing) code = %v, want %v", cliErr.Code, clierr.ErrResourceNotFound)
	}
}

// TestListTasks_LiveBranchSoftDeletedID pins that the live single-ID lookup
// reads tasks only, so a soft-deleted ID is RESOURCE_NOT_FOUND, not
// UNEXPECTED_ERROR.
func TestListTasks_LiveBranchSoftDeletedID(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "svc-l1", Title: "svc-l1", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.SoftDeleteTask("svc-l1"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}

	_, err := ListTasks(database, &ListTasksInput{ID: "svc-l1"})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("ListTasks(soft-deleted id) = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrResourceNotFound {
		t.Errorf("Code = %v, want %v", cliErr.Code, clierr.ErrResourceNotFound)
	}
	if cliErr.Code == clierr.ErrUnexpected {
		t.Error("Code = UNEXPECTED_ERROR, want RESOURCE_NOT_FOUND")
	}
}

// TestListTasks_RejectsInvalidFilters covers the validation paths for sort,
// status, and negative pagination values.
func TestListTasks_RejectsInvalidFilters(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	_, err := ListTasks(database, &ListTasksInput{SortBy: "bogus"})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("ListTasks(sort_by bogus) = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("sort_by bogus code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}

	_, err = ListTasks(database, &ListTasksInput{Statuses: []string{"nope"}})
	cliErr = nil
	if !errors.As(err, &cliErr) {
		t.Fatalf("ListTasks(status nope) = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("status nope code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}

	_, err = ListTasks(database, &ListTasksInput{Limit: -1})
	if err == nil {
		t.Fatal("ListTasks(limit -1): expected error, got nil")
	}
	var limitErr *clierr.CLIError
	if !errors.As(err, &limitErr) {
		t.Fatalf("limit -1 error = %v, want *clierr.CLIError", err)
	}
	if limitErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("limit -1 code = %v, want %v", limitErr.Code, clierr.ErrInvalidArgument)
	}
	if limitErr.InvalidParams["limit"] != -1 {
		t.Errorf("limit -1 invalid_parameters = %v, want -1", limitErr.InvalidParams["limit"])
	}

	_, err = ListTasks(database, &ListTasksInput{Offset: -1, Limit: DefaultListLimit})
	if err == nil {
		t.Fatal("ListTasks(offset -1): expected error, got nil")
	}
	var offsetErr *clierr.CLIError
	if !errors.As(err, &offsetErr) {
		t.Fatalf("offset -1 error = %v, want *clierr.CLIError", err)
	}
	if offsetErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("offset -1 code = %v, want %v", offsetErr.Code, clierr.ErrInvalidArgument)
	}
	if offsetErr.InvalidParams["offset"] != -1 {
		t.Errorf("offset -1 invalid_parameters = %v, want -1", offsetErr.InvalidParams["offset"])
	}
}
