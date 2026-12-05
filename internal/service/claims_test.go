package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

// TestMapDBError_Table checks that each database claim error maps onto the
// exact CLI error code, message, and payload.
func TestMapDBError_Table(t *testing.T) {
	tests := []struct {
		name         string
		dbErr        error
		wantCode     clierr.ErrorCode
		wantMessage  string
		wantTask     map[string]interface{}
		wantConflict map[string]interface{}
	}{
		{
			name:        "not found",
			dbErr:       &db.TaskNotFoundError{ID: "t1"},
			wantCode:    clierr.ErrResourceNotFound,
			wantMessage: "No task found with id 't1'",
		},
		{
			name:        "version conflict",
			dbErr:       &db.VersionConflictError{ID: "t1", Expected: 2, Current: 3},
			wantCode:    clierr.ErrResourceConflict,
			wantMessage: "Task t1 changed since it was read (expected version 2, current version 3).",
			wantConflict: map[string]interface{}{
				"reason":           "version_mismatch",
				"id":               "t1",
				"expected_version": int64(2),
				"current_version":  int64(3),
			},
		},
		{
			name:        "status error start",
			dbErr:       &db.TaskStatusError{ID: "t1", Status: "done", Actor: "alice", Allowed: []string{"todo"}},
			wantCode:    clierr.ErrInvalidStatusTransition,
			wantMessage: "Task t1 is in 'done' status and cannot be started. Only tasks in 'todo' status can be started.",
			wantTask: map[string]interface{}{
				"id":               "t1",
				"current_status":   "done",
				"actor":            "alice",
				"allowed_statuses": []string{"todo"},
			},
		},
		{
			name:        "status error touch",
			dbErr:       &db.TaskStatusError{ID: "t1", Status: "todo", Actor: "", Allowed: []string{"in_progress"}},
			wantCode:    clierr.ErrInvalidStatusTransition,
			wantMessage: "Task t1 is in 'todo' status and cannot be touched. Only tasks in 'in_progress' status can be touched.",
			wantTask: map[string]interface{}{
				"id":               "t1",
				"current_status":   "todo",
				"actor":            "",
				"allowed_statuses": []string{"in_progress"},
			},
		},
		{
			name:        "status error block",
			dbErr:       &db.TaskStatusError{ID: "t1", Status: "done", Actor: "alice", Allowed: []string{"todo", "in_progress"}},
			wantCode:    clierr.ErrInvalidStatusTransition,
			wantMessage: "Task t1 is in 'done' status and cannot be blocked. Only tasks in 'todo' or 'in_progress' status can be blocked.",
			wantTask: map[string]interface{}{
				"id":               "t1",
				"current_status":   "done",
				"actor":            "alice",
				"allowed_statuses": []string{"todo", "in_progress"},
			},
		},
		{
			name:        "task not blocked",
			dbErr:       &db.TaskNotBlockedError{ID: "t1", Status: "todo"},
			wantCode:    clierr.ErrInvalidStatusTransition,
			wantMessage: "Task t1 is in 'todo' status and cannot be unblocked. Only tasks in 'blocked' status can be unblocked.",
			wantTask: map[string]interface{}{
				"id":               "t1",
				"current_status":   "todo",
				"actor":            "",
				"allowed_statuses": []string{"blocked"},
			},
		},
		{
			name:        "task already exists",
			dbErr:       &db.TaskAlreadyExistsError{ID: "t1"},
			wantCode:    clierr.ErrResourceConflict,
			wantMessage: "Task t1 already exists.",
			wantConflict: map[string]interface{}{
				"reason": "id_in_use",
				"id":     "t1",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mapped := mapDBError(tt.dbErr)

			var cliErr *clierr.CLIError
			if !errors.As(mapped, &cliErr) {
				t.Fatalf("mapDBError() = %T (%v), want *clierr.CLIError", mapped, mapped)
			}
			if cliErr.Code != tt.wantCode {
				t.Errorf("code = %q, want %q", cliErr.Code, tt.wantCode)
			}
			if cliErr.Message != tt.wantMessage {
				t.Errorf("message = %q, want %q", cliErr.Message, tt.wantMessage)
			}
			if !reflect.DeepEqual(cliErr.Task, tt.wantTask) {
				t.Errorf("task = %#v, want %#v", cliErr.Task, tt.wantTask)
			}
			if !reflect.DeepEqual(cliErr.Conflict, tt.wantConflict) {
				t.Errorf("conflict = %#v, want %#v", cliErr.Conflict, tt.wantConflict)
			}
		})
	}

	t.Run("passthrough", func(t *testing.T) {
		sentinel := errors.New("boom")
		if got := mapDBError(sentinel); got != sentinel {
			t.Errorf("mapDBError(sentinel) = %v, want the same error identity", got)
		}
	})
}

