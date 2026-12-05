package service

// Claim operations: the service layer validates the start input and maps the
// database claim errors onto the section 7.2 CLI error table.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

const (
	// DefaultLeaseMinutes is the lease length used when lease_minutes is
	// omitted. It matches db.DefaultLeaseMinutes.
	DefaultLeaseMinutes = db.DefaultLeaseMinutes
	// MaxLeaseMinutes is the longest lease a caller may request. It matches
	// db.MaxLeaseMinutes.
	MaxLeaseMinutes = db.MaxLeaseMinutes
)

// maxActorBytes is the actor length cap from section 8.5.
const maxActorBytes = 200

// StartTaskInput contains the input parameters for starting a task.
type StartTaskInput struct {
	ID              string
	Actor           string
	LeaseMinutes    int
	ExpectedVersion *int64
}

// TouchTaskInput contains the input parameters for extending a lease.
type TouchTaskInput struct {
	ID              string
	Actor           string
	LeaseMinutes    int
	ExpectedVersion *int64
}

// StartTask validates a claim and asks the database to perform it atomically.
// The returned task is the stored row after the claim, including the lease and
// the bumped version.
func StartTask(database *db.DB, input *StartTaskInput) (*db.Task, error) {
	if input == nil {
		return nil, clierr.MissingArgumentError("input", "start requires an input document")
	}

	id := strings.TrimSpace(input.ID)
	if id == "" {
		return nil, clierr.MissingIDError()
	}

	actor, err := validateClaimActor(input.Actor, "start")
	if err != nil {
		return nil, err
	}

	leaseMinutes, err := resolveLeaseMinutes(input.LeaseMinutes)
	if err != nil {
		return nil, err
	}

	if err := validateExpectedVersion(input.ExpectedVersion); err != nil {
		return nil, err
	}

	leaseUntil := time.Now().UTC().Add(time.Duration(leaseMinutes) * time.Minute)
	task, err := database.StartTask(id, actor, leaseUntil, input.ExpectedVersion)
	if err != nil {
		return nil, mapDBError(err)
	}

	return task, nil
}

// TouchTask validates a lease extension and asks the database to perform it
// atomically. The returned task is the stored row after the extension,
// including the new lease and the bumped version.
func TouchTask(database *db.DB, input *TouchTaskInput) (*db.Task, error) {
	if input == nil {
		return nil, clierr.MissingArgumentError("input", "touch requires an input document")
	}

	id := strings.TrimSpace(input.ID)
	if id == "" {
		return nil, clierr.MissingIDError()
	}

	actor, err := validateClaimActor(input.Actor, "touch")
	if err != nil {
		return nil, err
	}

	leaseMinutes, err := resolveLeaseMinutes(input.LeaseMinutes)
	if err != nil {
		return nil, err
	}

	if err := validateExpectedVersion(input.ExpectedVersion); err != nil {
		return nil, err
	}

	leaseUntil := time.Now().UTC().Add(time.Duration(leaseMinutes) * time.Minute)
	task, err := database.TouchTask(id, actor, leaseUntil, input.ExpectedVersion)
	if err != nil {
		return nil, mapDBError(err)
	}

	return task, nil
}

// RestoreTaskInput contains the input parameters for restoring a soft-deleted
// task.
type RestoreTaskInput struct{ ID string }

// RestoreTask moves a soft-deleted task back into tasks. It validates the
// required ID, asks the database to run the restore transaction, and maps the
// database errors onto the CLI error table. The returned task is the restored
// row, including its bumped version and its cleared lease.
func RestoreTask(database *db.DB, input *RestoreTaskInput) (*db.Task, error) {
	if input == nil {
		return nil, clierr.MissingArgumentError("input", "restore requires an input document")
	}

	id := strings.TrimSpace(input.ID)
	if id == "" {
		return nil, clierr.MissingIDError()
	}

	task, err := database.RestoreTask(id)
	if err != nil {
		return nil, mapDBError(err)
	}

	return task, nil
}

// validateClaimActor trims and validates the actor shared by start and touch:
// required, at most maxActorBytes bytes. verb names the operation in the
// missing-actor usage text.
func validateClaimActor(raw, verb string) (string, error) {
	actor := strings.TrimSpace(raw)
	if actor == "" {
		return "", clierr.MissingArgumentError("actor", fmt.Sprintf("actor is required to %s a task", verb))
	}
	if len(actor) > maxActorBytes {
		return "", invalidParamError("actor", actor,
			fmt.Sprintf("The 'actor' parameter must be at most %d bytes.", maxActorBytes))
	}
	return actor, nil
}

// resolveLeaseMinutes applies the shared lease default and bounds: 0 means the
// default, and the accepted range is 1..MaxLeaseMinutes.
func resolveLeaseMinutes(raw int) (int, error) {
	leaseMinutes := raw
	if leaseMinutes == 0 {
		leaseMinutes = DefaultLeaseMinutes
	}
	if leaseMinutes < 1 || leaseMinutes > MaxLeaseMinutes {
		return 0, invalidParamError("lease_minutes", raw,
			fmt.Sprintf("The 'lease_minutes' parameter must be an integer between 1 and %d.", MaxLeaseMinutes))
	}
	return leaseMinutes, nil
}

// validateExpectedVersion accepts nil or any integer >= 0.
func validateExpectedVersion(expected *int64) error {
	if expected != nil && *expected < 0 {
		return invalidParamError("expected_version", *expected,
			"The 'expected_version' parameter must be an integer greater than or equal to 0.")
	}
	return nil
}

