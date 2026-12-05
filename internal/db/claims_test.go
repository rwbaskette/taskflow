package db

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestStartTask_OnlyTodo(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	t.Run("todo task is claimed", func(t *testing.T) {
		if err := database.CreateTask(&Task{ID: "t-todo", Title: "Todo", Status: "todo"}); err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		task, err := database.StartTask("t-todo", "agent:a", time.Now().UTC().Add(30*time.Minute), nil)
		if err != nil {
			t.Fatalf("StartTask: %v", err)
		}
		if task.Status != "in_progress" {
			t.Errorf("status = %q, want %q", task.Status, "in_progress")
		}
	})

	for _, stored := range []string{"in_progress", "blocked", "done"} {
		t.Run("stored "+stored, func(t *testing.T) {
			id := "t-" + stored
			if err := database.CreateTask(&Task{ID: id, Title: "Stored", Status: stored, Actor: "agent:owner"}); err != nil {
				t.Fatalf("CreateTask: %v", err)
			}
			_, err := database.StartTask(id, "agent:a", time.Now().UTC().Add(30*time.Minute), nil)
			var target *TaskStatusError
			if !errors.As(err, &target) {
				t.Fatalf("error = %v, want *TaskStatusError", err)
			}
			if target.Status != stored {
				t.Errorf("status = %q, want %q", target.Status, stored)
			}
			if target.Actor != "agent:owner" {
				t.Errorf("actor = %q, want %q", target.Actor, "agent:owner")
			}
			if len(target.Allowed) != 1 || target.Allowed[0] != "todo" {
				t.Errorf("allowed = %v, want [todo]", target.Allowed)
			}
		})
	}

	t.Run("missing task", func(t *testing.T) {
		_, err := database.StartTask("does-not-exist", "agent:a", time.Now().UTC().Add(30*time.Minute), nil)
		var target *TaskNotFoundError
		if !errors.As(err, &target) {
			t.Fatalf("error = %v, want *TaskNotFoundError", err)
		}
	})
}

func TestStartTask_ConcurrentClaimSingleWinner(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "claims.db")

	first, err := NewDB(dbPath)
	if err != nil {
		t.Fatalf("NewDB first: %v", err)
	}
	defer first.Close()

	second, err := NewDB(dbPath)
	if err != nil {
		t.Fatalf("NewDB second: %v", err)
	}
	defer second.Close()

	if err := first.CreateTask(&Task{ID: "race", Title: "Race", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	dbs := []*DB{first, second}
	const workers = 16
	results := make([]error, workers)
	actors := make([]string, workers)

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(idx int) {
			defer wg.Done()
			actor := fmt.Sprintf("agent:%d", idx)
			actors[idx] = actor
			_, results[idx] = dbs[idx%2].StartTask("race", actor, time.Now().UTC().Add(30*time.Minute), nil)
		}(i)
	}
	wg.Wait()

	winner := -1
	successes := 0
	losers := 0
	for i, err := range results {
		if err == nil {
			successes++
			winner = i
		}
	}

	for i, err := range results {
		if err == nil {
			continue
		}
		var target *TaskStatusError
		if !errors.As(err, &target) {
			t.Errorf("goroutine %d error = %v, want *TaskStatusError", i, err)
			continue
		}
		losers++
		if winner >= 0 && target.Actor != actors[winner] {
			t.Errorf("goroutine %d status actor = %q, want winning actor %q", i, target.Actor, actors[winner])
		}
		if target.Status != "in_progress" {
			t.Errorf("goroutine %d status = %q, want %q", i, target.Status, "in_progress")
		}
		if len(target.Allowed) != 1 || target.Allowed[0] != "todo" {
			t.Errorf("goroutine %d allowed = %v, want [todo]", i, target.Allowed)
		}
	}

	if successes != 1 {
		t.Errorf("successes = %d, want 1", successes)
	}
	if losers != workers-1 {
		t.Errorf("TaskStatusError count = %d, want %d", losers, workers-1)
	}
}

func TestStartTask_ExpectedVersionConflict(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{ID: "ver", Title: "Ver", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	task, err := database.ReadTask("ver")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if err := database.UpdateTask(task, nil); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}

	stale := int64(0)
	_, err = database.StartTask("ver", "agent:a", time.Now().UTC().Add(30*time.Minute), &stale)
	var conflict *VersionConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error = %v, want *VersionConflictError", err)
	}
	if conflict.Expected != 0 {
		t.Errorf("expected = %d, want 0", conflict.Expected)
	}
	if conflict.Current != 1 {
		t.Errorf("current = %d, want 1", conflict.Current)
	}
}