// TestStartTask_Validation checks the service-layer validation rules and the
// claim success path.
func TestStartTask_Validation(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	asCLIError := func(t *testing.T, err error) *clierr.CLIError {
		t.Helper()
		var cliErr *clierr.CLIError
		if !errors.As(err, &cliErr) {
			t.Fatalf("error = %T (%v), want *clierr.CLIError", err, err)
		}
		return cliErr
	}

	t.Run("nil input", func(t *testing.T) {
		_, err := StartTask(database, nil)
		if got := asCLIError(t, err).Code; got != clierr.ErrMissingArgument {
			t.Errorf("code = %q, want %q", got, clierr.ErrMissingArgument)
		}
	})

	t.Run("empty id", func(t *testing.T) {
		_, err := StartTask(database, &StartTaskInput{ID: "  ", Actor: "agent:a"})
		if got := asCLIError(t, err).Code; got != clierr.ErrMissingArgument {
			t.Errorf("code = %q, want %q", got, clierr.ErrMissingArgument)
		}
	})

	t.Run("empty actor", func(t *testing.T) {
		_, err := StartTask(database, &StartTaskInput{ID: "t-empty-actor", Actor: ""})
		if got := asCLIError(t, err).Code; got != clierr.ErrMissingArgument {
			t.Errorf("code = %q, want %q", got, clierr.ErrMissingArgument)
		}
	})

	t.Run("blank actor", func(t *testing.T) {
		_, err := StartTask(database, &StartTaskInput{ID: "t-blank-actor", Actor: "   "})
		if got := asCLIError(t, err).Code; got != clierr.ErrMissingArgument {
			t.Errorf("code = %q, want %q", got, clierr.ErrMissingArgument)
		}
	})

	t.Run("actor too long", func(t *testing.T) {
		_, err := StartTask(database, &StartTaskInput{ID: "t-long-actor", Actor: strings.Repeat("a", 201)})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrInvalidArgument {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
		}
		if _, ok := cliErr.InvalidParams["actor"]; !ok {
			t.Errorf("invalid_params = %#v, want an 'actor' entry", cliErr.InvalidParams)
		}
	})

	t.Run("lease minutes below range", func(t *testing.T) {
		_, err := StartTask(database, &StartTaskInput{ID: "t-lease-low", Actor: "agent:a", LeaseMinutes: -1})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrInvalidArgument {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
		}
		if got := cliErr.InvalidParams["lease_minutes"]; !reflect.DeepEqual(got, -1) {
			t.Errorf("lease_minutes = %#v (%T), want -1 (int)", got, got)
		}
	})

	t.Run("lease minutes above range", func(t *testing.T) {
		_, err := StartTask(database, &StartTaskInput{ID: "t-lease-high", Actor: "agent:a", LeaseMinutes: 1441})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrInvalidArgument {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
		}
		if got := cliErr.InvalidParams["lease_minutes"]; !reflect.DeepEqual(got, 1441) {
			t.Errorf("lease_minutes = %#v (%T), want 1441 (int)", got, got)
		}
	})

	t.Run("negative expected version", func(t *testing.T) {
		negative := int64(-1)
		_, err := StartTask(database, &StartTaskInput{ID: "t-neg-version", Actor: "agent:a", ExpectedVersion: &negative})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrInvalidArgument {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
		}
		if got := cliErr.InvalidParams["expected_version"]; !reflect.DeepEqual(got, int64(-1)) {
			t.Errorf("expected_version = %#v (%T), want -1 (int64)", got, got)
		}
	})

	t.Run("lease minutes default", func(t *testing.T) {
		if err := database.CreateTask(&db.Task{ID: "t-lease-default", Title: "Lease Default", Status: "todo"}); err != nil {
			t.Fatalf("failed to create task: %v", err)
		}

		start := time.Now()
		task, err := StartTask(database, &StartTaskInput{ID: "t-lease-default", Actor: "agent:a", LeaseMinutes: 0})
		if err != nil {
			t.Fatalf("StartTask() error = %v", err)
		}
		if task.LeaseUntil == nil {
			t.Fatal("lease_until = nil, want the default lease")
		}
		lower := start.Add(29 * time.Minute)
		upper := time.Now().Add(31 * time.Minute)
		if task.LeaseUntil.Before(lower) || task.LeaseUntil.After(upper) {
			t.Errorf("lease_until = %v, want between %v and %v", task.LeaseUntil, lower, upper)
		}
	})

	t.Run("success trims actor", func(t *testing.T) {
		if err := database.CreateTask(&db.Task{ID: "t-trim-actor", Title: "Trim Actor", Status: "todo"}); err != nil {
			t.Fatalf("failed to create task: %v", err)
		}

		task, err := StartTask(database, &StartTaskInput{ID: "t-trim-actor", Actor: " agent:a "})
		if err != nil {
			t.Fatalf("StartTask() error = %v", err)
		}
		if task.Actor != "agent:a" {
			t.Errorf("actor = %q, want %q", task.Actor, "agent:a")
		}
		if task.Status != "in_progress" {
			t.Errorf("status = %q, want %q", task.Status, "in_progress")
		}

		stored, err := database.ReadTask("t-trim-actor")
		if err != nil {
			t.Fatalf("failed to read task: %v", err)
		}
		if stored.Actor != "agent:a" {
			t.Errorf("stored actor = %q, want %q", stored.Actor, "agent:a")
		}
		if stored.Status != "in_progress" {
			t.Errorf("stored status = %q, want %q", stored.Status, "in_progress")
		}
	})
}

