package db

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Sentinels for database operations
var (
	// ErrInvalidID is returned when task ID is empty or invalid
	ErrInvalidID = errors.New("invalid task ID")

	// ErrNilTask is returned when a nil task is passed to a function
	ErrNilTask = errors.New("nil task provided")

	// ErrNilDB is returned when a nil database connection is passed
	ErrNilDB = errors.New("nil database connection")

	// ErrFTS5Unavailable is returned when the SQLite driver cannot create the
	// FTS5 virtual table. modernc.org/sqlite v1.50.1 provides FTS5; this
	// sentinel guards against an unexpected driver change.
	ErrFTS5Unavailable = errors.New("sqlite FTS5 support is unavailable")

	// ErrNilLog is returned when a nil log entry is passed to a function
	ErrNilLog = errors.New("nil log provided")
)

// SchemaTooNewError is returned when the database was created by a newer
// taskflow binary (its PRAGMA user_version is greater than the supported
// version). This binary runs no DDL against a newer schema and never
// downgrades it; the remedy is to upgrade the taskflow binary.
type SchemaTooNewError struct {
	Found     int
	Supported int
}

func (e *SchemaTooNewError) Error() string {
	return fmt.Sprintf("database schema version %d is newer than the supported version %d; upgrade the taskflow binary", e.Found, e.Supported)
}

// TaskNotFoundError wraps task ID for detailed error messaging
type TaskNotFoundError struct {
	ID string
}

func (e *TaskNotFoundError) Error() string {
	return fmt.Sprintf("task with ID %q not found", e.ID)
}

// TaskAlreadyExistsError wraps task ID for detailed error messaging
type TaskAlreadyExistsError struct {
	ID string
}

func (e *TaskAlreadyExistsError) Error() string {
	return fmt.Sprintf("task with ID %q already exists", e.ID)
}

// InvalidTaskError wraps validation errors
type InvalidTaskError struct {
	Field   string
	Message string
}

func (e *InvalidTaskError) Error() string {
	return fmt.Sprintf("invalid task field %q: %s", e.Field, e.Message)
}

// TaskNotBlockedError is returned when an operation requires a task in
// 'blocked' status but the task exists in a different status. The Status
// field carries the task's actual current status so callers can produce a
// precise message.
type TaskNotBlockedError struct {
	ID     string
	Status string
}

func (e *TaskNotBlockedError) Error() string {
	return fmt.Sprintf("task %q is in %q status, not blocked", e.ID, e.Status)
}

// VersionConflictError is returned when a conditional write supplies an
// expected version that no longer matches the stored row.
type VersionConflictError struct {
	ID       string
	Expected int64
	Current  int64
}

func (e *VersionConflictError) Error() string {
	return fmt.Sprintf("task %q changed since it was read (expected version %d, current version %d)", e.ID, e.Expected, e.Current)
}

// TaskStatusError is returned when a status-guarded write finds the task in a
// status the operation does not accept. Status and Actor carry the stored
// values and Allowed lists the source statuses the operation accepts, so the
// service layer can produce an INVALID_STATUS_TRANSITION payload.
type TaskStatusError struct {
	ID      string
	Status  string
	Actor   string
	Allowed []string
}

func (e *TaskStatusError) Error() string {
	return fmt.Sprintf("task %q is in %q status; allowed source statuses: %s", e.ID, e.Status, strings.Join(e.Allowed, ", "))
}

// LeaseConflictError is returned when a lease-guarded write fails because the
// caller is not the current owner or because the lease is absent or expired.
// Reason is "owner_mismatch" or "lease_expired". Actor carries the stored
// owner and LeaseUntil the stored lease (nil when the task is unleased), so
// the service layer can produce a RESOURCE_CONFLICT payload.
type LeaseConflictError struct {
	ID         string
	Reason     string
	Actor      string
	LeaseUntil *time.Time
}

func (e *LeaseConflictError) Error() string {
	if e.Reason == "owner_mismatch" {
		return fmt.Sprintf("task %q is leased by %q; only the lease owner can extend it", e.ID, e.Actor)
	}
	return fmt.Sprintf("task %q has an expired lease; reset it and start again", e.ID)
}

// RestoreConflictError is returned when restore finds a live row that already
// uses the ID being restored. Reason is always "id_in_use"; the service layer
// turns it into a RESOURCE_CONFLICT payload.
type RestoreConflictError struct {
	ID     string
	Reason string
}

func (e *RestoreConflictError) Error() string {
	return fmt.Sprintf("task %q already exists in tasks; delete it before restoring", e.ID)
}

// InvalidLogError wraps log validation errors, mirroring InvalidTaskError.
type InvalidLogError struct {
	Field   string
	Message string
}

func (e *InvalidLogError) Error() string {
	return fmt.Sprintf("invalid log field %q: %s", e.Field, e.Message)
}