// invalidParamError builds an INVALID_ARGUMENT error with the offending value.
func invalidParamError(field string, value interface{}, message string) *clierr.CLIError {
	return &clierr.CLIError{
		Code:          clierr.ErrInvalidArgument,
		Message:       message,
		InvalidParams: map[string]interface{}{field: value},
	}
}

// mapDBError maps the database error types onto the section 7.2 CLI error
// table. An unclassified error is returned unchanged so clierr.HandleError
// still reports it as UNEXPECTED_ERROR.
func mapDBError(err error) error {
	if err == nil {
		return nil
	}

	var notFound *db.TaskNotFoundError
	if errors.As(err, &notFound) {
		return clierr.ResourceNotFoundError("task", notFound.ID)
	}

	var versionConflict *db.VersionConflictError
	if errors.As(err, &versionConflict) {
		return clierr.ResourceConflictError(
			fmt.Sprintf("Task %s changed since it was read (expected version %d, current version %d).",
				versionConflict.ID, versionConflict.Expected, versionConflict.Current),
			map[string]interface{}{
				"reason":           "version_mismatch",
				"id":               versionConflict.ID,
				"expected_version": versionConflict.Expected,
				"current_version":  versionConflict.Current,
			})
	}

	var statusErr *db.TaskStatusError
	if errors.As(err, &statusErr) {
		return statusTransitionErrorFor(statusErr)
	}

	var leaseConflict *db.LeaseConflictError
	if errors.As(err, &leaseConflict) {
		return leaseConflictErrorFor(leaseConflict)
	}

	var notBlocked *db.TaskNotBlockedError
	if errors.As(err, &notBlocked) {
		return clierr.InvalidStatusTransitionError(notBlocked.ID, notBlocked.Status)
	}

	var invalidTask *db.InvalidTaskError
	if errors.As(err, &invalidTask) {
		// The reason cap is the only database validation a claim operation can
		// surface to the CLI; any other field falls through to
		// UNEXPECTED_ERROR.
		if invalidTask.Field == "reason" {
			return invalidParamError("reason", invalidTask.Message,
				fmt.Sprintf("The 'reason' parameter is invalid: %s.", invalidTask.Message))
		}
		return err
	}

	var restoreConflict *db.RestoreConflictError
	if errors.As(err, &restoreConflict) {
		return clierr.ResourceConflictError(
			fmt.Sprintf("Task %s already exists in tasks; delete it before restoring.", restoreConflict.ID),
			map[string]interface{}{
				"reason": restoreConflict.Reason,
				"id":     restoreConflict.ID,
			})
	}

	var alreadyExists *db.TaskAlreadyExistsError
	if errors.As(err, &alreadyExists) {
		return clierr.ResourceConflictError(
			fmt.Sprintf("Task %s already exists.", alreadyExists.ID),
			map[string]interface{}{
				"reason": "id_in_use",
				"id":     alreadyExists.ID,
			})
	}

	return err
}

// leaseConflictErrorFor shapes a *db.LeaseConflictError as a
// RESOURCE_CONFLICT error with the section 9.2 conflict payload and the exact
// section 9.3 message for the conflict reason.
func leaseConflictErrorFor(e *db.LeaseConflictError) *clierr.CLIError {
	conflict := map[string]interface{}{
		"reason":        e.Reason,
		"id":            e.ID,
		"current_actor": e.Actor,
	}
	if e.LeaseUntil != nil {
		conflict["lease_until"] = e.LeaseUntil.UTC().Format(time.RFC3339)
	} else {
		conflict["lease_until"] = nil
	}

	var message string
	if e.Reason == "owner_mismatch" {
		message = fmt.Sprintf("Task %s is leased by %s; only the lease owner can extend it.", e.ID, e.Actor)
	} else {
		message = fmt.Sprintf("Task %s has an expired lease; reset it and start again.", e.ID)
	}

	return clierr.ResourceConflictError(message, conflict)
}

// statusTransitionErrorFor shapes a *db.TaskStatusError as an
// INVALID_STATUS_TRANSITION error, using the exact section 9.3 template for the
// operation the allowed-status list identifies.
func statusTransitionErrorFor(e *db.TaskStatusError) *clierr.CLIError {
	allowed := e.Allowed

	var message string
	switch {
	case len(allowed) == 1 && allowed[0] == "todo":
		message = fmt.Sprintf("Task %s is in '%s' status and cannot be started. Only tasks in 'todo' status can be started.", e.ID, e.Status)
	case len(allowed) == 1 && allowed[0] == "in_progress":
		message = fmt.Sprintf("Task %s is in '%s' status and cannot be touched. Only tasks in 'in_progress' status can be touched.", e.ID, e.Status)
	case len(allowed) == 2 && allowed[0] == "todo" && allowed[1] == "in_progress":
		message = fmt.Sprintf("Task %s is in '%s' status and cannot be blocked. Only tasks in 'todo' or 'in_progress' status can be blocked.", e.ID, e.Status)
	}

	if message == "" {
		// No operation-specific template: StatusTransitionError supplies the
		// generic message.
		return clierr.StatusTransitionError(e.ID, e.Status, e.Actor, allowed)
	}

	return clierr.StatusTransitionErrorf(e.ID, e.Status, e.Actor, allowed, message)
}