// TestTouchTask_Validation checks the service-layer validation rules for a lease
// extension. It mirrors TestStartTask_Validation.
func TestTouchTask_Validation(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	asCLIError := func(t *testing.T, err error) *clierr.CLIError {
		t.Helper()
		var cliErr *clierr.CLIError
		if !errors.As(err, &cliErr) {
			t.Fatalf("error = %T (%v), want *clierr.CLIError", err, err)
		}
		return cliErr
	}

	t.Run("nil input", func(t *testing.T) {
		_, err := TouchTask(database, nil)
		if got := asCLIError(t, err).Code; got != clierr.ErrMissingArgument {
			t.Errorf("code = %q, want %q", got, clierr.ErrMissingArgument)
		}
	})

	t.Run("empty id", func(t *testing.T) {
		_, err := TouchTask(database, &TouchTaskInput{ID: "  ", Actor: "agent:a"})
		if got := asCLIError(t, err).Code; got != clierr.ErrMissingArgument {
			t.Errorf("code = %q, want %q", got, clierr.ErrMissingArgument)
		}
	})

	t.Run("empty actor", func(t *testing.T) {
		_, err := TouchTask(database, &TouchTaskInput{ID: "t-empty-actor", Actor: ""})
		if got := asCLIError(t, err).Code; got != clierr.ErrMissingArgument {
			t.Errorf("code = %q, want %q", got, clierr.ErrMissingArgument)
		}
	})

	t.Run("blank actor", func(t *testing.T) {
		_, err := TouchTask(database, &TouchTaskInput{ID: "t-blank-actor", Actor: "   "})
		if got := asCLIError(t, err).Code; got != clierr.ErrMissingArgument {
			t.Errorf("code = %q, want %q", got, clierr.ErrMissingArgument)
		}
	})

	t.Run("actor too long", func(t *testing.T) {
		_, err := TouchTask(database, &TouchTaskInput{ID: "t-long-actor", Actor: strings.Repeat("a", 201)})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrInvalidArgument {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
		}
		if _, ok := cliErr.InvalidParams["actor"]; !ok {
			t.Errorf("invalid_params = %#v, want an 'actor' entry", cliErr.InvalidParams)
		}
	})

	t.Run("lease minutes below range", func(t *testing.T) {
		_, err := TouchTask(database, &TouchTaskInput{ID: "t-lease-low", Actor: "agent:a", LeaseMinutes: -1})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrInvalidArgument {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
		}
		if got := cliErr.InvalidParams["lease_minutes"]; !reflect.DeepEqual(got, -1) {
			t.Errorf("lease_minutes = %#v (%T), want -1 (int)", got, got)
		}
	})

	t.Run("lease minutes above range", func(t *testing.T) {
		_, err := TouchTask(database, &TouchTaskInput{ID: "t-lease-high", Actor: "agent:a", LeaseMinutes: 1441})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrInvalidArgument {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
		}
		if got := cliErr.InvalidParams["lease_minutes"]; !reflect.DeepEqual(got, 1441) {
			t.Errorf("lease_minutes = %#v (%T), want 1441 (int)", got, got)
		}
	})

	t.Run("negative expected version", func(t *testing.T) {
		negative := int64(-1)
		_, err := TouchTask(database, &TouchTaskInput{ID: "t-neg-version", Actor: "agent:a", ExpectedVersion: &negative})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrInvalidArgument {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrInvalidArgument)
		}
		if got := cliErr.InvalidParams["expected_version"]; !reflect.DeepEqual(got, int64(-1)) {
			t.Errorf("expected_version = %#v (%T), want -1 (int64)", got, got)
		}
	})
}

