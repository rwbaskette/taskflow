package integration

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/service"

	"github.com/rwbaskette/taskflow/internal/db"
)

// TestAddTaskWorkflow tests the full add task workflow
func TestAddTaskWorkflow(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Test adding a task with all fields
	input := &db.Task{
		ID:          "task-001",
		Milestone:   "v1.0",
		Title:       "Implement login feature",
		Description: "Add authentication and authorization",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}

	// Verify persistence - retrieve from database
	task, err := cfg.DB.ReadTask(input.ID)
	if err != nil {
		t.Fatalf("failed to read task from database: %v", err)
	}
	if task.ID != input.ID {
		t.Errorf("persisted task ID mismatch: %s != %s", task.ID, input.ID)
	}
	if task.Title != input.Title {
		t.Errorf("persisted task title mismatch: %s != %s", task.Title, input.Title)
	}
	if task.Status != "todo" {
		t.Errorf("persisted task status mismatch: %s != todo", task.Status)
	}
	if task.Actor != "developer" {
		t.Errorf("persisted task actor mismatch: %s != developer", task.Actor)
	}
}

// TestUpdateTaskWorkflow tests the full update task workflow
func TestUpdateTaskWorkflow(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// First, create a task
	input := &db.Task{
		ID:          "task-002",
		Milestone:   "v1.0",
		Title:       "Original Title",
		Description: "Original Description",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Update the task
	updateInput := &service.UpdateTaskInput{
		ID:          "task-002",
		Title:       "Updated Title",
		Description: "Updated Description",
	}

	result, err := service.UpdateTask(cfg.DB, updateInput)
	if err != nil {
		t.Fatalf("UpdateTask failed: %v", err)
	}

	// Verify result
	if result.Title != "Updated Title" {
		t.Errorf("expected updated title, got %s", result.Title)
	}
	if result.Description != "Updated Description" {
		t.Errorf("expected updated description, got %s", result.Description)
	}

	// Verify persistence
	task, err := cfg.DB.ReadTask("task-002")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Title != "Updated Title" {
		t.Errorf("persisted title mismatch: %s", task.Title)
	}
}

// TestCompleteTaskWorkflow tests completing a task
func TestCompleteTaskWorkflow(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create a task
	input := &db.Task{
		ID:          "task-003",
		Milestone:   "v1.0",
		Title:       "Task to complete",
		Description: "Will be completed",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Complete the task
	result, err := service.UpdateTask(cfg.DB, &service.UpdateTaskInput{ID: "task-003", Status: "done"})
	if err != nil {
		t.Fatalf("CompleteTask failed: %v", err)
	}

	// Verify status changed to done
	if result.Status != "done" {
		t.Errorf("expected status 'done', got %s", result.Status)
	}

	// Verify persistence
	task, err := cfg.DB.ReadTask("task-003")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Status != "done" {
		t.Errorf("persisted status mismatch: %s", task.Status)
	}
}

// TestBlockTaskWorkflow tests blocking a task
func TestBlockTaskWorkflow(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create a task
	input := &db.Task{
		ID:          "task-004",
		Milestone:   "v1.0",
		Title:       "Task to block",
		Description: "Will be blocked",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Block the task
	result, err := service.BlockTask(cfg.DB, &service.BlockTaskInput{ID: "task-004", Reason: "Waiting for dependency"})
	if err != nil {
		t.Fatalf("BlockTask failed: %v", err)
	}

	// Verify status changed to blocked
	if result.Status != "blocked" {
		t.Errorf("expected status 'blocked', got %s", result.Status)
	}

	// Verify persistence
	task, err := cfg.DB.ReadTask("task-004")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Status != "blocked" {
		t.Errorf("persisted status mismatch: %s", task.Status)
	}
}

// TestListTasksWorkflow tests listing tasks with filters
func TestListTasksWorkflow(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create multiple tasks
	tasksToCreate := []struct {
		id        string
		title     string
		milestone string
		actor     string
		status    string
	}{
		{"task-101", "Task 1", "v1.0", "dev1", "todo"},
		{"task-102", "Task 2", "v1.0", "dev2", "in_progress"},
		{"task-103", "Task 3", "v2.0", "dev1", "done"},
		{"task-104", "Task 4", "v2.0", "dev2", "blocked"},
	}

	for _, task := range tasksToCreate {
		input := &db.Task{
			ID:          task.id,
			Milestone:   task.milestone,
			Title:       task.title,
			Description: "Description for " + task.title,
			Status:      "todo",
			Actor:       task.actor,
		}
		err := cfg.DB.CreateTask(input)
		if err != nil {
			t.Fatalf("failed to create task %s: %v", task.id, err)
		}

		// Update status if needed
		if task.status != "todo" {
			updateInput := &service.UpdateTaskInput{
				ID:     task.id,
				Status: task.status,
			}
			_, err = service.UpdateTask(cfg.DB, updateInput)
			if err != nil {
				t.Fatalf("failed to update task %s: %v", task.id, err)
			}
		}
	}

	// Test list all tasks
	tasks, err := cfg.DB.ListTasks(db.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks failed: %v", err)
	}
	if len(tasks) != 4 {
		t.Errorf("expected 4 tasks, got %d", len(tasks))
	}

	// Test list with milestone filter
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{
		Milestone: "v1.0",
	})
	if err != nil {
		t.Fatalf("ListTasks with filter failed: %v", err)
	}
	if len(tasks) != 2 {
		t.Errorf("expected 2 tasks for milestone v1.0, got %d", len(tasks))
	}

	// Test list with status filter
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{
		Statuses: []string{"done"},
	})
	if err != nil {
		t.Fatalf("ListTasks with status filter failed: %v", err)
	}
	if len(tasks) != 1 {
		t.Errorf("expected 1 done task, got %d", len(tasks))
	}

	// Test list with actor filter
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{
		Actor: "dev1",
	})
	if err != nil {
		t.Fatalf("ListTasks with actor filter failed: %v", err)
	}
	if len(tasks) != 2 {
		t.Errorf("expected 2 tasks for actor dev1, got %d", len(tasks))
	}
}

