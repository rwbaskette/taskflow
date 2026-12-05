package db

// Status-guarded claim writes (0.4.0). The database, not the application,
// decides the winner of a claim: one UPDATE carries the status guard, and the
// affected-rows check classifies the loser.

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	// DefaultLeaseMinutes is the lease length used when a caller omits
	// lease_minutes.
	DefaultLeaseMinutes = 30
	// MaxLeaseMinutes is the longest lease a caller may request.
	MaxLeaseMinutes = 1440
	// maxBlockReasons is the cap on stored block reasons (SPEC 6.2). It
	// mirrors service.MaxBlockReasons; the database layer enforces it as a
	// defensive guard.
	maxBlockReasons = 32
)

// formatLeaseTime renders a lease timestamp for storage: UTC, truncated to
// whole seconds, RFC3339. Single-statement writes bind this form so stored
// values match the section 10.3 timestamp contract.
func formatLeaseTime(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// StartTask claims a 'todo' task: one UPDATE sets status 'in_progress', the
// lease owner, and the lease deadline, and bumps version. When
// expectedVersion is non-nil the write is also conditional on the stored
// version.
//
// On zero affected rows the row is re-read and the failure is classified with
// the status guard first: a lost claim race is always a *TaskStatusError, even
// when expectedVersion was also supplied. A stale expectedVersion on a task
// that is still 'todo' is a *VersionConflictError. On success the re-read row
// is returned.
func (db *DB) StartTask(id, actor string, leaseUntil time.Time, expectedVersion *int64) (*Task, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	if strings.TrimSpace(id) == "" {
		return nil, ErrInvalidID
	}

	now := time.Now().UTC()
	nowStr := formatLeaseTime(now)
	leaseStr := formatLeaseTime(leaseUntil)

	// expectedVersionArg is one untyped value bound twice. A typed nil *int64
	// would bind a NULL pointer instead of SQL NULL, so the pointer is
	// unwrapped here.
	var expectedVersionArg any
	if expectedVersion != nil {
		expectedVersionArg = *expectedVersion
	}

	query := `
		UPDATE tasks
		SET status = 'in_progress',
		    actor = ?,
		    lease_until = ?,
		    last_updated = ?,
		    version = version + 1
		WHERE id = ?
		  AND status = 'todo'
		  AND (? IS NULL OR version = ?)
	`

	result, err := db.execWrite(query, actor, leaseStr, nowStr, id, expectedVersionArg, expectedVersionArg)
	if err != nil {
		return nil, fmt.Errorf("failed to start task: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		task, readErr := db.ReadTask(id)
		if readErr != nil {
			return nil, readErr // *TaskNotFoundError when the row is gone
		}
		if task.Status != "todo" {
			return nil, &TaskStatusError{
				ID:      task.ID,
				Status:  task.Status,
				Actor:   task.Actor,
				Allowed: []string{"todo"},
			}
		}
		if expectedVersion != nil && task.Version != *expectedVersion {
			return nil, &VersionConflictError{
				ID:       task.ID,
				Expected: *expectedVersion,
				Current:  task.Version,
			}
		}
		return nil, fmt.Errorf("failed to start task %q: no rows affected", id)
	}

	task, err := db.ReadTask(id)
	if err != nil {
		return nil, err
	}

	return task, nil
}

// BlockTask moves a 'todo' or 'in_progress' task to 'blocked'. Each attempt
// reads the row, validates the status, the optional expected version, and the
// reason cap, then runs one CAS UPDATE guarded by id, the source statuses, and
// the version just read. The reason is appended to block_reasons; description
// is never touched; lease_until is cleared and actor is preserved.
//
// A concurrent writer can bump the version between the read and the UPDATE, so
// the read-modify-write runs at most twice. After two 0-row attempts the row is
// re-read and the failure is classified: missing -> *TaskNotFoundError, a
// status outside 'todo'/'in_progress' -> *TaskStatusError, otherwise
// *VersionConflictError.
func (db *DB) BlockTask(id, reason string, expectedVersion *int64) (*Task, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	if strings.TrimSpace(id) == "" {
		return nil, ErrInvalidID
	}

	nowStr := formatLeaseTime(time.Now().UTC())

	for attempt := 0; attempt < 2; attempt++ {
		task, err := db.ReadTask(id)
		if err != nil {
			return nil, err // *TaskNotFoundError when the row is gone
		}
		if task.Status != "todo" && task.Status != "in_progress" {
			return nil, &TaskStatusError{
				ID:      task.ID,
				Status:  task.Status,
				Actor:   task.Actor,
				Allowed: []string{"todo", "in_progress"},
			}
		}
		if expectedVersion != nil && task.Version != *expectedVersion {
			return nil, &VersionConflictError{
				ID:       task.ID,
				Expected: *expectedVersion,
				Current:  task.Version,
			}
		}
		if len(task.BlockReasons) >= maxBlockReasons {
			return nil, &InvalidTaskError{Field: "reason", Message: "at most 32 reasons"}
		}

		// Append to a copy so a failed attempt never changes the row we read.
		reasons := make([]string, len(task.BlockReasons), len(task.BlockReasons)+1)
		copy(reasons, task.BlockReasons)
		reasons = append(reasons, reason)
		blockReasonsJSON, err := json.Marshal(reasons)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal block reasons: %w", err)
		}

		result, err := db.execWrite(
			`UPDATE tasks SET status = 'blocked', block_reasons = ?, lease_until = NULL, last_updated = ?, version = version + 1 WHERE id = ? AND status IN ('todo', 'in_progress') AND version = ?`,
			string(blockReasonsJSON), nowStr, id, task.Version,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to block task: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("failed to get rows affected: %w", err)
		}
		if affected > 0 {
			return db.ReadTask(id)
		}
	}

	current, err := db.ReadTask(id)
	if err != nil {
		return nil, err
	}
	if current.Status != "todo" && current.Status != "in_progress" {
		return nil, &TaskStatusError{
			ID:      current.ID,
			Status:  current.Status,
			Actor:   current.Actor,
			Allowed: []string{"todo", "in_progress"},
		}
	}
	return nil, &VersionConflictError{
		ID:       current.ID,
		Expected: current.Version,
		Current:  current.Version,
	}
}

// TouchTask extends the lease of the current owner: one UPDATE keeps the
// status at 'in_progress', rewrites the lease deadline, and bumps version. The
// guard requires the stored actor to match, a lease to exist, that lease to be
// still live, and (when supplied) the stored version to match.
//
// On zero affected rows the row is re-read and the failure is classified in the
// section 8.6 order: a status other than 'in_progress' is a *TaskStatusError, a
// different stored actor is an owner_mismatch *LeaseConflictError, an absent or
// expired lease is a lease_expired *LeaseConflictError, and only then can a
// stale expectedVersion be a *VersionConflictError. On success the re-read row
// is returned.
func (db *DB) TouchTask(id, actor string, leaseUntil time.Time, expectedVersion *int64) (*Task, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	if strings.TrimSpace(id) == "" {
		return nil, ErrInvalidID
	}

	now := time.Now().UTC()
	nowStr := formatLeaseTime(now)
	leaseStr := formatLeaseTime(leaseUntil)

	// expectedVersionArg is one untyped value bound twice. A typed nil *int64
	// would bind a NULL pointer instead of SQL NULL, so the pointer is
	// unwrapped here.
	var expectedVersionArg any
	if expectedVersion != nil {
		expectedVersionArg = *expectedVersion
	}

	query := `
		UPDATE tasks
		SET lease_until = ?,
		    last_updated = ?,
		    version = version + 1
		WHERE id = ?
		  AND status = 'in_progress'
		  AND actor = ?
		  AND lease_until IS NOT NULL
		  AND lease_until > ?
		  AND (? IS NULL OR version = ?)
	`

	result, err := db.execWrite(query, leaseStr, nowStr, id, actor, nowStr, expectedVersionArg, expectedVersionArg)
	if err != nil {
		return nil, fmt.Errorf("failed to touch task: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		task, readErr := db.ReadTask(id)
		if readErr != nil {
			return nil, readErr // *TaskNotFoundError when the row is gone
		}
		if task.Status != "in_progress" {
			return nil, &TaskStatusError{
				ID:      task.ID,
				Status:  task.Status,
				Actor:   task.Actor,
				Allowed: []string{"in_progress"},
			}
		}
		if task.Actor != actor {
			return nil, &LeaseConflictError{
				ID:         task.ID,
				Reason:     "owner_mismatch",
				Actor:      task.Actor,
				LeaseUntil: task.LeaseUntil,
			}
		}
		if task.LeaseUntil == nil {
			return nil, &LeaseConflictError{
				ID:     task.ID,
				Reason: "lease_expired",
				Actor:  task.Actor,
			}
		}
		if !task.LeaseUntil.After(now) {
			return nil, &LeaseConflictError{
				ID:         task.ID,
				Reason:     "lease_expired",
				Actor:      task.Actor,
				LeaseUntil: task.LeaseUntil,
			}
		}
		if expectedVersion != nil && task.Version != *expectedVersion {
			return nil, &VersionConflictError{
				ID:       task.ID,
				Expected: *expectedVersion,
				Current:  task.Version,
			}
		}
		// The row vanished between the UPDATE and ReadTask (a concurrent
		// delete); report it as missing.
		return nil, &TaskNotFoundError{ID: id}
	}

	task, err := db.ReadTask(id)
	if err != nil {
		return nil, err
	}

	return task, nil
}