// TestTouchTask_LeaseConflictPayloads checks the exact RESOURCE_CONFLICT message
// and conflict map for an owner mismatch and for an expired lease.
func TestTouchTask_LeaseConflictPayloads(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	asCLIError := func(t *testing.T, err error) *clierr.CLIError {
		t.Helper()
		var cliErr *clierr.CLIError
		if !errors.As(err, &cliErr) {
			t.Fatalf("error = %T (%v), want *clierr.CLIError", err, err)
		}
		return cliErr
	}

	if err := database.CreateTask(&db.Task{ID: "t-touch", Title: "Touch", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	started, err := database.StartTask("t-touch", "agent:a", time.Now().UTC().Add(30*time.Minute), nil)
	if err != nil {
		t.Fatalf("database.StartTask() error = %v", err)
	}
	if started.LeaseUntil == nil {
		t.Fatal("started lease_until = nil, want a lease")
	}
	wantLeaseUntil := started.LeaseUntil.UTC().Format(time.RFC3339)

	t.Run("owner mismatch", func(t *testing.T) {
		_, err := TouchTask(database, &TouchTaskInput{ID: "t-touch", Actor: "agent:b"})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrResourceConflict {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrResourceConflict)
		}
		wantMessage := "Task t-touch is leased by agent:a; only the lease owner can extend it."
		if cliErr.Message != wantMessage {
			t.Errorf("message = %q, want %q", cliErr.Message, wantMessage)
		}
		wantConflict := map[string]interface{}{
			"reason":        "owner_mismatch",
			"id":            "t-touch",
			"current_actor": "agent:a",
			"lease_until":   wantLeaseUntil,
		}
		if !reflect.DeepEqual(cliErr.Conflict, wantConflict) {
			t.Errorf("conflict = %#v, want %#v", cliErr.Conflict, wantConflict)
		}
	})

	t.Run("expired lease", func(t *testing.T) {
		if err := database.CreateTask(&db.Task{ID: "t-unleased", Title: "Unleased", Status: "in_progress", Actor: "agent:a"}); err != nil {
			t.Fatalf("failed to create task: %v", err)
		}

		_, err := TouchTask(database, &TouchTaskInput{ID: "t-unleased", Actor: "agent:a"})
		cliErr := asCLIError(t, err)
		if cliErr.Code != clierr.ErrResourceConflict {
			t.Errorf("code = %q, want %q", cliErr.Code, clierr.ErrResourceConflict)
		}
		wantMessage := "Task t-unleased has an expired lease; reset it and start again."
		if cliErr.Message != wantMessage {
			t.Errorf("message = %q, want %q", cliErr.Message, wantMessage)
		}
		wantConflict := map[string]interface{}{
			"reason":        "lease_expired",
			"id":            "t-unleased",
			"current_actor": "agent:a",
			"lease_until":   nil,
		}
		if !reflect.DeepEqual(cliErr.Conflict, wantConflict) {
			t.Errorf("conflict = %#v, want %#v", cliErr.Conflict, wantConflict)
		}
	})
}

// TestTouchTask_Success checks that a lease extension trims the actor, keeps the
// status, moves the lease deadline forward, and bumps the version.
func TestTouchTask_Success(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	const id = "t-touch-success"
	if err := database.CreateTask(&db.Task{ID: id, Title: "Touch Success", Status: "todo"}); err != nil {
		t.Fatalf("failed to create task: %v", err)
	}
	if _, err := database.StartTask(id, "agent:a", time.Now().UTC().Add(5*time.Minute), nil); err != nil {
		t.Fatalf("database.StartTask() error = %v", err)
	}

	before, err := database.ReadTask(id)
	if err != nil {
		t.Fatalf("failed to read task: %v", err)
	}
	if before.LeaseUntil == nil {
		t.Fatal("lease_until before touch = nil, want a lease")
	}

	task, err := TouchTask(database, &TouchTaskInput{ID: id, Actor: " agent:a ", LeaseMinutes: 0})
	if err != nil {
		t.Fatalf("TouchTask() error = %v", err)
	}
	if task.Actor != "agent:a" {
		t.Errorf("actor = %q, want %q", task.Actor, "agent:a")
	}
	if task.Status != "in_progress" {
		t.Errorf("status = %q, want %q", task.Status, "in_progress")
	}
	if task.LeaseUntil == nil {
		t.Fatal("lease_until = nil, want the extended lease")
	}
	if !task.LeaseUntil.After(*before.LeaseUntil) {
		t.Errorf("lease_until = %v, want later than %v", task.LeaseUntil, before.LeaseUntil)
	}
	if task.Version != before.Version+1 {
		t.Errorf("version = %d, want %d", task.Version, before.Version+1)
	}
}

// TestResetTimedOut_LeaseAware checks that the reaper resets only the task with
// an expired lease and leaves a live lease in place.
func TestResetTimedOut_LeaseAware(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	for _, id := range []string{"expired", "live"} {
		if err := database.CreateTask(&db.Task{ID: id, Title: id, Status: "todo"}); err != nil {
			t.Fatalf("failed to create task %q: %v", id, err)
		}
	}
	if _, err := database.StartTask("expired", "agent:a", time.Now().UTC().Add(-time.Hour), nil); err != nil {
		t.Fatalf("database.StartTask(expired) error = %v", err)
	}
	if _, err := database.StartTask("live", "agent:b", time.Now().UTC().Add(time.Hour), nil); err != nil {
		t.Fatalf("database.StartTask(live) error = %v", err)
	}

	results, err := ResetTimedOut(database, 30)
	if err != nil {
		t.Fatalf("ResetTimedOut() error = %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("ResetTimedOut() returned %d results, want 1: %#v", len(results), results)
	}
	if results[0].ID != "expired" {
		t.Errorf("reset id = %q, want %q", results[0].ID, "expired")
	}
	if results[0].PreviousOwner != "agent:a" {
		t.Errorf("previous owner = %q, want %q", results[0].PreviousOwner, "agent:a")
	}
	if results[0].Status != "todo" {
		t.Errorf("reset status = %q, want %q", results[0].Status, "todo")
	}

	live, err := database.ReadTask("live")
	if err != nil {
		t.Fatalf("failed to read live task: %v", err)
	}
	if live.Status != "in_progress" {
		t.Errorf("live status = %q, want %q", live.Status, "in_progress")
	}
	if live.LeaseUntil == nil {
		t.Error("live lease_until = nil, want the live lease")
	}
}