// TestResetTimedOutWorkflow tests resetting timed out tasks
func TestResetTimedOutWorkflow(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create and start a task
	input := &db.Task{
		ID:          "task-005",
		Milestone:   "v1.0",
		Title:       "Task to timeout",
		Description: "Will timeout and be reset",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Set task to in_progress
	updateInput := &service.UpdateTaskInput{
		ID:     "task-005",
		Status: "in_progress",
	}
	_, err = service.UpdateTask(cfg.DB, updateInput)
	if err != nil {
		t.Fatalf("failed to set task to in_progress: %v", err)
	}

	// Reset tasks with invalid timeout (0 should fail validation)
	_, err = service.ResetTimedOut(cfg.DB, 0)
	if err == nil {
		t.Fatal("expected error for zero timeout")
	}

	// Reset tasks with large timeout (no tasks should exceed it)
	result, err := service.ResetTimedOut(cfg.DB, 1000)
	if err != nil {
		t.Fatalf("ResetTimedOut failed: %v", err)
	}

	// With large timeout, no tasks should be reset (no time has actually passed)
	if len(result) != 0 {
		t.Errorf("expected 0 tasks reset with large timeout, got %d", len(result))
	}

	// Verify status is still in_progress
	task, err := cfg.DB.ReadTask("task-005")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Status != "in_progress" {
		t.Errorf("expected status 'in_progress', got %s", task.Status)
	}
}

// TestMultiCommandSequence tests a sequence of commands: add -> update -> complete
func TestMultiCommandSequence(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Step 1: Add a task
	addInput := &db.Task{
		ID:          "seq-001",
		Milestone:   "v1.0",
		Title:       "Sequential Task",
		Description: "Initial description",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(addInput)
	if err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}
	initialTime := addInput.LastUpdated

	// Small delay to ensure timestamp changes
	time.Sleep(time.Millisecond)
	// Step 2: Update the task
	updateInput := &service.UpdateTaskInput{
		ID:          "seq-001",
		Title:       "Updated Sequential Task",
		Description: "Updated description",
		Milestone:   "v2.0",
	}

	updateResult, err := service.UpdateTask(cfg.DB, updateInput)
	if err != nil {
		t.Fatalf("UpdateTask failed: %v", err)
	}
	updatedTime := updateResult.LastUpdated

	// Verify timestamp was updated
	if !updatedTime.After(initialTime) {
		t.Errorf("expected updated timestamp after initial time")
	}

	// Small delay to ensure timestamp changes before complete
	time.Sleep(time.Millisecond)

	// Step 3: Complete the task
	completeResult, err := service.UpdateTask(cfg.DB, &service.UpdateTaskInput{ID: "seq-001", Status: "done"})
	if err != nil {
		t.Fatalf("CompleteTask failed: %v", err)
	}

	// Step 4: Verify final state in database
	task, err := cfg.DB.ReadTask("seq-001")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}

	// Verify all fields are correct
	if task.Title != "Updated Sequential Task" {
		t.Errorf("expected title 'Updated Sequential Task', got %s", task.Title)
	}
	if task.Description != "Updated description" {
		t.Errorf("expected description 'Updated description', got %s", task.Description)
	}
	if task.Milestone != "v2.0" {
		t.Errorf("expected milestone 'v2.0', got %s", task.Milestone)
	}
	if task.Status != "done" {
		t.Errorf("expected status 'done', got %s", task.Status)
	}

	// Verify LastUpdated was updated on complete
	finalTime := completeResult.LastUpdated
	if !finalTime.After(updatedTime) {
		t.Errorf("expected final timestamp after updated time")
	}
}