func TestStartTask_SetsLeaseAndBumpsVersion(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{ID: "lease", Title: "Lease", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	before := time.Now().UTC()
	leaseUntil := before.Add(45 * time.Minute)
	task, err := database.StartTask("lease", "agent:a", leaseUntil, nil)
	if err != nil {
		t.Fatalf("StartTask: %v", err)
	}
	if task.Status != "in_progress" {
		t.Errorf("status = %q, want %q", task.Status, "in_progress")
	}
	if task.Actor != "agent:a" {
		t.Errorf("actor = %q, want %q", task.Actor, "agent:a")
	}
	if task.LeaseUntil == nil {
		t.Fatal("lease_until = nil, want non-nil")
	}
	if task.LeaseUntil.Before(before) {
		t.Errorf("lease_until = %v, want not before %v", task.LeaseUntil, before)
	}
	if task.Version != 1 {
		t.Errorf("version = %d, want 1", task.Version)
	}

	stored, err := database.ReadTask("lease")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if stored.Status != "in_progress" {
		t.Errorf("stored status = %q, want %q", stored.Status, "in_progress")
	}
	if stored.Actor != "agent:a" {
		t.Errorf("stored actor = %q, want %q", stored.Actor, "agent:a")
	}
	if stored.LeaseUntil == nil {
		t.Fatal("stored lease_until = nil, want non-nil")
	}
	if stored.Version != 1 {
		t.Errorf("stored version = %d, want 1", stored.Version)
	}
}

func TestTouchTask_OwnerOnly(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{ID: "touch-owner", Title: "Touch Owner", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	started, err := database.StartTask("touch-owner", "agent:a", time.Now().UTC().Add(30*time.Minute), nil)
	if err != nil {
		t.Fatalf("StartTask: %v", err)
	}

	touched, err := database.TouchTask("touch-owner", "agent:a", time.Now().UTC().Add(90*time.Minute), nil)
	if err != nil {
		t.Fatalf("TouchTask same owner: %v", err)
	}
	if touched.Status != "in_progress" {
		t.Errorf("status = %q, want %q", touched.Status, "in_progress")
	}
	if touched.Actor != "agent:a" {
		t.Errorf("actor = %q, want %q", touched.Actor, "agent:a")
	}
	if touched.LeaseUntil == nil {
		t.Fatal("lease_until = nil, want non-nil")
	}
	if touched.Version != started.Version+1 {
		t.Errorf("version = %d, want %d", touched.Version, started.Version+1)
	}

	_, err = database.TouchTask("touch-owner", "agent:b", time.Now().UTC().Add(120*time.Minute), nil)
	var conflict *LeaseConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error = %v, want *LeaseConflictError", err)
	}
	if conflict.Reason != "owner_mismatch" {
		t.Errorf("reason = %q, want %q", conflict.Reason, "owner_mismatch")
	}
	if conflict.Actor != "agent:a" {
		t.Errorf("actor = %q, want %q", conflict.Actor, "agent:a")
	}
	if conflict.LeaseUntil == nil {
		t.Fatal("lease_until = nil, want non-nil")
	}
}

func TestTouchTask_ExpiredLease(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	future := time.Now().UTC().Add(time.Hour)

	if err := database.CreateTask(&Task{ID: "touch-nil-lease", Title: "Nil Lease", Status: "in_progress", Actor: "agent:a"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	_, err := database.TouchTask("touch-nil-lease", "agent:a", future, nil)
	var conflict *LeaseConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("nil lease error = %v, want *LeaseConflictError", err)
	}
	if conflict.Reason != "lease_expired" {
		t.Errorf("nil lease reason = %q, want %q", conflict.Reason, "lease_expired")
	}
	if conflict.LeaseUntil != nil {
		t.Errorf("nil lease lease_until = %v, want nil", conflict.LeaseUntil)
	}

	if err := database.CreateTask(&Task{ID: "touch-expired-lease", Title: "Expired Lease", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.StartTask("touch-expired-lease", "agent:a", time.Now().UTC().Add(-1*time.Hour), nil); err != nil {
		t.Fatalf("StartTask: %v", err)
	}
	_, err = database.TouchTask("touch-expired-lease", "agent:a", future, nil)
	conflict = nil
	if !errors.As(err, &conflict) {
		t.Fatalf("expired lease error = %v, want *LeaseConflictError", err)
	}
	if conflict.Reason != "lease_expired" {
		t.Errorf("expired lease reason = %q, want %q", conflict.Reason, "lease_expired")
	}
	if conflict.LeaseUntil == nil {
		t.Fatal("expired lease lease_until = nil, want non-nil")
	}
}

func TestTouchTask_WrongStatus(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	future := time.Now().UTC().Add(time.Hour)

	if err := database.CreateTask(&Task{ID: "touch-todo", Title: "Todo", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	_, err := database.TouchTask("touch-todo", "agent:a", future, nil)
	var statusErr *TaskStatusError
	if !errors.As(err, &statusErr) {
		t.Fatalf("todo error = %v, want *TaskStatusError", err)
	}
	if statusErr.Status != "todo" {
		t.Errorf("todo status = %q, want %q", statusErr.Status, "todo")
	}
	if len(statusErr.Allowed) != 1 || statusErr.Allowed[0] != "in_progress" {
		t.Errorf("todo allowed = %v, want [in_progress]", statusErr.Allowed)
	}

	if err := database.CreateTask(&Task{ID: "touch-done", Title: "Done", Status: "done", Actor: "agent:a"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	_, err = database.TouchTask("touch-done", "agent:a", future, nil)
	statusErr = nil
	if !errors.As(err, &statusErr) {
		t.Fatalf("done error = %v, want *TaskStatusError", err)
	}
	if statusErr.Status != "done" {
		t.Errorf("done status = %q, want %q", statusErr.Status, "done")
	}
	if len(statusErr.Allowed) != 1 || statusErr.Allowed[0] != "in_progress" {
		t.Errorf("done allowed = %v, want [in_progress]", statusErr.Allowed)
	}
}

func TestResetTimedOut_ExpiredLease(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	now := time.Now().UTC()
	twoHoursAgo := now.Add(-2 * time.Hour).Truncate(time.Second)

	if err := database.CreateTask(&Task{ID: "reset-live-lease", Title: "Live Lease", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.StartTask("reset-live-lease", "agent:a", now.Add(time.Hour), nil); err != nil {
		t.Fatalf("StartTask live: %v", err)
	}
	if _, err := database.execWrite("UPDATE tasks SET last_updated = ? WHERE id = ?", twoHoursAgo.Format(time.RFC3339), "reset-live-lease"); err != nil {
		t.Fatalf("force old last_updated: %v", err)
	}

	results, err := database.ResetTimedOutTasks(now, now.Add(-30*time.Minute))
	if err != nil {
		t.Fatalf("ResetTimedOutTasks live: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("live lease reset %d tasks, want 0", len(results))
	}
	live, err := database.ReadTask("reset-live-lease")
	if err != nil {
		t.Fatalf("ReadTask live: %v", err)
	}
	if live.Status != "in_progress" {
		t.Errorf("live status = %q, want %q", live.Status, "in_progress")
	}

	if err := database.CreateTask(&Task{ID: "reset-expired-lease", Title: "Expired Lease", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.StartTask("reset-expired-lease", "agent:a", now.Add(-1*time.Hour), nil); err != nil {
		t.Fatalf("StartTask expired: %v", err)
	}

	results, err = database.ResetTimedOutTasks(now, now.Add(-30*time.Minute))
	if err != nil {
		t.Fatalf("ResetTimedOutTasks expired: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("expired lease reset %d tasks, want 1", len(results))
	}
	if results[0].ID != "reset-expired-lease" {
		t.Errorf("reset ID = %q, want %q", results[0].ID, "reset-expired-lease")
	}
	if results[0].Status != "todo" {
		t.Errorf("reset status = %q, want %q", results[0].Status, "todo")
	}
	if results[0].LeaseUntil != nil {
		t.Errorf("reset lease_until = %v, want nil", results[0].LeaseUntil)
	}
}

func TestResetTimedOut_UnleasedLegacyCutoff(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	now := time.Now().UTC()
	twoHoursAgo := now.Add(-2 * time.Hour).Truncate(time.Second)

	if err := database.CreateTask(&Task{ID: "reset-unleased-old", Title: "Old", Status: "in_progress", Actor: "agent:a", LastUpdated: twoHoursAgo}); err != nil {
		t.Fatalf("CreateTask old: %v", err)
	}
	if err := database.CreateTask(&Task{ID: "reset-unleased-fresh", Title: "Fresh", Status: "in_progress", Actor: "agent:a", LastUpdated: now}); err != nil {
		t.Fatalf("CreateTask fresh: %v", err)
	}

	results, err := database.ResetTimedOutTasks(now, now.Add(-30*time.Minute))
	if err != nil {
		t.Fatalf("ResetTimedOutTasks: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("reset %d tasks, want 1", len(results))
	}
	if results[0].ID != "reset-unleased-old" {
		t.Errorf("reset ID = %q, want %q", results[0].ID, "reset-unleased-old")
	}

	old, err := database.ReadTask("reset-unleased-old")
	if err != nil {
		t.Fatalf("ReadTask old: %v", err)
	}
	if old.Status != "todo" {
		t.Errorf("old status = %q, want %q", old.Status, "todo")
	}
	fresh, err := database.ReadTask("reset-unleased-fresh")
	if err != nil {
		t.Fatalf("ReadTask fresh: %v", err)
	}
	if fresh.Status != "in_progress" {
		t.Errorf("fresh status = %q, want %q", fresh.Status, "in_progress")
	}
}

func TestResetTimedOut_ReportsPreviousOwner(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	now := time.Now().UTC()

	if err := database.CreateTask(&Task{ID: "reset-owner", Title: "Owner", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.StartTask("reset-owner", "agent:a", now.Add(-1*time.Hour), nil); err != nil {
		t.Fatalf("StartTask: %v", err)
	}
	before, err := database.ReadTask("reset-owner")
	if err != nil {
		t.Fatalf("ReadTask before: %v", err)
	}

	results, err := database.ResetTimedOutTasks(now, now.Add(-30*time.Minute))
	if err != nil {
		t.Fatalf("ResetTimedOutTasks: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("reset %d tasks, want 1", len(results))
	}
	got := results[0]
	if got.PreviousOwner != "agent:a" {
		t.Errorf("previous owner = %q, want %q", got.PreviousOwner, "agent:a")
	}
	if got.PreviousStatus != "in_progress" {
		t.Errorf("previous status = %q, want %q", got.PreviousStatus, "in_progress")
	}
	if got.PreviousVersion != before.Version {
		t.Errorf("previous version = %d, want %d", got.PreviousVersion, before.Version)
	}
	if got.Status != "todo" {
		t.Errorf("status = %q, want %q", got.Status, "todo")
	}
	if got.LeaseUntil != nil {
		t.Errorf("lease_until = %v, want nil", got.LeaseUntil)
	}
	if got.Version != before.Version+1 {
		t.Errorf("version = %d, want %d", got.Version, before.Version+1)
	}

	stored, err := database.ReadTask("reset-owner")
	if err != nil {
		t.Fatalf("ReadTask after: %v", err)
	}
	if stored.Actor != "agent:a" {
		t.Errorf("stored actor = %q, want %q", stored.Actor, "agent:a")
	}
}

func TestResetTimedOut_GuardsConcurrentUpdate(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	now := time.Now().UTC()

	if err := database.CreateTask(&Task{ID: "reset-cas", Title: "CAS", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	started, err := database.StartTask("reset-cas", "agent:a", now.Add(-1*time.Hour), nil)
	if err != nil {
		t.Fatalf("StartTask: %v", err)
	}

	oldHook := writeTestHook
	defer func() { writeTestHook = oldHook }()
	fired := false
	writeTestHook = func(attempt int) error {
		if !fired {
			fired = true
			if _, err := database.conn.Exec("UPDATE tasks SET version = version + 1 WHERE id = ?", "reset-cas"); err != nil {
				return err
			}
		}
		return nil
	}

	results, err := database.ResetTimedOutTasks(now, now.Add(-30*time.Minute))
	if err != nil {
		t.Fatalf("ResetTimedOutTasks: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("reset %d tasks, want 0", len(results))
	}

	stored, err := database.ReadTask("reset-cas")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if stored.Status != "in_progress" {
		t.Errorf("status = %q, want %q", stored.Status, "in_progress")
	}
	if stored.Version != started.Version+1 {
		t.Errorf("version = %d, want %d", stored.Version, started.Version+1)
	}
}

func TestBlockTask_StatusGuard(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	for _, stored := range []string{"todo", "in_progress"} {
		t.Run("source "+stored, func(t *testing.T) {
			id := "block-" + stored
			if err := database.CreateTask(&Task{ID: id, Title: "Block", Status: stored, Actor: "agent:owner"}); err != nil {
				t.Fatalf("CreateTask: %v", err)
			}
			task, err := database.BlockTask(id, "waiting", nil)
			if err != nil {
				t.Fatalf("BlockTask: %v", err)
			}
			if task.Status != "blocked" {
				t.Errorf("status = %q, want %q", task.Status, "blocked")
			}
			if task.Actor != "agent:owner" {
				t.Errorf("actor = %q, want %q", task.Actor, "agent:owner")
			}
			if len(task.BlockReasons) != 1 || task.BlockReasons[0] != "waiting" {
				t.Errorf("block_reasons = %v, want [waiting]", task.BlockReasons)
			}
			if task.Version != 1 {
				t.Errorf("version = %d, want 1", task.Version)
			}
		})
	}

	for _, stored := range []string{"done", "blocked"} {
		t.Run("stored "+stored, func(t *testing.T) {
			id := "block-guard-" + stored
			if err := database.CreateTask(&Task{ID: id, Title: "Guard", Status: stored, Actor: "agent:owner"}); err != nil {
				t.Fatalf("CreateTask: %v", err)
			}
			_, err := database.BlockTask(id, "waiting", nil)
			var statusErr *TaskStatusError
			if !errors.As(err, &statusErr) {
				t.Fatalf("error = %v, want *TaskStatusError", err)
			}
			if statusErr.Status != stored {
				t.Errorf("status = %q, want %q", statusErr.Status, stored)
			}
			if statusErr.Actor != "agent:owner" {
				t.Errorf("actor = %q, want %q", statusErr.Actor, "agent:owner")
			}
			if len(statusErr.Allowed) != 2 || statusErr.Allowed[0] != "todo" || statusErr.Allowed[1] != "in_progress" {
				t.Errorf("allowed = %v, want [todo in_progress]", statusErr.Allowed)
			}
		})
	}

	t.Run("missing task", func(t *testing.T) {
		_, err := database.BlockTask("block-missing", "waiting", nil)
		var notFound *TaskNotFoundError
		if !errors.As(err, &notFound) {
			t.Fatalf("error = %v, want *TaskNotFoundError", err)
		}
	})
}

func TestBlockTask_LeavesDescriptionUnchanged(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	description := "Original description.\nSecond line stays byte-identical."
	if err := database.CreateTask(&Task{ID: "block-desc", Title: "Desc", Status: "todo", Description: description}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	task, err := database.BlockTask("block-desc", "waiting", nil)
	if err != nil {
		t.Fatalf("BlockTask: %v", err)
	}
	if task.Description != description {
		t.Errorf("returned description = %q, want %q", task.Description, description)
	}
	stored, err := database.ReadTask("block-desc")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if stored.Description != description {
		t.Errorf("stored description = %q, want %q", stored.Description, description)
	}
}

func TestBlockTask_AppendsReason(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{
		ID:           "block-append",
		Title:        "Append",
		Status:       "in_progress",
		Actor:        "agent:a",
		BlockReasons: []string{"first"},
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	before, err := database.ReadTask("block-append")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}

	task, err := database.BlockTask("block-append", "second", nil)
	if err != nil {
		t.Fatalf("BlockTask: %v", err)
	}
	want := []string{"first", "second"}
	if len(task.BlockReasons) != 2 || task.BlockReasons[0] != want[0] || task.BlockReasons[1] != want[1] {
		t.Errorf("block_reasons = %v, want %v", task.BlockReasons, want)
	}
	if task.Version != before.Version+1 {
		t.Errorf("version = %d, want %d", task.Version, before.Version+1)
	}
}

func TestBlockTask_ReasonCap(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	reasons := make([]string, maxBlockReasons)
	for i := range reasons {
		reasons[i] = fmt.Sprintf("reason-%d", i)
	}
	if err := database.CreateTask(&Task{
		ID:           "block-cap",
		Title:        "Cap",
		Status:       "todo",
		BlockReasons: reasons,
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	_, err := database.BlockTask("block-cap", "one-too-many", nil)
	var invalid *InvalidTaskError
	if !errors.As(err, &invalid) {
		t.Fatalf("error = %v, want *InvalidTaskError", err)
	}
	if invalid.Field != "reason" {
		t.Errorf("field = %q, want %q", invalid.Field, "reason")
	}
	if invalid.Message != "at most 32 reasons" {
		t.Errorf("message = %q, want %q", invalid.Message, "at most 32 reasons")
	}

	stored, err := database.ReadTask("block-cap")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if stored.Status != "todo" {
		t.Errorf("status = %q, want %q after a rejected block", stored.Status, "todo")
	}
	if len(stored.BlockReasons) != maxBlockReasons {
		t.Errorf("stored reasons = %d, want %d", len(stored.BlockReasons), maxBlockReasons)
	}
}

func TestBlockTask_ClearsLease(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{ID: "block-lease", Title: "Lease", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	started, err := database.StartTask("block-lease", "agent:a", time.Now().UTC().Add(30*time.Minute), nil)
	if err != nil {
		t.Fatalf("StartTask: %v", err)
	}
	if started.LeaseUntil == nil {
		t.Fatal("started lease_until = nil, want non-nil")
	}

	task, err := database.BlockTask("block-lease", "waiting", nil)
	if err != nil {
		t.Fatalf("BlockTask: %v", err)
	}
	if task.LeaseUntil != nil {
		t.Errorf("lease_until = %v, want nil", task.LeaseUntil)
	}
	if task.Actor != "agent:a" {
		t.Errorf("actor = %q, want %q", task.Actor, "agent:a")
	}
	stored, err := database.ReadTask("block-lease")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if stored.LeaseUntil != nil {
		t.Errorf("stored lease_until = %v, want nil", stored.LeaseUntil)
	}
	if stored.Version != started.Version+1 {
		t.Errorf("version = %d, want %d", stored.Version, started.Version+1)
	}
}

func TestBlockTask_ExpectedVersionConflict(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{ID: "block-version", Title: "Version", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	stale := int64(7)
	_, err := database.BlockTask("block-version", "waiting", &stale)
	var conflict *VersionConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error = %v, want *VersionConflictError", err)
	}
	if conflict.Expected != stale || conflict.Current != 0 {
		t.Errorf("expected/current = %d/%d, want %d/0", conflict.Expected, conflict.Current, stale)
	}
}

func TestUnblockTask_ClearsReasonsAndLease(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	description := "description must survive unblock"
	if err := database.CreateTask(&Task{ID: "unblock-clear", Title: "Clear", Status: "todo", Description: description}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.StartTask("unblock-clear", "agent:a", time.Now().UTC().Add(30*time.Minute), nil); err != nil {
		t.Fatalf("StartTask: %v", err)
	}
	blocked, err := database.BlockTask("unblock-clear", "waiting", nil)
	if err != nil {
		t.Fatalf("BlockTask: %v", err)
	}
	if len(blocked.BlockReasons) == 0 {
		t.Fatal("blocked reasons = empty, want at least one")
	}

	task, err := database.UnblockTask("unblock-clear", "", nil)
	if err != nil {
		t.Fatalf("UnblockTask: %v", err)
	}
	if task.Status != "todo" {
		t.Errorf("status = %q, want %q", task.Status, "todo")
	}
	if task.BlockReasons != nil {
		t.Errorf("block_reasons = %v, want nil", task.BlockReasons)
	}
	if task.LeaseUntil != nil {
		t.Errorf("lease_until = %v, want nil", task.LeaseUntil)
	}
	if task.Description != description {
		t.Errorf("description = %q, want %q", task.Description, description)
	}
	if task.Actor != "agent:a" {
		t.Errorf("actor = %q, want %q", task.Actor, "agent:a")
	}
	if task.Version != blocked.Version+1 {
		t.Errorf("version = %d, want %d", task.Version, blocked.Version+1)
	}
}

func TestUnblockTask_StatusGuard(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	for _, stored := range []string{"todo", "done"} {
		t.Run(stored, func(t *testing.T) {
			id := "unblock-guard-" + stored
			if err := database.CreateTask(&Task{ID: id, Title: "Guard", Status: stored}); err != nil {
				t.Fatalf("CreateTask: %v", err)
			}
			_, err := database.UnblockTask(id, "", nil)
			var notBlocked *TaskNotBlockedError
			if !errors.As(err, &notBlocked) {
				t.Fatalf("error = %v, want *TaskNotBlockedError", err)
			}
			if notBlocked.Status != stored {
				t.Errorf("status = %q, want %q", notBlocked.Status, stored)
			}
		})
	}

	t.Run("missing task", func(t *testing.T) {
		_, err := database.UnblockTask("unblock-guard-missing", "", nil)
		var notFound *TaskNotFoundError
		if !errors.As(err, &notFound) {
			t.Fatalf("error = %v, want *TaskNotFoundError", err)
		}
	})
}

func TestUnblockTask_ExpectedVersionConflict(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{ID: "unblock-version", Title: "Version", Status: "blocked"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	stale := int64(5)
	_, err := database.UnblockTask("unblock-version", "", &stale)
	var conflict *VersionConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error = %v, want *VersionConflictError", err)
	}
	if conflict.Expected != stale || conflict.Current != 0 {
		t.Errorf("expected/current = %d/%d, want %d/0", conflict.Expected, conflict.Current, stale)
	}
	stored, err := database.ReadTask("unblock-version")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if stored.Status != "blocked" {
		t.Errorf("status = %q, want %q after a rejected unblock", stored.Status, "blocked")
	}
}

func TestRestoreTask_RestoresRow(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{
		ID:          "restore-1",
		Title:       "Restore Me",
		Description: "d",
		Milestone:   "m1",
		Status:      "todo",
		Actor:       "agent:a",
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.SoftDeleteTask("restore-1"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}

	task, err := database.RestoreTask("restore-1")
	if err != nil {
		t.Fatalf("RestoreTask: %v", err)
	}
	if task.ID != "restore-1" {
		t.Errorf("id = %q, want %q", task.ID, "restore-1")
	}
	if task.Title != "Restore Me" {
		t.Errorf("title = %q, want %q", task.Title, "Restore Me")
	}
	if task.Description != "d" {
		t.Errorf("description = %q, want %q", task.Description, "d")
	}
	if task.Milestone != "m1" {
		t.Errorf("milestone = %q, want %q", task.Milestone, "m1")
	}
	if task.Actor != "agent:a" {
		t.Errorf("actor = %q, want %q", task.Actor, "agent:a")
	}
	if task.Status != "todo" {
		t.Errorf("status = %q, want %q", task.Status, "todo")
	}
	if task.LeaseUntil != nil {
		t.Errorf("lease_until = %v, want nil", task.LeaseUntil)
	}
	if task.Version != 1 {
		t.Errorf("version = %d, want 1", task.Version)
	}

	stored, err := database.ReadTask("restore-1")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if stored.ID != "restore-1" {
		t.Errorf("stored id = %q, want %q", stored.ID, "restore-1")
	}

	var count int
	if err := database.conn.QueryRow("SELECT COUNT(*) FROM deleted_tasks WHERE id = ?", "restore-1").Scan(&count); err != nil {
		t.Fatalf("count deleted_tasks: %v", err)
	}
	if count != 0 {
		t.Errorf("deleted_tasks count = %d, want 0", count)
	}
}

func TestRestoreTask_NormalizesInProgressToTodo(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{
		ID:     "restore-inprogress",
		Title:  "In Progress",
		Status: "in_progress",
		Actor:  "agent:a",
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := database.SoftDeleteTask("restore-inprogress"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}

	task, err := database.RestoreTask("restore-inprogress")
	if err != nil {
		t.Fatalf("RestoreTask: %v", err)
	}
	if task.Status != "todo" {
		t.Errorf("status = %q, want %q", task.Status, "todo")
	}
	if task.LeaseUntil != nil {
		t.Errorf("lease_until = %v, want nil", task.LeaseUntil)
	}
}

func TestRestoreTask_IDInUse(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{ID: "in-use-1", Title: "Original", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask original: %v", err)
	}
	if _, err := database.SoftDeleteTask("in-use-1"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}
	if err := database.CreateTask(&Task{ID: "in-use-1", Title: "Replacement", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask replacement: %v", err)
	}

	_, err := database.RestoreTask("in-use-1")
	var conflict *RestoreConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("error = %v, want *RestoreConflictError", err)
	}
	if conflict.Reason != "id_in_use" {
		t.Errorf("reason = %q, want %q", conflict.Reason, "id_in_use")
	}
	if conflict.ID != "in-use-1" {
		t.Errorf("id = %q, want %q", conflict.ID, "in-use-1")
	}

	var count int
	if err := database.conn.QueryRow("SELECT COUNT(*) FROM deleted_tasks WHERE id = ?", "in-use-1").Scan(&count); err != nil {
		t.Fatalf("count deleted_tasks: %v", err)
	}
	if count != 1 {
		t.Errorf("deleted_tasks count = %d, want 1", count)
	}
	if _, err := database.ReadTask("in-use-1"); err != nil {
		t.Errorf("ReadTask live: %v", err)
	}
}

func TestRestoreTask_NotFound(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	_, err := database.RestoreTask("ghost-1")
	var notFound *TaskNotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("error = %v, want *TaskNotFoundError", err)
	}
	if notFound.ID != "ghost-1" {
		t.Errorf("id = %q, want %q", notFound.ID, "ghost-1")
	}
}

func TestRestoreTask_BumpsVersion(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{ID: "bump-1", Title: "Bump", Status: "todo"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	task, err := database.ReadTask("bump-1")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	task.Title = "bumped"
	if err := database.UpdateTask(task, nil); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if _, err := database.SoftDeleteTask("bump-1"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}

	snapshots, err := database.ListDeletedTasks(TaskFilter{ID: "bump-1"})
	if err != nil {
		t.Fatalf("ListDeletedTasks: %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("snapshots = %d, want 1", len(snapshots))
	}
	if snapshots[0].Version != 1 {
		t.Errorf("snapshot version = %d, want 1", snapshots[0].Version)
	}

	restored, err := database.RestoreTask("bump-1")
	if err != nil {
		t.Fatalf("RestoreTask: %v", err)
	}
	if restored.Version != snapshots[0].Version+1 {
		t.Errorf("restored version = %d, want %d", restored.Version, snapshots[0].Version+1)
	}
	if restored.Version != 2 {
		t.Errorf("restored version = %d, want 2", restored.Version)
	}
}

func TestSoftDeleteTask_PreservesVersion(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateTask(&Task{
		ID:           "preserve-1",
		Title:        "Preserve",
		Status:       "todo",
		BlockReasons: []string{"waiting on API"},
	}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	task, err := database.ReadTask("preserve-1")
	if err != nil {
		t.Fatalf("ReadTask: %v", err)
	}
	if err := database.UpdateTask(task, nil); err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if _, err := database.SoftDeleteTask("preserve-1"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}

	snapshots, err := database.ListDeletedTasks(TaskFilter{ID: "preserve-1"})
	if err != nil {
		t.Fatalf("ListDeletedTasks: %v", err)
	}
	if len(snapshots) != 1 {
		t.Fatalf("snapshots = %d, want 1", len(snapshots))
	}
	snapshot := snapshots[0]
	if snapshot.Version != 1 {
		t.Errorf("snapshot version = %d, want 1", snapshot.Version)
	}
	want := []string{"waiting on API"}
	if len(snapshot.BlockReasons) != len(want) {
		t.Errorf("block_reasons = %v, want %v", snapshot.BlockReasons, want)
	} else if snapshot.BlockReasons[0] != want[0] {
		t.Errorf("block_reasons = %v, want %v", snapshot.BlockReasons, want)
	}
	if snapshot.DeletedOn.IsZero() {
		t.Error("deleted_on = zero, want non-zero")
	}
}

func TestListDeletedTasks_OrderingAndPagination(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	ids := []string{"d-a", "d-b", "d-c", "d-d", "d-0"}
	for _, id := range ids {
		if err := database.CreateTask(&Task{ID: id, Title: "Deleted", Status: "todo", Milestone: "m1"}); err != nil {
			t.Fatalf("CreateTask %s: %v", id, err)
		}
		if _, err := database.SoftDeleteTask(id); err != nil {
			t.Fatalf("SoftDeleteTask %s: %v", id, err)
		}
	}

	deletedOn := map[string]string{
		"d-a": "2026-01-01T00:00:04Z",
		"d-b": "2026-01-01T00:00:03Z",
		"d-c": "2026-01-01T00:00:02Z",
		"d-d": "2026-01-01T00:00:01Z",
		"d-0": "2026-01-01T00:00:01Z",
	}
	for id, ts := range deletedOn {
		if _, err := database.conn.Exec("UPDATE deleted_tasks SET deleted_on = ? WHERE id = ?", ts, id); err != nil {
			t.Fatalf("set deleted_on %s: %v", id, err)
		}
	}

	got, err := database.ListDeletedTasks(TaskFilter{})
	if err != nil {
		t.Fatalf("ListDeletedTasks: %v", err)
	}
	wantOrder := []string{"d-a", "d-b", "d-c", "d-0", "d-d"}
	if len(got) != len(wantOrder) {
		t.Fatalf("len = %d, want %d", len(got), len(wantOrder))
	}
	for i, want := range wantOrder {
		if got[i].ID != want {
			t.Errorf("order[%d] = %q, want %q", i, got[i].ID, want)
		}
		if got[i].DeletedOn.IsZero() {
			t.Errorf("order[%d] deleted_on = zero, want parsed timestamp", i)
		}
	}
	wantTime, err := time.Parse(time.RFC3339, deletedOn["d-a"])
	if err != nil {
		t.Fatalf("parse want time: %v", err)
	}
	if !got[0].DeletedOn.Equal(wantTime.UTC()) {
		t.Errorf("d-a deleted_on = %v, want %v", got[0].DeletedOn, wantTime.UTC())
	}

	count, err := database.CountDeletedTasks(TaskFilter{})
	if err != nil {
		t.Fatalf("CountDeletedTasks: %v", err)
	}
	if count != 5 {
		t.Errorf("count = %d, want 5", count)
	}

	page, err := database.ListDeletedTasks(TaskFilter{Limit: 2, Offset: 1})
	if err != nil {
		t.Fatalf("ListDeletedTasks page: %v", err)
	}
	wantPage := []string{"d-b", "d-c"}
	if len(page) != len(wantPage) {
		t.Fatalf("page len = %d, want %d", len(page), len(wantPage))
	}
	for i, want := range wantPage {
		if page[i].ID != want {
			t.Errorf("page[%d] = %q, want %q", i, page[i].ID, want)
		}
	}

	sorted, err := database.ListDeletedTasks(TaskFilter{SortBy: "id"})
	if err != nil {
		t.Fatalf("ListDeletedTasks SortBy: %v", err)
	}
	if len(sorted) == 0 || sorted[0].ID != "d-a" {
		t.Errorf("sortby first = %v, want d-a", sorted)
	}

	empty, err := database.ListDeletedTasks(TaskFilter{Milestone: "nope"})
	if err != nil {
		t.Fatalf("ListDeletedTasks empty: %v", err)
	}
	if empty == nil {
		t.Error("empty result = nil, want non-nil empty slice")
	}
	if len(empty) != 0 {
		t.Errorf("empty result len = %d, want 0", len(empty))
	}
}
