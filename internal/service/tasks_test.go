package service

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

func setupTestDB(t *testing.T) *db.DB {
	tmpDir := t.TempDir()
	testDBPath := filepath.Join(tmpDir, "test_service_task.db")
	// Set project root for schema lookup
	os.Setenv("PROJECT_ROOT", tmpDir)
	testDB, err := db.NewDB(testDBPath)
	if err != nil {
		t.Fatalf("failed to create test db: %v", err)
	}
	return testDB
}

func teardownTestDB(t *testing.T, testDB *db.DB) {
	if testDB != nil {
		testDB.Close()
	}
}

// TestBlockTask_BusinessLogic tests BlockTask with various scenarios
func TestBlockTask_BusinessLogic(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	addInput := &db.Task{
		ID:          "task-to-block",
		Title:       "Task to Block",
		Milestone:   "milestone-1",
		Description: "Original description",
		Status:      "todo",
		Actor:       "testuser",
	}
	if err := database.CreateTask(addInput); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	result, err := BlockTask(database, &BlockTaskInput{ID: "task-to-block", Reason: "Test reason"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Status != "blocked" {
		t.Errorf("expected status 'blocked', got %s", result.Status)
	}
	if result.Description != "Original description" {
		t.Errorf("expected description unchanged, got %q", result.Description)
	}
	if len(result.BlockReasons) != 1 || result.BlockReasons[0] != "Test reason" {
		t.Errorf("expected block_reasons [Test reason], got %v", result.BlockReasons)
	}

	// Reason is required.
	_, err = BlockTask(database, &BlockTaskInput{ID: "task-to-block", Reason: "  "})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("empty reason error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrMissingArgument {
		t.Errorf("empty reason code = %v, want %v", cliErr.Code, clierr.ErrMissingArgument)
	}
	if len(cliErr.MissingParams) != 1 || cliErr.MissingParams[0] != "reason" {
		t.Errorf("empty reason missing_parameters = %v, want [reason]", cliErr.MissingParams)
	}

	// ID is required.
	_, err = BlockTask(database, &BlockTaskInput{ID: "", Reason: "reason"})
	cliErr = nil
	if !errors.As(err, &cliErr) {
		t.Fatalf("empty id error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrMissingArgument {
		t.Errorf("empty id code = %v, want %v", cliErr.Code, clierr.ErrMissingArgument)
	}

	// A missing task maps to RESOURCE_NOT_FOUND.
	_, err = BlockTask(database, &BlockTaskInput{ID: "nonexistent", Reason: "reason"})
	cliErr = nil
	if !errors.As(err, &cliErr) {
		t.Fatalf("missing task error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrResourceNotFound {
		t.Errorf("missing task code = %v, want %v", cliErr.Code, clierr.ErrResourceNotFound)
	}
}

// TestBlockTask_LeavesDescriptionUnchanged pins that block never writes the
// description; the reason lives only in block_reasons.
func TestBlockTask_LeavesDescriptionUnchanged(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	originalDescription := "This is the original description.\nSecond line stays too."
	addInput := &db.Task{
		ID:          "task-with-desc",
		Title:       "Task With Description",
		Milestone:   "milestone-1",
		Description: originalDescription,
		Status:      "todo",
		Actor:       "testuser",
	}
	if err := database.CreateTask(addInput); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	result, err := BlockTask(database, &BlockTaskInput{ID: "task-with-desc", Reason: "Waiting for API"})
	if err != nil {
		t.Fatalf("failed to block task: %v", err)
	}

	if result.Description != originalDescription {
		t.Errorf("description changed: got %q, want %q", result.Description, originalDescription)
	}
	stored, err := database.ReadTask("task-with-desc")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.Description != originalDescription {
		t.Errorf("stored description changed: got %q, want %q", stored.Description, originalDescription)
	}
	if len(stored.BlockReasons) != 1 || stored.BlockReasons[0] != "Waiting for API" {
		t.Errorf("stored block_reasons = %v, want [Waiting for API]", stored.BlockReasons)
	}
}

// TestBlockTask_ReasonLengthCap accepts exactly MaxBlockReasonBytes and rejects
// one byte more with INVALID_ARGUMENT carrying the raw value.
func TestBlockTask_ReasonLengthCap(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "reason-cap", Title: "Reason Cap", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	atCap := strings.Repeat("a", MaxBlockReasonBytes)
	if _, err := BlockTask(database, &BlockTaskInput{ID: "reason-cap", Reason: atCap}); err != nil {
		t.Fatalf("reason at cap: unexpected error: %v", err)
	}
	// Unblock so the task accepts a second block attempt.
	if _, err := database.UnblockTask("reason-cap", "", nil); err != nil {
		t.Fatalf("unblock: %v", err)
	}

	overCap := strings.Repeat("b", MaxBlockReasonBytes+1)
	_, err := BlockTask(database, &BlockTaskInput{ID: "reason-cap", Reason: overCap})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("over-cap error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("over-cap code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}
	if cliErr.InvalidParams["reason"] != overCap {
		t.Errorf("over-cap invalid_parameters reason = %v, want the raw value", cliErr.InvalidParams["reason"])
	}
}

// TestEscapeBlockReason covers the list filter escaping rules.
func TestEscapeBlockReason(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "plain", raw: "waiting on API", want: "waiting on API"},
		{name: "trimmed", raw: "  waiting  ", want: "waiting"},
		{name: "percent", raw: "100% done", want: `100\% done`},
		{name: "underscore", raw: "waiting_on", want: `waiting\_on`},
		{name: "backslash", raw: `a\b`, want: `a\\b`},
		{name: "empty", raw: "   ", wantErr: true},
		{name: "over cap", raw: strings.Repeat("x", MaxBlockReasonBytes+1), wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EscapeBlockReason(tt.raw)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				var cliErr *clierr.CLIError
				if !errors.As(err, &cliErr) || cliErr.Code != clierr.ErrInvalidArgument {
					t.Fatalf("error = %v, want INVALID_ARGUMENT", err)
				}
				if cliErr.InvalidParams["block_reason"] != tt.raw {
					t.Errorf("invalid_parameters block_reason = %v, want %q", cliErr.InvalidParams["block_reason"], tt.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Errorf("EscapeBlockReason(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

// TestBlockReasonFilter verifies that an escaped block_reason filter matches a
// substring and treats '%' and '_' literally.
func TestBlockReasonFilter(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	seed := []struct {
		id     string
		reason string
	}{
		{"pct", "100% done"},
		{"pct-lookalike", "100x done"},
		{"underscore", "waiting_on API"},
		{"underscore-lookalike", "waitingXon API"},
	}
	for _, s := range seed {
		if err := database.CreateTask(&db.Task{ID: s.id, Title: s.id, Status: "todo"}); err != nil {
			t.Fatalf("CreateTask %s: %v", s.id, err)
		}
		if _, err := database.BlockTask(s.id, s.reason, nil); err != nil {
			t.Fatalf("BlockTask %s: %v", s.id, err)
		}
	}

	tests := []struct {
		raw  string
		want []string
	}{
		{"100%", []string{"pct"}},
		{"100_", []string{}},
		{"waiting_on", []string{"underscore"}},
		{"done", []string{"pct", "pct-lookalike"}},
	}

	for _, tt := range tests {
		escaped, err := EscapeBlockReason(tt.raw)
		if err != nil {
			t.Fatalf("EscapeBlockReason(%q): %v", tt.raw, err)
		}
		tasks, err := database.ListTasks(db.TaskFilter{BlockReason: escaped})
		if err != nil {
			t.Fatalf("ListTasks: %v", err)
		}
		got := make([]string, 0, len(tasks))
		for _, task := range tasks {
			got = append(got, task.ID)
		}
		slices.Sort(got)
		if !slices.Equal(got, tt.want) {
			t.Errorf("filter %q matched %v, want %v", tt.raw, got, tt.want)
		}
	}
}

// TestUpdateTask_StatusTransitions tests status transitions through the
// UpdateTask function (the completion path: status "done").
func TestUpdateTask_StatusTransitions(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	// Create tasks in different statuses to test completion
	tests := []struct {
		name          string
		initialStatus string
		wantErr       bool
	}{
		{
			name:          "complete from todo",
			initialStatus: "todo",
			wantErr:       false,
		},
		{
			name:          "complete from in_progress",
			initialStatus: "in_progress",
			wantErr:       false,
		},
		{
			name:          "complete from blocked",
			initialStatus: "blocked",
			wantErr:       false,
		},
		{
			name:          "complete nonexistent task",
			initialStatus: "",
			wantErr:       true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.initialStatus != "" {
				// Create a task with initial status
				input := &db.Task{
					ID:     "task-" + tt.name,
					Title:  "Test Task",
					Status: "todo",
				}
				err := database.CreateTask(input)
				if err != nil {
					t.Fatalf("failed to create task: %v", err)
				}

				// Update to target status if needed
				if tt.initialStatus != "todo" {
					taskToUpdate := &db.Task{
						ID:     "task-" + tt.name,
						Status: tt.initialStatus,
					}
					_ = database.UpdateTask(taskToUpdate, nil)
				}
			}

			// Try to complete
			result, err := UpdateTask(database, &UpdateTaskInput{ID: "task-" + tt.name, Status: "done"})
			if tt.wantErr && err == nil {
				t.Error("expected error but got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if !tt.wantErr && result != nil && result.Status != "done" {
				t.Errorf("expected status 'done', got %s", result.Status)
			}
		})
	}
}

// TestUpdateTask_PreservesFields tests that updating preserves other fields
func TestUpdateTask_PreservesFields(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	// Create task with all fields
	input := &db.Task{
		ID:          "task-full",
		Title:       "Full Task",
		Milestone:   "milestone-1",
		Description: "Some description",
		Status:      "todo",
		Actor:       "testuser",
	}
	err := database.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Complete the task
	completeResult, err := UpdateTask(database, &UpdateTaskInput{ID: "task-full", Status: "done"})
	if err != nil {
		t.Fatalf("failed to complete task: %v", err)
	}

	// Check that non-status fields are preserved
	if completeResult.Title != "Full Task" {
		t.Errorf("title changed: got %s, want 'Full Task'", completeResult.Title)
	}
	if completeResult.Description != "Some description" {
		t.Errorf("description changed: got %s, want 'Some description'", completeResult.Description)
	}
	if completeResult.Actor != "testuser" {
		t.Errorf("actor changed: got %s, want 'testuser'", completeResult.Actor)
	}
	if completeResult.Milestone != "milestone-1" {
		t.Errorf("milestone changed: got %s, want 'milestone-1'", completeResult.Milestone)
	}
	if completeResult.ID != "task-full" {
		t.Errorf("id changed: got %s, want 'task-full'", completeResult.ID)
	}
}

// TestService_MultipleOperations tests multiple operations in sequence
func TestService_MultipleOperations(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	// 1. Add a task
	addInput := &db.Task{
		ID:        "task-sequence",
		Title:     "Sequence Task",
		Milestone: "milestone-1",
		Status:    "todo",
		Actor:     "user1",
	}
	err := database.CreateTask(addInput)
	if err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}
	if addInput.Status != "todo" {
		t.Fatalf("expected status 'todo', got %s", addInput.Status)
	}

	// 2. Complete the task
	completeResult, err := UpdateTask(database, &UpdateTaskInput{ID: "task-sequence", Status: "done"})
	if err != nil {
		t.Fatalf("CompleteTask failed: %v", err)
	}
	if completeResult.Status != "done" {
		t.Fatalf("expected status 'done', got %s", completeResult.Status)
	}

	// 3. Try to complete again (should still work, idempotent)
	completeResult2, err := UpdateTask(database, &UpdateTaskInput{ID: "task-sequence", Status: "done"})
	if err != nil {
		t.Fatalf("CompleteTask second time failed: %v", err)
	}
	if completeResult2.Status != "done" {
		t.Fatalf("expected status 'done' on second completion, got %s", completeResult2.Status)
	}
}

// Test error definitions
func TestServiceErrors_Definitions(t *testing.T) {
	tests := []struct {
		err        error
		errMessage string
	}{
		{ErrMissingBlockReason, "reason for blocking is required"},
		{ErrInvalidTimeout, "timeout minutes must be a positive integer"},
	}

	for _, tt := range tests {
		t.Run(tt.errMessage, func(t *testing.T) {
			if tt.err.Error() != tt.errMessage {
				t.Errorf("error message = %q, want %q", tt.err.Error(), tt.errMessage)
			}
		})
	}
}

// TestResetTimedOut_BusinessLogic tests the ResetTimedOut function's
// validation and no-op paths
func TestResetTimedOut_BusinessLogic(t *testing.T) {
	tests := []struct {
		name           string
		timeoutMinutes int
		setupDB        func() (*db.DB, func())
		wantResetCount int
		wantErr        bool
	}{
		{
			name:           "zero timeout should error",
			timeoutMinutes: 0,
			setupDB: func() (*db.DB, func()) {
				tmpDir := t.TempDir()
				os.Setenv("PROJECT_ROOT", tmpDir)
				testDB, _ := db.NewDB(filepath.Join(tmpDir, "test_service_business_logic.db"))
				return testDB, func() {
					if testDB != nil {
						testDB.Close()
					}
				}
			},
			wantResetCount: 0,
			wantErr:        true,
		},
		{
			name:           "negative timeout should error",
			timeoutMinutes: -1,
			setupDB: func() (*db.DB, func()) {
				tmpDir := t.TempDir()
				os.Setenv("PROJECT_ROOT", tmpDir)
				testDB, _ := db.NewDB(filepath.Join(tmpDir, "test_service_business_logic.db"))
				return testDB, func() {
					if testDB != nil {
						testDB.Close()
					}
				}
			},
			wantResetCount: 0,
			wantErr:        true,
		},
		{
			name:           "no in-progress tasks",
			timeoutMinutes: 30,
			setupDB: func() (*db.DB, func()) {
				tmpDir := t.TempDir()
				os.Setenv("PROJECT_ROOT", tmpDir)
				testDB, _ := db.NewDB(filepath.Join(tmpDir, "test_service_business_logic.db"))
				// Only todo tasks
				_ = testDB.CreateTask(&db.Task{ID: "t1", Title: "T1", Milestone: "m1", Status: "todo"})
				_ = testDB.CreateTask(&db.Task{ID: "t2", Title: "T2", Milestone: "m1", Status: "todo"})
				return testDB, func() {
					if testDB != nil {
						testDB.Close()
					}
				}
			},
			wantResetCount: 0,
			wantErr:        false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database, cleanup := tt.setupDB()
			defer cleanup()

			result, err := ResetTimedOut(database, tt.timeoutMinutes)

			if tt.wantErr && err == nil {
				t.Error("expected error but got nil")
			}
			if !tt.wantErr && err != nil {
				t.Errorf("unexpected error: %v", err)
			}
			if !tt.wantErr && len(result) != tt.wantResetCount {
				t.Errorf("got %d reset tasks, want %d", len(result), tt.wantResetCount)
			}
		})
	}
}

// TestResetTimedOut_ResetsTimedOutTasks ports the age-boundary coverage from
// the former GetTimedOutTasks tests: only in-progress tasks whose
// last_updated is older than the timeout are reset to todo; fresh tasks are
// left untouched.
func TestResetTimedOut_ResetsTimedOutTasks(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	oneHourAgo := time.Now().UTC().Add(-1 * time.Hour)
	oldTask := &db.Task{
		ID:          "task-old",
		Milestone:   "m1",
		Title:       "Old Task",
		Status:      "in_progress",
		LastUpdated: oneHourAgo,
	}
	if err := database.CreateTask(oldTask); err != nil {
		t.Fatalf("failed to create old task: %v", err)
	}
	freshTask := &db.Task{
		ID:        "task-fresh",
		Milestone: "m1",
		Title:     "Fresh Task",
		Status:    "in_progress",
	}
	if err := database.CreateTask(freshTask); err != nil {
		t.Fatalf("failed to create fresh task: %v", err)
	}

	// 30 minute timeout: only the one-hour-old task is timed out
	result, err := ResetTimedOut(database, 30)
	if err != nil {
		t.Fatalf("ResetTimedOut failed: %v", err)
	}
	if len(result) != 1 {
		t.Fatalf("ResetTimedOut() returned %d tasks, want 1", len(result))
	}
	if result[0].ID != "task-old" {
		t.Errorf("expected task-old to be reset, got %s", result[0].ID)
	}
	if result[0].Status != "todo" {
		t.Errorf("expected reset status 'todo', got %s", result[0].Status)
	}
	wantPrev := oneHourAgo.Truncate(time.Second)
	if !result[0].PreviousLastUpdated.Equal(wantPrev) {
		t.Errorf("PreviousLastUpdated = %v, want %v", result[0].PreviousLastUpdated, wantPrev)
	}
	if !result[0].LastUpdated.After(wantPrev) {
		t.Errorf("expected refreshed LastUpdated (%v) to be after PreviousLastUpdated (%v)", result[0].LastUpdated, wantPrev)
	}

	// The fresh task must be untouched
	still, err := database.ReadTask("task-fresh")
	if err != nil {
		t.Fatalf("failed to read fresh task: %v", err)
	}
	if still.Status != "in_progress" {
		t.Errorf("expected fresh task status 'in_progress', got %s", still.Status)
	}
}

// TestResetTimedOut_DifferentTimeouts ports the timeout-duration coverage
// from the former GetTimedOutTasks tests.
func TestResetTimedOut_DifferentTimeouts(t *testing.T) {
	oneHourAgo := time.Now().UTC().Add(-1 * time.Hour)

	// With a 90 minute timeout, a one-hour-old task is not timed out
	database := setupTestDB(t)
	_ = database.CreateTask(&db.Task{
		ID:          "task-1",
		Milestone:   "m1",
		Title:       "Task 1",
		Status:      "in_progress",
		LastUpdated: oneHourAgo,
	})
	_ = database.CreateTask(&db.Task{
		ID:          "task-2",
		Milestone:   "m1",
		Title:       "Task 2",
		Status:      "in_progress",
		LastUpdated: oneHourAgo,
	})
	result, err := ResetTimedOut(database, 90)
	if err != nil {
		t.Fatalf("ResetTimedOut failed: %v", err)
	}
	if len(result) != 0 {
		t.Errorf("ResetTimedOut(90 min) = %d, want 0", len(result))
	}
	database.Close()

	// With a 15 minute timeout, both should be timed out
	database = setupTestDB(t)
	defer teardownTestDB(t, database)
	_ = database.CreateTask(&db.Task{
		ID:          "task-1",
		Milestone:   "m1",
		Title:       "Task 1",
		Status:      "in_progress",
		LastUpdated: oneHourAgo,
	})
	_ = database.CreateTask(&db.Task{
		ID:          "task-2",
		Milestone:   "m1",
		Title:       "Task 2",
		Status:      "in_progress",
		LastUpdated: oneHourAgo,
	})
	result, err = ResetTimedOut(database, 15)
	if err != nil {
		t.Fatalf("ResetTimedOut failed: %v", err)
	}
	if len(result) != 2 {
		t.Errorf("ResetTimedOut(15 min) = %d, want 2", len(result))
	}
}

// TestTaskToItem maps a database task to a list output item with formatted
// timestamps. (Ported from the former GetTask tests.)
func TestTaskToItem(t *testing.T) {
	lease := time.Date(2026, 3, 10, 1, 2, 3, 0, time.UTC)
	task := db.Task{
		ID:           "TASK-001",
		Milestone:    "v1.0",
		Sprint:       "s1",
		Title:        "Implement login",
		Description:  "Add authentication system",
		Status:       "in_progress",
		Actor:        "alice",
		BlockReasons: []string{"waiting on API docs"},
		Created:      time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC),
		LastUpdated:  time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC),
		Version:      3,
		LeaseUntil:   &lease,
	}

	item := TaskToItem(task)
	if item.ID != "TASK-001" {
		t.Errorf("Expected ID TASK-001, got %s", item.ID)
	}
	if item.Title != "Implement login" {
		t.Errorf("Expected title 'Implement login', got %s", item.Title)
	}
	if item.Status != "in_progress" {
		t.Errorf("Expected status in_progress, got %s", item.Status)
	}
	if item.Created != "2026-01-02T15:04:05Z" {
		t.Errorf("Expected RFC3339 created, got %s", item.Created)
	}
	if item.LastUpdated != "2026-03-10T00:00:00Z" {
		t.Errorf("Expected RFC3339 last_updated, got %s", item.LastUpdated)
	}
	if item.LeaseUntil != "2026-03-10T01:02:03Z" {
		t.Errorf("Expected RFC3339 lease_until, got %s", item.LeaseUntil)
	}
	if item.Version != 3 {
		t.Errorf("Expected version 3, got %d", item.Version)
	}
	if len(item.BlockReasons) != 1 || item.BlockReasons[0] != "waiting on API docs" {
		t.Errorf("Expected block reasons, got %v", item.BlockReasons)
	}

	// The wire document uses snake_case, includes version, and omits empty
	// optional fields.
	data, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	for _, key := range []string{`"id"`, `"title"`, `"status"`, `"created"`, `"last_updated"`, `"version"`, `"block_reasons"`, `"lease_until"`} {
		if !strings.Contains(string(data), key) {
			t.Errorf("expected key %s in %s", key, data)
		}
	}
	if strings.Contains(string(data), `"ID"`) || strings.Contains(string(data), `"BlockedBy"`) {
		t.Errorf("expected no PascalCase keys, got %s", data)
	}

	empty := TaskToItem(db.Task{ID: "t2", Title: "t", Status: "todo", Created: task.Created, LastUpdated: task.LastUpdated})
	data, err = json.Marshal(empty)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	for _, key := range []string{`"block_reasons"`, `"lease_until"`, `"milestone"`, `"sprint"`, `"actor"`} {
		if strings.Contains(string(data), key) {
			t.Errorf("expected omitted key %s in %s", key, data)
		}
	}
	if !strings.Contains(string(data), `"version":0`) {
		t.Errorf("expected version 0 to be present, got %s", data)
	}
}

func TestUpdateTask_ExpectedVersionOnlyIsNoOpBump(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "ev-noop", Title: "Original", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	first, err := UpdateTask(database, &UpdateTaskInput{ID: "ev-noop"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first.Version != 1 {
		t.Errorf("expected version 1, got %d", first.Version)
	}

	stored, err := database.ReadTask("ev-noop")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.Title != "Original" {
		t.Errorf("expected title 'Original', got %q", stored.Title)
	}
	if stored.Version != 1 {
		t.Errorf("expected stored version 1, got %d", stored.Version)
	}

	one := int64(1)
	second, err := UpdateTask(database, &UpdateTaskInput{ID: "ev-noop", ExpectedVersion: &one})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if second.Version != 2 {
		t.Errorf("expected version 2, got %d", second.Version)
	}

	stored, err = database.ReadTask("ev-noop")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.Version != 2 {
		t.Errorf("expected stored version 2, got %d", stored.Version)
	}
}

func TestUpdateTask_StaleExpectedVersionIsConflict(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "ev-stale", Title: "Stale", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	stale := int64(99)
	_, err := UpdateTask(database, &UpdateTaskInput{ID: "ev-stale", ExpectedVersion: &stale})
	if err == nil {
		t.Fatal("expected conflict error, got nil")
	}

	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("expected CLIError, got %v", err)
	}
	if cliErr.Code != clierr.ErrResourceConflict {
		t.Errorf("expected code %v, got %v", clierr.ErrResourceConflict, cliErr.Code)
	}
	wantMsg := "Task ev-stale changed since it was read (expected version 99, current version 0)."
	if cliErr.Message != wantMsg {
		t.Errorf("expected message %q, got %q", wantMsg, cliErr.Message)
	}
	if cliErr.Conflict["reason"] != "version_mismatch" {
		t.Errorf("expected reason 'version_mismatch', got %v", cliErr.Conflict["reason"])
	}
	if cliErr.Conflict["id"] != "ev-stale" {
		t.Errorf("expected id 'ev-stale', got %v", cliErr.Conflict["id"])
	}
	if cliErr.Conflict["expected_version"] != int64(99) {
		t.Errorf("expected expected_version 99, got %v", cliErr.Conflict["expected_version"])
	}
	if cliErr.Conflict["current_version"] != int64(0) {
		t.Errorf("expected current_version 0, got %v", cliErr.Conflict["current_version"])
	}

	stored, err := database.ReadTask("ev-stale")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.Version != 0 {
		t.Errorf("expected version 0 after failed write, got %d", stored.Version)
	}
}

func TestUpdateTask_MatchingExpectedVersionWrites(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "ev-ok", Title: "Before", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	zero := int64(0)
	result, err := UpdateTask(database, &UpdateTaskInput{ID: "ev-ok", Title: "Updated", ExpectedVersion: &zero})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Version != 1 {
		t.Errorf("expected version 1, got %d", result.Version)
	}
	if result.Title != "Updated" {
		t.Errorf("expected title 'Updated', got %q", result.Title)
	}

	stored, err := database.ReadTask("ev-ok")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.Version != 1 {
		t.Errorf("expected stored version 1, got %d", stored.Version)
	}
	if stored.Title != "Updated" {
		t.Errorf("expected stored title 'Updated', got %q", stored.Title)
	}
}

// TestUpdateTask_LeaseClearing covers the complete path and a field-only
// update: a status other than in_progress clears the stored lease, while a
// field-only update keeps it.
func TestUpdateTask_LeaseClearing(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "lease-done", Title: "Lease Done", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	if _, err := database.StartTask("lease-done", "agent:a", time.Now().UTC().Add(30*time.Minute), nil); err != nil {
		t.Fatalf("failed to start task: %v", err)
	}

	result, err := UpdateTask(database, &UpdateTaskInput{ID: "lease-done", Status: "done"})
	if err != nil {
		t.Fatalf("UpdateTask(done) error = %v", err)
	}
	if result.Status != "done" {
		t.Errorf("status = %q, want %q", result.Status, "done")
	}
	if result.LeaseUntil != nil {
		t.Errorf("returned lease_until = %v, want nil", result.LeaseUntil)
	}
	stored, err := database.ReadTask("lease-done")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.LeaseUntil != nil {
		t.Errorf("stored lease_until = %v, want nil after complete", stored.LeaseUntil)
	}

	if err := database.CreateTask(&db.Task{ID: "lease-keep", Title: "Lease Keep", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	if _, err := database.StartTask("lease-keep", "agent:a", time.Now().UTC().Add(30*time.Minute), nil); err != nil {
		t.Fatalf("failed to start task: %v", err)
	}

	if _, err := UpdateTask(database, &UpdateTaskInput{ID: "lease-keep", Title: "Renamed"}); err != nil {
		t.Fatalf("UpdateTask(field only) error = %v", err)
	}
	kept, err := database.ReadTask("lease-keep")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if kept.Status != "in_progress" {
		t.Errorf("status = %q, want %q", kept.Status, "in_progress")
	}
	if kept.LeaseUntil == nil {
		t.Error("stored lease_until = nil, want the stored lease kept by a field-only update")
	}
}

// TestAddTask_SprintAccepted pins that a valid sprint survives the add and is
// stored.
func TestAddTask_SprintAccepted(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	task, err := AddTask(database, &AddTaskInput{
		ID:          "sprint-ok",
		Title:       "Sprint OK",
		Description: "description",
		Sprint:      "s1",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if task.Sprint != "s1" {
		t.Errorf("returned sprint = %q, want %q", task.Sprint, "s1")
	}
	stored, err := database.ReadTask("sprint-ok")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.Sprint != "s1" {
		t.Errorf("stored sprint = %q, want %q", stored.Sprint, "s1")
	}
}

// TestAddTask_InvalidSprintRejected pins that a control character and an
// over-cap sprint are each rejected with INVALID_ARGUMENT carrying the raw
// value.
func TestAddTask_InvalidSprintRejected(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	cases := []struct {
		name string
		id   string
		raw  string
	}{
		{name: "control character", id: "bad-sprint-1", raw: "bad\nsprint"},
		{name: "over cap", id: "bad-sprint-2", raw: strings.Repeat("x", MaxSprintBytes+1)},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := AddTask(database, &AddTaskInput{
				ID:          tt.id,
				Title:       "Bad Sprint",
				Description: "description",
				Sprint:      tt.raw,
			})
			var cliErr *clierr.CLIError
			if !errors.As(err, &cliErr) {
				t.Fatalf("error = %v, want *clierr.CLIError", err)
			}
			if cliErr.Code != clierr.ErrInvalidArgument {
				t.Errorf("code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
			}
			if cliErr.InvalidParams["sprint"] != tt.raw {
				t.Errorf("invalid_parameters sprint = %v, want the raw value", cliErr.InvalidParams["sprint"])
			}
		})
	}
}

// TestAddTask_SprintOmitted pins that an omitted sprint stays empty.
func TestAddTask_SprintOmitted(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	task, err := AddTask(database, &AddTaskInput{
		ID:          "sprint-empty",
		Title:       "Sprint Empty",
		Description: "description",
		Sprint:      "",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if task.Sprint != "" {
		t.Errorf("returned sprint = %q, want empty", task.Sprint)
	}
}

// TestUpdateTask_SprintApplied pins that update writes a new sprint and bumps
// the version.
func TestUpdateTask_SprintApplied(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "sprint-update", Title: "Sprint Update", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	result, err := UpdateTask(database, &UpdateTaskInput{ID: "sprint-update", Sprint: "s2"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Sprint != "s2" {
		t.Errorf("returned sprint = %q, want %q", result.Sprint, "s2")
	}
	if result.Version != 1 {
		t.Errorf("version = %d, want 1", result.Version)
	}
	stored, err := database.ReadTask("sprint-update")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.Sprint != "s2" {
		t.Errorf("stored sprint = %q, want %q", stored.Sprint, "s2")
	}
}

// TestUpdateTask_ExpectedVersionParsed pins the matching write and the stale
// conflict of a parsed expected_version.
func TestUpdateTask_ExpectedVersionParsed(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "ev-parsed", Title: "Before", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	zero := int64(0)
	result, err := UpdateTask(database, &UpdateTaskInput{ID: "ev-parsed", Title: "Updated", ExpectedVersion: &zero})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if result.Version != 1 {
		t.Errorf("version = %d, want 1", result.Version)
	}

	stale := int64(99)
	_, err = UpdateTask(database, &UpdateTaskInput{ID: "ev-parsed", Title: "Stale", ExpectedVersion: &stale})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("stale error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrResourceConflict {
		t.Errorf("stale code = %v, want %v", cliErr.Code, clierr.ErrResourceConflict)
	}
	if cliErr.Conflict["reason"] != "version_mismatch" {
		t.Errorf("conflict reason = %v, want version_mismatch", cliErr.Conflict["reason"])
	}
}

// TestUpdateTask_ExpectedVersionOnlyNoOp pins the legal no-op write that bumps
// the version and leaves the title unchanged.
func TestUpdateTask_ExpectedVersionOnlyNoOp(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "ev-only-noop", Title: "Original", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	first, err := UpdateTask(database, &UpdateTaskInput{ID: "ev-only-noop"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if first.Version != 1 {
		t.Errorf("version = %d, want 1", first.Version)
	}

	one := int64(1)
	second, err := UpdateTask(database, &UpdateTaskInput{ID: "ev-only-noop", ExpectedVersion: &one})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if second.Version != 2 {
		t.Errorf("version = %d, want 2", second.Version)
	}

	stored, err := database.ReadTask("ev-only-noop")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if stored.Title != "Original" {
		t.Errorf("title = %q, want %q", stored.Title, "Original")
	}
}

// TestListTasks_StatusArrayNormalization pins alias normalization and
// de-duplication of the status array filter.
func TestListTasks_StatusArrayNormalization(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	seed := []struct {
		id     string
		status string
	}{
		{"ns-todo", "todo"},
		{"ns-inprogress", "in_progress"},
		{"ns-done", "done"},
		{"ns-blocked", "blocked"},
	}
	for _, s := range seed {
		if err := database.CreateTask(&db.Task{ID: s.id, Title: s.id, Status: s.status}); err != nil {
			t.Fatalf("CreateTask %s: %v", s.id, err)
		}
	}

	result, err := ListTasks(database, &ListTasksInput{
		Statuses: []string{"pending", "in-progress"},
		Limit:    DefaultListLimit,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := make([]string, 0, len(result.Tasks))
	for _, item := range result.Tasks {
		got = append(got, item.ID)
	}
	slices.Sort(got)
	want := []string{"ns-inprogress", "ns-todo"}
	if !slices.Equal(got, want) {
		t.Errorf("normalized statuses matched %v, want %v", got, want)
	}

	dedup, err := ListTasks(database, &ListTasksInput{
		Statuses: []string{"pending", "todo"},
		Limit:    DefaultListLimit,
	})
	if err != nil {
		t.Fatalf("unexpected error on duplicate statuses: %v", err)
	}
	if dedup.Total != 1 {
		t.Errorf("duplicate statuses total = %d, want 1", dedup.Total)
	}
	if len(dedup.Tasks) != 1 || dedup.Tasks[0].ID != "ns-todo" {
		t.Errorf("duplicate statuses returned %v, want [ns-todo]", dedup.Tasks)
	}
}

// TestListTasks_StatusAllMixedRejected pins that "all" mixed with another
// status is rejected.
func TestListTasks_StatusAllMixedRejected(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	_, err := ListTasks(database, &ListTasksInput{
		Statuses: []string{"all", "todo"},
		Limit:    DefaultListLimit,
	})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}
	if cliErr.InvalidParams["status"] == nil {
		t.Error("invalid_parameters status = nil, want the raw value")
	}
}

// TestListTasks_StatusEmptyArrayRejected pins that a non-nil empty status array
// is rejected.
func TestListTasks_StatusEmptyArrayRejected(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	_, err := ListTasks(database, &ListTasksInput{
		Statuses: []string{},
		Limit:    DefaultListLimit,
	})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}
}

// TestListTasks_LimitBounds pins the inclusive limit range.
func TestListTasks_LimitBounds(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&db.Task{ID: "limit-task", Title: "Limit Task", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	_, err := ListTasks(database, &ListTasksInput{Limit: 0})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("limit 0 error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("limit 0 code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}
	if cliErr.InvalidParams["limit"] != 0 {
		t.Errorf("limit 0 invalid_parameters limit = %v, want 0", cliErr.InvalidParams["limit"])
	}

	_, err = ListTasks(database, &ListTasksInput{Limit: 101})
	cliErr = nil
	if !errors.As(err, &cliErr) {
		t.Fatalf("limit 101 error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("limit 101 code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}
	if cliErr.InvalidParams["limit"] != 101 {
		t.Errorf("limit 101 invalid_parameters limit = %v, want 101", cliErr.InvalidParams["limit"])
	}

	if _, err := ListTasks(database, &ListTasksInput{Limit: 1}); err != nil {
		t.Errorf("limit 1 unexpected error: %v", err)
	}
	if _, err := ListTasks(database, &ListTasksInput{Limit: 100}); err != nil {
		t.Errorf("limit 100 unexpected error: %v", err)
	}
}

// TestListTasks_OffsetBounds pins the inclusive offset range.
func TestListTasks_OffsetBounds(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	_, err := ListTasks(database, &ListTasksInput{Offset: -1, Limit: DefaultListLimit})
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("offset -1 error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("offset -1 code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}
	if cliErr.InvalidParams["offset"] != -1 {
		t.Errorf("offset -1 invalid_parameters offset = %v, want -1", cliErr.InvalidParams["offset"])
	}

	_, err = ListTasks(database, &ListTasksInput{Offset: 100001, Limit: DefaultListLimit})
	cliErr = nil
	if !errors.As(err, &cliErr) {
		t.Fatalf("offset 100001 error = %v, want *clierr.CLIError", err)
	}
	if cliErr.Code != clierr.ErrInvalidArgument {
		t.Errorf("offset 100001 code = %v, want %v", cliErr.Code, clierr.ErrInvalidArgument)
	}
	if cliErr.InvalidParams["offset"] != 100001 {
		t.Errorf("offset 100001 invalid_parameters offset = %v, want 100001", cliErr.InvalidParams["offset"])
	}
}

// TestListTasks_HasMore pins the page window and has_more flag.
func TestListTasks_HasMore(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	for _, id := range []string{"hm-1", "hm-2", "hm-3"} {
		if err := database.CreateTask(&db.Task{ID: id, Title: id, Status: "todo"}); err != nil {
			t.Fatalf("CreateTask %s: %v", id, err)
		}
	}

	first, err := ListTasks(database, &ListTasksInput{Limit: 2, Offset: 0})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(first.Tasks) != 2 {
		t.Errorf("first page len = %d, want 2", len(first.Tasks))
	}
	if first.Total != 3 {
		t.Errorf("first page total = %d, want 3", first.Total)
	}
	if !first.HasMore {
		t.Error("first page has_more = false, want true")
	}

	second, err := ListTasks(database, &ListTasksInput{Limit: 2, Offset: 2})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(second.Tasks) != 1 {
		t.Errorf("second page len = %d, want 1", len(second.Tasks))
	}
	if second.HasMore {
		t.Error("second page has_more = true, want false")
	}
}

// TestListTasks_SprintFilter pins the sprint filter count and contents.
func TestListTasks_SprintFilter(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	seed := []struct {
		id     string
		sprint string
	}{
		{"sf-1", "s1"},
		{"sf-2", "s2"},
		{"sf-3", "s1"},
	}
	for _, s := range seed {
		if err := database.CreateTask(&db.Task{ID: s.id, Title: s.id, Status: "todo", Sprint: s.sprint}); err != nil {
			t.Fatalf("CreateTask %s: %v", s.id, err)
		}
	}

	s1, err := ListTasks(database, &ListTasksInput{Sprint: "s1", Limit: DefaultListLimit})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s1.Total != 2 {
		t.Errorf("sprint s1 total = %d, want 2", s1.Total)
	}
	for _, item := range s1.Tasks {
		if item.Sprint != "s1" {
			t.Errorf("sprint s1 returned item %s with sprint %q", item.ID, item.Sprint)
		}
	}

	s2, err := ListTasks(database, &ListTasksInput{Sprint: "s2", Limit: DefaultListLimit})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if s2.Total != 1 {
		t.Errorf("sprint s2 total = %d, want 1", s2.Total)
	}
}

// TestListTasks_QueryFilter pins that every term must match one field and that
// the query spans title and description.
func TestListTasks_QueryFilter(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	seed := []struct {
		id          string
		title       string
		description string
	}{
		{"q-both", "anchor resolve now", "d"},
		{"q-anchor", "anchor only", "d"},
		{"q-desc", "unrelated", "resolve the anchor"},
	}
	for _, s := range seed {
		if err := database.CreateTask(&db.Task{
			ID:          s.id,
			Title:       s.title,
			Description: s.description,
			Status:      "todo",
		}); err != nil {
			t.Fatalf("CreateTask %s: %v", s.id, err)
		}
	}

	both, err := ListTasks(database, &ListTasksInput{Query: "anchor resolve", Limit: DefaultListLimit})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	got := make([]string, 0, len(both.Tasks))
	for _, item := range both.Tasks {
		got = append(got, item.ID)
	}
	slices.Sort(got)
	want := []string{"q-both", "q-desc"}
	if !slices.Equal(got, want) {
		t.Errorf("query 'anchor resolve' matched %v, want %v", got, want)
	}

	all, err := ListTasks(database, &ListTasksInput{Query: "anchor", Limit: DefaultListLimit})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	gotAll := make([]string, 0, len(all.Tasks))
	for _, item := range all.Tasks {
		gotAll = append(gotAll, item.ID)
	}
	slices.Sort(gotAll)
	wantAll := []string{"q-anchor", "q-both", "q-desc"}
	if !slices.Equal(gotAll, wantAll) {
		t.Errorf("query 'anchor' matched %v, want %v", gotAll, wantAll)
	}
}