// TestMultiCommandSequenceWithBlockAndReset tests add -> block -> complete
func TestMultiCommandSequenceWithBlockAndReset(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Step 1: Add task
	addInput := &db.Task{
		ID:          "seq-002",
		Milestone:   "v1.0",
		Title:       "Complex Sequence Task",
		Description: "Will go through multiple states",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(addInput)
	if err != nil {
		t.Fatalf("AddTask failed: %v", err)
	}

	// Step 2: Block the task
	_, err = service.BlockTask(cfg.DB, &service.BlockTaskInput{ID: "seq-002", Reason: "Waiting for API"})
	if err != nil {
		t.Fatalf("BlockTask failed: %v", err)
	}

	// Verify blocked status
	task, err := cfg.DB.ReadTask("seq-002")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Status != "blocked" {
		t.Errorf("expected status 'blocked', got %s", task.Status)
	}

	// Step 3: Complete the blocked task (should work)
	_, err = service.UpdateTask(cfg.DB, &service.UpdateTaskInput{ID: "seq-002", Status: "done"})
	if err != nil {
		t.Fatalf("CompleteTask failed: %v", err)
	}

	// Verify final status
	task, err = cfg.DB.ReadTask("seq-002")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Status != "done" {
		t.Errorf("expected final status 'done', got %s", task.Status)
	}
}

// TestDatabasePersistence tests that data persists correctly across operations
func TestDatabasePersistence(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create task with all fields
	input := &db.Task{
		ID:          "persist-001",
		Milestone:   "v1.0",
		Title:       "Persistent Task",
		Description: "This task should persist",
		Status:      "todo",
		Actor:       "testuser",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Verify task exists
	_, err = cfg.DB.ReadTask("persist-001")
	if err != nil {
		t.Fatalf("task should exist in database")
	}

	// Retrieve and verify all fields
	task, err := cfg.DB.ReadTask("persist-001")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}

	// Check all fields
	if task.ID != input.ID {
		t.Errorf("ID mismatch: %s != %s", task.ID, input.ID)
	}
	if task.Title != input.Title {
		t.Errorf("Title mismatch: %s != %s", task.Title, input.Title)
	}
	if task.Description != input.Description {
		t.Errorf("Description mismatch: %s != %s", task.Description, input.Description)
	}
	if task.Milestone != input.Milestone {
		t.Errorf("Milestone mismatch: %s != %s", task.Milestone, input.Milestone)
	}
	if task.Actor != input.Actor {
		t.Errorf("Actor mismatch: %s != %s", task.Actor, input.Actor)
	}
	if task.Status != "todo" {
		t.Errorf("Status mismatch: %s != todo", task.Status)
	}
	if task.LastUpdated.IsZero() {
		t.Error("LastUpdated should not be zero")
	}

	// Perform multiple updates and verify persistence
	for i := 0; i < 3; i++ {
		updateInput := &service.UpdateTaskInput{
			ID:          "persist-001",
			Description: "Updated description " + string(rune('0'+i)),
		}
		_, err = service.UpdateTask(cfg.DB, updateInput)
		if err != nil {
			t.Fatalf("update %d failed: %v", i, err)
		}
	}

	// Final verification
	task, err = cfg.DB.ReadTask("persist-001")
	if err != nil {
		t.Fatalf("failed to read task after updates: %v", err)
	}
	if task.Description != "Updated description 2" {
		t.Errorf("final description mismatch: %s", task.Description)
	}
}

// TestCleanupBetweenTests ensures test isolation
func TestCleanupBetweenTests(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create a task
	input := &db.Task{
		ID:          "cleanup-test",
		Milestone:   "v1.0",
		Title:       "Cleanup Test Task",
		Description: "Testing cleanup",
		Status:      "todo",
		Actor:       "tester",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Delete the task
	_, err = cfg.DB.SoftDeleteTask("cleanup-test")
	if err != nil {
		t.Fatalf("failed to delete task: %v", err)
	}

	// Verify task no longer exists
	_, err = cfg.DB.ReadTask("cleanup-test")
	if err == nil {
		t.Error("task should not exist after deletion")
	}
}

// TestPartialUpdatePersistence tests that partial updates preserve other fields
func TestPartialUpdatePersistence(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create a task with all fields
	input := &db.Task{
		ID:          "partial-001",
		Milestone:   "v1.0",
		Title:       "Original Title",
		Description: "Original Description",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Update only the title (partial update)
	updateInput := &service.UpdateTaskInput{
		ID:    "partial-001",
		Title: "New Title Only",
	}

	_, err = service.UpdateTask(cfg.DB, updateInput)
	if err != nil {
		t.Fatalf("partial update failed: %v", err)
	}

	// Verify other fields are preserved
	task, err := cfg.DB.ReadTask("partial-001")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}

	if task.Title != "New Title Only" {
		t.Errorf("title not updated: %s", task.Title)
	}
	if task.Description != "Original Description" {
		t.Errorf("description was changed: %s", task.Description)
	}
	if task.Milestone != "v1.0" {
		t.Errorf("milestone was changed: %s", task.Milestone)
	}
	if task.Actor != "developer" {
		t.Errorf("actor was changed: %s", task.Actor)
	}
}

// TestListTasksPagination tests pagination of list operation
func TestListTasksPagination(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create 10 tasks
	for i := 0; i < 10; i++ {
		id := string(rune('0' + i%10))
		if i >= 10 {
			id = "page-task-" + string(rune('0'+(i-10)))
		} else {
			id = "page-task-" + id
		}
		input := &db.Task{
			ID:          id,
			Milestone:   "v1.0",
			Title:       "Task " + id,
			Description: "Task description " + id,
			Status:      "todo",
			Actor:       "developer",
		}
		err := cfg.DB.CreateTask(input)
		if err != nil {
			t.Fatalf("failed to create task: %v", err)
		}
	}

	// Test limit
	tasks, err := cfg.DB.ListTasks(db.TaskFilter{Limit: 5})
	if err != nil {
		t.Fatalf("ListTasks with limit failed: %v", err)
	}
	if len(tasks) != 5 {
		t.Errorf("expected 5 tasks with limit, got %d", len(tasks))
	}

	// Pagination metadata: the full filtered count (ignoring limit/offset)
	// drives HasMore, matching the list command's arithmetic
	// (offset + len(page) < total).
	total, err := cfg.DB.CountTasks(db.TaskFilter{})
	if err != nil {
		t.Fatalf("CountTasks failed: %v", err)
	}
	if hasMore := 0+len(tasks) < total; !hasMore {
		t.Error("expected HasMore to be true when more tasks exist")
	}

	// Test offset
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{
		Limit:  5,
		Offset: 5,
	})
	if err != nil {
		t.Fatalf("ListTasks with offset failed: %v", err)
	}
	if len(tasks) != 5 {
		t.Errorf("expected 5 tasks with offset 5, got %d", len(tasks))
	}
}

// TestErrorHandling tests error handling for non-existent tasks
func TestErrorHandling(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Test reading non-existent task
	_, err := cfg.DB.ReadTask("non-existent")
	if err == nil {
		t.Error("expected error for non-existent task")
	}

	// Test updating non-existent task
	updateInput := &service.UpdateTaskInput{
		ID:    "non-existent",
		Title: "Won't work",
	}
	_, err = service.UpdateTask(cfg.DB, updateInput)
	if err == nil {
		t.Error("expected error for updating non-existent task")
	}

	// Test completing non-existent task
	_, err = service.UpdateTask(cfg.DB, &service.UpdateTaskInput{ID: "non-existent", Status: "done"})
	if err == nil {
		t.Error("expected error for completing non-existent task")
	}

	// Test blocking non-existent task
	_, err = service.BlockTask(cfg.DB, &service.BlockTaskInput{ID: "non-existent", Reason: "Won't work"})
	if err == nil {
		t.Error("expected error for blocking non-existent task")
	}

	// Test deleting non-existent task
	_, err = cfg.DB.SoftDeleteTask("non-existent")
	if err == nil {
		t.Error("expected error for deleting non-existent task")
	}
}

// TestDuplicateID tests that duplicate IDs are properly rejected
func TestDuplicateID(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create first task
	input1 := &db.Task{
		ID:          "duplicate-test",
		Milestone:   "v1.0",
		Title:       "First Task",
		Description: "First description",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input1)
	if err != nil {
		t.Fatalf("failed to create first task: %v", err)
	}

	// Try to create duplicate
	input2 := &db.Task{
		ID:          "duplicate-test",
		Milestone:   "v1.0",
		Title:       "Second Task",
		Description: "Second description",
		Status:      "todo",
		Actor:       "developer2",
	}

	err = cfg.DB.CreateTask(input2)
	if err == nil {
		t.Error("expected error for duplicate ID")
	}

	// Verify only one task exists
	count := countTasks(t, cfg)
	if count != 1 {
		t.Errorf("expected 1 task, got %d", count)
	}
}

// TestStatusTransitions tests valid status transitions
func TestStatusTransitions(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create task (starts as todo)
	input := &db.Task{
		ID:          "status-001",
		Milestone:   "v1.0",
		Title:       "Status Test Task",
		Description: "Testing status transitions",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Verify initial status
	task, err := cfg.DB.ReadTask("status-001")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Status != "todo" {
		t.Errorf("initial status should be 'todo', got %s", task.Status)
	}

	// Transition: todo -> in_progress
	updateInput := &service.UpdateTaskInput{
		ID:     "status-001",
		Status: "in_progress",
	}
	_, err = service.UpdateTask(cfg.DB, updateInput)
	if err != nil {
		t.Fatalf("failed to update status: %v", err)
	}

	task, err = cfg.DB.ReadTask("status-001")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Status != "in_progress" {
		t.Errorf("status should be 'in_progress', got %s", task.Status)
	}

	// Transition: in_progress -> done
	_, err = service.UpdateTask(cfg.DB, &service.UpdateTaskInput{ID: "status-001", Status: "done"})
	if err != nil {
		t.Fatalf("failed to complete task: %v", err)
	}

	task, err = cfg.DB.ReadTask("status-001")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if task.Status != "done" {
		t.Errorf("status should be 'done', got %s", task.Status)
	}
}

// TestBlockLeavesDescriptionUnchanged tests that blocking records the reason
// in block_reasons and leaves the description byte-identical.
func TestBlockLeavesDescriptionUnchanged(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create a task with a description
	input := &db.Task{
		ID:          "block-desc-001",
		Milestone:   "v1.0",
		Title:       "Task to block",
		Description: "Original description",
		Status:      "todo",
		Actor:       "developer",
	}

	err := cfg.DB.CreateTask(input)
	if err != nil {
		t.Fatalf("failed to create task: %v", err)
	}

	// Block the task with a reason
	blockReason := "Waiting for dependency"
	_, err = service.BlockTask(cfg.DB, &service.BlockTaskInput{ID: "block-desc-001", Reason: blockReason})
	if err != nil {
		t.Fatalf("BlockTask failed: %v", err)
	}

	// Verify the description is untouched and the reason is recorded.
	task, err := cfg.DB.ReadTask("block-desc-001")
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}

	if task.Description != "Original description" {
		t.Errorf("expected description to stay %q, got %q", "Original description", task.Description)
	}
	if len(task.BlockReasons) != 1 || task.BlockReasons[0] != blockReason {
		t.Errorf("expected block_reasons [%q], got %v", blockReason, task.BlockReasons)
	}
}

// TestMultipleTasksInSequence tests adding, updating, and completing multiple tasks
func TestMultipleTasksInSequence(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Create 5 tasks
	for i := 1; i <= 5; i++ {
		id := string(rune('0' + i))
		input := &db.Task{
			ID:          "multi-" + id,
			Milestone:   "v1.0",
			Title:       "Task " + id,
			Description: "Description " + id,
			Status:      "todo",
			Actor:       "developer",
		}

		err := cfg.DB.CreateTask(input)
		if err != nil {
			t.Fatalf("failed to create task %d: %v", i, err)
		}
	}

	// Complete tasks 1, 3, 5
	for _, i := range []int{1, 3, 5} {
		id := string(rune('0' + i))
		_, err := service.UpdateTask(cfg.DB, &service.UpdateTaskInput{ID: "multi-" + id, Status: "done"})
		if err != nil {
			t.Fatalf("failed to complete task %d: %v", i, err)
		}
	}

	// Verify counts

	allTasks, err := cfg.DB.ListTasks(db.TaskFilter{})
	if err != nil {
		t.Fatalf("ListTasks failed: %v", err)
	}
	if len(allTasks) != 5 {
		t.Errorf("expected 5 total tasks, got %d", len(allTasks))
	}

	todoTasks, err := cfg.DB.ListTasks(db.TaskFilter{Statuses: []string{"todo"}})
	if err != nil {
		t.Fatalf("ListTasks with status filter failed: %v", err)
	}
	if len(todoTasks) != 2 {
		t.Errorf("expected 2 todo tasks, got %d", len(todoTasks))
	}

	doneTasks, err := cfg.DB.ListTasks(db.TaskFilter{Statuses: []string{"done"}})
	if err != nil {
		t.Fatalf("ListTasks with status filter failed: %v", err)
	}
	if len(doneTasks) != 3 {
		t.Errorf("expected 3 done tasks, got %d", len(doneTasks))
	}
}

// TestListTasksSortBy tests sorting of tasks by various fields
func TestListTasksSortBy(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	tasksToCreate := []struct {
		id          string
		title       string
		actor       string
		milestone   string
		status      string
		description string
	}{
		{"sort-001", "Alpha Task", "alice", "v1.0", "todo", "Description A"},
		{"sort-002", "Beta Task", "bob", "v2.0", "in_progress", "Description B"},
		{"sort-003", "Gamma Task", "alice", "v1.0", "done", "Description C"},
		{"sort-004", "Delta Task", "charlie", "v2.0", "blocked", "Description D"},
	}

	for _, task := range tasksToCreate {
		input := &db.Task{
			ID:          task.id,
			Title:       task.title,
			Actor:       task.actor,
			Milestone:   task.milestone,
			Description: task.description,
			Status:      "todo",
		}
		err := cfg.DB.CreateTask(input)
		if err != nil {
			t.Fatalf("failed to create task %s: %v", task.id, err)
		}

		if task.status != "todo" {
			updateInput := &service.UpdateTaskInput{
				ID:     task.id,
				Status: task.status,
			}
			_, err = service.UpdateTask(cfg.DB, updateInput)
			if err != nil {
				t.Fatalf("failed to update task %s status: %v", task.id, err)
			}
		}
	}

	// Test sort by title
	tasks, err := cfg.DB.ListTasks(db.TaskFilter{SortBy: "title"})
	if err != nil {
		t.Fatalf("ListTasks sort by title failed: %v", err)
	}
	if len(tasks) != 4 {
		t.Fatalf("expected 4 tasks, got %d", len(tasks))
	}
	if tasks[0].Title != "Alpha Task" {
		t.Errorf("expected first task title 'Alpha Task', got '%s'", tasks[0].Title)
	}
	if tasks[3].Title != "Gamma Task" {
		t.Errorf("expected last task title 'Gamma Task', got '%s'", tasks[3].Title)
	}

	// Test sort by actor
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{SortBy: "actor"})
	if err != nil {
		t.Fatalf("ListTasks sort by actor failed: %v", err)
	}
	if tasks[0].Actor != "alice" {
		t.Errorf("expected first task actor 'alice', got '%s'", tasks[0].Actor)
	}

	// Test sort by status
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{SortBy: "status"})
	if err != nil {
		t.Fatalf("ListTasks sort by status failed: %v", err)
	}
	if len(tasks) != 4 {
		t.Fatalf("expected 4 tasks, got %d", len(tasks))
	}

	// Test sort by milestone
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{SortBy: "milestone"})
	if err != nil {
		t.Fatalf("ListTasks sort by milestone failed: %v", err)
	}
	if len(tasks) != 4 {
		t.Fatalf("expected 4 tasks, got %d", len(tasks))
	}

	// Test sort by id
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{SortBy: "id"})
	if err != nil {
		t.Fatalf("ListTasks sort by id failed: %v", err)
	}
	if tasks[0].ID != "sort-001" {
		t.Errorf("expected first task id 'sort-001', got '%s'", tasks[0].ID)
	}
	if tasks[3].ID != "sort-004" {
		t.Errorf("expected last task id 'sort-004', got '%s'", tasks[3].ID)
	}

	// Test sort by description
	tasks, err = cfg.DB.ListTasks(db.TaskFilter{SortBy: "description"})
	if err != nil {
		t.Fatalf("ListTasks sort by description failed: %v", err)
	}
	if len(tasks) != 4 {
		t.Fatalf("expected 4 tasks, got %d", len(tasks))
	}
}

// TestUnblockNonExistentTask tests unblocking a non-existent task returns an error
func TestUnblockNonExistentTask(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Attempt to unblock a task that does not exist
	_, err := service.UnblockTask(cfg.DB, &service.UnblockTaskInput{ID: "non-existent-task-id"})
	if err == nil {
		t.Fatal("expected error for unblocking non-existent task")
	}

	// Assert that the error is a ResourceNotFoundError with RESOURCE_NOT_FOUND code
	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("expected CLIError for non-existent task, got: %v", err)
	}
	if cliErr.Code != clierr.ErrResourceNotFound {
		t.Errorf("expected RESOURCE_NOT_FOUND error code, got: %v", cliErr.Code)
	}
	if !strings.Contains(cliErr.Message, "non-existent-task-id") {
		t.Errorf("expected error message to contain task ID, got: %v", cliErr.Message)
	}
}

// TestLeaseLifecycleIntegration exercises start, touch, a controlled-clock
// reset, and a re-claim under a new owner.
func TestLeaseLifecycleIntegration(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// Step 2: create a todo task.
	if err := cfg.DB.CreateTask(&db.Task{
		ID:          "lease-life",
		Title:       "Lease Life",
		Description: "d",
		Status:      "todo",
	}); err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}

	// Step 3: start by agent:a.
	started, err := service.StartTask(cfg.DB, &service.StartTaskInput{
		ID:           "lease-life",
		Actor:        "agent:a",
		LeaseMinutes: 30,
	})
	if err != nil {
		t.Fatalf("StartTask by agent:a failed: %v", err)
	}
	if started.Status != "in_progress" {
		t.Errorf("after start status = %q, want in_progress", started.Status)
	}
	if started.Actor != "agent:a" {
		t.Errorf("after start actor = %q, want agent:a", started.Actor)
	}
	if started.LeaseUntil == nil {
		t.Fatal("after start LeaseUntil is nil, want non-nil")
	}
	startLease := *started.LeaseUntil

	// Step 4: touch by agent:a extends the lease.
	touched, err := service.TouchTask(cfg.DB, &service.TouchTaskInput{
		ID:           "lease-life",
		Actor:        "agent:a",
		LeaseMinutes: 60,
	})
	if err != nil {
		t.Fatalf("TouchTask by agent:a failed: %v", err)
	}
	if touched.LeaseUntil == nil {
		t.Fatal("after touch LeaseUntil is nil, want non-nil")
	}
	if !touched.LeaseUntil.After(startLease) {
		t.Errorf("touch lease %v not later than start lease %v", touched.LeaseUntil, startLease)
	}

	// Step 5: controlled-clock reset. The live 60-minute lease is <= future,
	// so exactly one task must be reset.
	future := time.Now().UTC().Add(24 * time.Hour)
	results, err := cfg.DB.ResetTimedOutTasks(future, future.Add(-30*time.Minute))
	if err != nil {
		t.Fatalf("ResetTimedOutTasks failed: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("ResetTimedOutTasks returned %d results, want 1", len(results))
	}
	resetVersion := results[0].Version
	if results[0].ID != "lease-life" {
		t.Errorf("reset ID = %q, want lease-life", results[0].ID)
	}
	if results[0].PreviousOwner != "agent:a" {
		t.Errorf("reset PreviousOwner = %q, want agent:a", results[0].PreviousOwner)
	}
	if results[0].PreviousStatus != "in_progress" {
		t.Errorf("reset PreviousStatus = %q, want in_progress", results[0].PreviousStatus)
	}
	if results[0].Status != "todo" {
		t.Errorf("reset Status = %q, want todo", results[0].Status)
	}
	if results[0].LeaseUntil != nil {
		t.Errorf("reset LeaseUntil = %v, want nil", results[0].LeaseUntil)
	}

	// A reset keeps the owner.
	resetRow, err := cfg.DB.ReadTask("lease-life")
	if err != nil {
		t.Fatalf("ReadTask after reset failed: %v", err)
	}
	if resetRow.Actor != "agent:a" {
		t.Errorf("after reset actor = %q, want agent:a", resetRow.Actor)
	}

	// Step 6: a second start by agent:b succeeds with a higher version.
	restarted, err := service.StartTask(cfg.DB, &service.StartTaskInput{
		ID:    "lease-life",
		Actor: "agent:b",
	})
	if err != nil {
		t.Fatalf("StartTask by agent:b failed: %v", err)
	}
	if restarted.Status != "in_progress" {
		t.Errorf("after restart status = %q, want in_progress", restarted.Status)
	}
	if restarted.Actor != "agent:b" {
		t.Errorf("after restart actor = %q, want agent:b", restarted.Actor)
	}
	if restarted.LeaseUntil == nil {
		t.Error("after restart LeaseUntil is nil, want non-nil")
	}
	if restarted.Version <= resetVersion {
		t.Errorf("after restart version = %d, want > reset version %d", restarted.Version, resetVersion)
	}
}

// TestRestoreLifecycleIntegration exercises soft delete and restore: the live
// row disappears, the snapshot carries a deleted_on stamp, restore returns the
// stored data with a bumped version and no lease, and the snapshot is gone.
func TestRestoreLifecycleIntegration(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	if err := cfg.DB.CreateTask(&db.Task{
		ID:          "restore-life",
		Title:       "Restore lifecycle",
		Description: "d",
		Milestone:   "m1",
		Status:      "todo",
		Actor:       "agent:i",
	}); err != nil {
		t.Fatalf("CreateTask failed: %v", err)
	}

	if _, err := cfg.DB.SoftDeleteTask("restore-life"); err != nil {
		t.Fatalf("SoftDeleteTask failed: %v", err)
	}

	if _, err := cfg.DB.ReadTask("restore-life"); err == nil {
		t.Fatal("ReadTask after delete succeeded, want error")
	}

	snapshots, err := cfg.DB.ListDeletedTasks(db.TaskFilter{ID: "restore-life"})
	if err != nil {
		t.Fatalf("ListDeletedTasks failed: %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("ListDeletedTasks returned %d snapshots, want 1", len(snapshots))
	}
	snapshot := snapshots[0]
	if snapshot.DeletedOn.IsZero() {
		t.Error("snapshot DeletedOn is zero, want a timestamp")
	}

	restored, err := cfg.DB.RestoreTask("restore-life")
	if err != nil {
		t.Fatalf("RestoreTask failed: %v", err)
	}
	if restored.Status != "todo" {
		t.Errorf("restored status = %q, want todo", restored.Status)
	}
	if restored.Version != snapshot.Version+1 {
		t.Errorf("restored version = %d, want %d", restored.Version, snapshot.Version+1)
	}
	if restored.LeaseUntil != nil {
		t.Errorf("restored LeaseUntil = %v, want nil", restored.LeaseUntil)
	}

	live, err := cfg.DB.ReadTask("restore-life")
	if err != nil {
		t.Fatalf("ReadTask after restore failed: %v", err)
	}
	if live.Title != "Restore lifecycle" {
		t.Errorf("restored title = %q, want Restore lifecycle", live.Title)
	}
	if live.Description != "d" {
		t.Errorf("restored description = %q, want d", live.Description)
	}
	if live.Milestone != "m1" {
		t.Errorf("restored milestone = %q, want m1", live.Milestone)
	}
	if live.Actor != "agent:i" {
		t.Errorf("restored actor = %q, want agent:i", live.Actor)
	}

	remaining, err := cfg.DB.ListDeletedTasks(db.TaskFilter{ID: "restore-life"})
	if err != nil {
		t.Fatalf("ListDeletedTasks after restore failed: %v", err)
	}
	if len(remaining) != 0 {
		t.Errorf("ListDeletedTasks after restore returned %d snapshots, want 0", len(remaining))
	}
}
