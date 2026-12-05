// Package clierr provides error handling and validation for the CLI.
package clierr

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/rwbaskette/taskflow/internal/db"
)

// ErrorCode represents categorized error types.
type ErrorCode string

const (
	// Validation errors
	ErrInvalidArgument  ErrorCode = "INVALID_ARGUMENT"
	ErrMissingArgument  ErrorCode = "MISSING_ARGUMENT"
	ErrResourceNotFound ErrorCode = "RESOURCE_NOT_FOUND"

	// System errors
	ErrUnexpected              ErrorCode = "UNEXPECTED_ERROR"
	ErrInvalidStatusTransition ErrorCode = "INVALID_STATUS_TRANSITION"

	// Concurrency and identity conflicts (0.4.0): an expected_version
	// mismatch, a wrong lease owner, an expired lease, a duplicate ID, or a
	// refused file overwrite.
	ErrResourceConflict ErrorCode = "RESOURCE_CONFLICT"
)

// CLIError represents a structured CLI error with context.
type CLIError struct {
	Code    ErrorCode
	Message string

	// Task carries structured context for INVALID_STATUS_TRANSITION errors.
	// Recognized keys: "id", "current_status", "actor", "allowed_statuses".
	Task map[string]interface{}
	// Conflict carries structured context for RESOURCE_CONFLICT errors.
	// Recognized keys: "reason", "id", "expected_version", "current_version",
	// "current_status", "current_actor", "lease_until".
	Conflict map[string]interface{}
	// MissingParams carries the missing parameter names for
	// MISSING_ARGUMENT errors.
	MissingParams []string
	// InvalidParams carries the offending parameter values for
	// INVALID_ARGUMENT errors.
	InvalidParams map[string]interface{}
}

// Error implements the error interface.
func (e *CLIError) Error() string {
	return e.Message
}

// ValidationError creates a validation error with optional suggestion.
func ValidationError(field, message, suggestion string) *CLIError {
	suggestionMsg := ""
	if suggestion != "" {
		suggestionMsg = fmt.Sprintf("\nSuggestion: %s", suggestion)
	}
	return &CLIError{
		Code:    ErrInvalidArgument,
		Message: fmt.Sprintf("Invalid value for %s: %s%s", field, message, suggestionMsg),
	}
}

// MissingArgumentError creates an error for missing required arguments.
func MissingArgumentError(argName, usage string) *CLIError {
	return &CLIError{
		Code:    ErrMissingArgument,
		Message: fmt.Sprintf("Missing required argument: %s\nUsage: %s", argName, usage),
	}
}

// ResourceNotFoundError creates an error for missing resources.
func ResourceNotFoundError(resourceType, resourceID string) *CLIError {
	return &CLIError{
		Code:    ErrResourceNotFound,
		Message: fmt.Sprintf("No %s found with id '%s'", resourceType, resourceID),
	}
}

// ResourceConflictError creates an error for an optimistic-concurrency or
// identity conflict. The conflict map carries the section 9.2 context
// ("reason" and the applicable versions, statuses, or actors).
func ResourceConflictError(message string, conflict map[string]interface{}) *CLIError {
	return &CLIError{
		Code:     ErrResourceConflict,
		Message:  message,
		Conflict: conflict,
	}
}

// InvalidStatusTransitionError creates an error for invalid task status transitions.
// The Task field carries the task context for proper JSON output.
func InvalidStatusTransitionError(taskID, currentStatus string) *CLIError {
	return &CLIError{
		Code:    ErrInvalidStatusTransition,
		Message: fmt.Sprintf("Task %s is in '%s' status and cannot be unblocked. Only tasks in 'blocked' status can be unblocked.", taskID, currentStatus),
		Task: map[string]interface{}{
			"id":               taskID,
			"current_status":   currentStatus,
			"actor":            "",
			"allowed_statuses": []string{"blocked"},
		},
	}
}

// StatusTransitionError creates an INVALID_STATUS_TRANSITION error carrying the
// task context and a generic message. Callers that know the operation override
// Message (or use StatusTransitionErrorf) with the exact section 9.3 template.
func StatusTransitionError(taskID, currentStatus, actor string, allowed []string) *CLIError {
	return &CLIError{
		Code:    ErrInvalidStatusTransition,
		Message: fmt.Sprintf("Task %s is in '%s' status and cannot be changed. Allowed source statuses: %s.", taskID, currentStatus, strings.Join(allowed, ", ")),
		Task: map[string]interface{}{
			"id":               taskID,
			"current_status":   currentStatus,
			"actor":            actor,
			"allowed_statuses": allowed,
		},
	}
}

// StatusTransitionErrorf is StatusTransitionError with an explicit message, so
// each command can supply the exact section 9.3 template.
func StatusTransitionErrorf(taskID, currentStatus, actor string, allowed []string, message string) *CLIError {
	cliErr := StatusTransitionError(taskID, currentStatus, actor, allowed)
	cliErr.Message = message
	return cliErr
}

// formatCLIErrorAsJSON writes a JSON error response for the given CLIError to
// stderr and exits with code 1. The body shape per error code matches the
// spec-defined error response structures (e.g. for task_unblock).
func formatCLIErrorAsJSON(cliErr *CLIError) {
	body := map[string]interface{}{
		"status":     "error",
		"error_code": string(cliErr.Code),
		"message":    cliErr.Message,
	}

	switch cliErr.Code {
	case ErrInvalidStatusTransition:
		// {"status":"error","error_code":"INVALID_STATUS_TRANSITION","message":"...","task":{"id":"...","current_status":"..."}}
		// The only constructor that produces this code
		// (InvalidStatusTransitionError) always sets Task, so the key is
		// present in practice.
		if cliErr.Task != nil {
			body["task"] = cliErr.Task
		}

	case ErrMissingArgument:
		// {"status":"error","error_code":"MISSING_ARGUMENT","message":"...","missing_parameters":["id"]}
		if len(cliErr.MissingParams) > 0 {
			body["missing_parameters"] = cliErr.MissingParams
		}

	case ErrInvalidArgument:
		// {"status":"error","error_code":"INVALID_ARGUMENT","message":"...","invalid_parameters":{"id":"..."}}
		if len(cliErr.InvalidParams) > 0 {
			body["invalid_parameters"] = cliErr.InvalidParams
		}

	case ErrResourceConflict:
		// {"status":"error","error_code":"RESOURCE_CONFLICT","message":"...","conflict":{...}}
		if cliErr.Conflict != nil {
			body["conflict"] = cliErr.Conflict
		}
	}

	// Marshaling a string-keyed map of strings/slices/maps cannot fail.
	jsonBytes, _ := json.Marshal(body)
	fmt.Fprintln(os.Stderr, string(jsonBytes))
	os.Exit(1)
}

// HandleError handles an error and exits with a non-zero status.
// For CLI errors, it outputs a JSON-formatted error response to stderr.
// For other errors, it outputs a human-readable error message.
func HandleError(err error) {
	if err == nil {
		return
	}

	if cliErr, ok := err.(*CLIError); ok {
		formatCLIErrorAsJSON(cliErr)
	} else {
		// Non-CLIError: format as unexpected error and output JSON
		cliErr := &CLIError{
			Code:    ErrUnexpected,
			Message: err.Error(),
		}
		formatCLIErrorAsJSON(cliErr)
	}
}

// ValidateID checks if a task ID is valid.
func ValidateID(id string) error {
	if strings.TrimSpace(id) == "" {
		return ValidationError("task-id", "cannot be empty", "Provide a valid task ID")
	}
	return nil
}

// MissingIDError creates an error for a missing 'id' parameter.
func MissingIDError() *CLIError {
	return &CLIError{
		Code:          ErrMissingArgument,
		Message:       "The required parameter 'id' is missing. Please provide a valid task identifier.",
		MissingParams: []string{"id"},
	}
}

// EmptyIDError creates an error for an empty 'id' parameter.
func EmptyIDError() *CLIError {
	return &CLIError{
		Code:          ErrInvalidArgument,
		Message:       "The 'id' parameter must be a non-empty string.",
		InvalidParams: map[string]interface{}{"id": ""},
	}
}

// NonStringIDError creates an error when the 'id' parameter is not a string type.
func NonStringIDError(actualValue interface{}) *CLIError {
	return &CLIError{
		Code:          ErrInvalidArgument,
		Message:       "The 'id' parameter must be a string.",
		InvalidParams: map[string]interface{}{"id": actualValue},
	}
}

// validStatusAliases are the non-canonical status aliases accepted by
// ValidateStatus, keyed lowercase. The canonical statuses live in
// db.ValidStatuses.
var validStatusAliases = map[string]bool{
	"pending":     true,
	"in-progress": true,
	"inprogress":  true,
	"completed":   true,
}

// statusAliasCanonical maps each accepted alias to its canonical stored
// status. The canonical values live in db.ValidStatuses.
var statusAliasCanonical = map[string]string{
	"pending":     "todo",
	"in-progress": "in_progress",
	"inprogress":  "in_progress",
	"completed":   "done",
}

// InvalidParamErrorf builds an INVALID_ARGUMENT error carrying one offending
// parameter value.
func InvalidParamErrorf(field string, value interface{}, format string, args ...interface{}) *CLIError {
	return &CLIError{
		Code:          ErrInvalidArgument,
		Message:       fmt.Sprintf(format, args...),
		InvalidParams: map[string]interface{}{field: value},
	}
}

// CanonicalStatus returns the canonical stored status for a canonical value or
// an accepted alias. It reports false for anything else, including "all".
func CanonicalStatus(status string) (string, bool) {
	trimmed := strings.ToLower(strings.TrimSpace(status))
	if slices.Contains(db.ValidStatuses, trimmed) {
		return trimmed, true
	}
	if canonical, ok := statusAliasCanonical[trimmed]; ok {
		return canonical, true
	}
	return "", false
}

// ValidateStatus checks if a status value is valid.
func ValidateStatus(status string) error {
	// Normalize once: both the "all" special case and the alias lookup use the
	// trimmed, lowercased value. The error message keeps the original input.
	trimmed := strings.ToLower(strings.TrimSpace(status))

	// "all" is a special value meaning show all statuses
	if trimmed == "all" {
		return nil
	}

	if validStatusAliases[trimmed] || slices.Contains(db.ValidStatuses, trimmed) {
		return nil
	}

	return ValidationError(
		"status",
		fmt.Sprintf("'%s' is not valid", status),
		fmt.Sprintf("Valid statuses: %s, all (or aliases: pending, in-progress, completed)",
			strings.Join(db.ValidStatuses, ", ")),
	)
}

// validateOptionalText validates an optional text field: empty means absent
// (valid), whitespace-only is invalid.
func validateOptionalText(field, value string) error {
	if value == "" {
		return nil // field is optional
	}
	if strings.TrimSpace(value) == "" {
		return ValidationError(field, "cannot be empty or whitespace", "Provide a valid "+field+" name")
	}
	return nil
}

// ValidateMilestone checks if a milestone is valid.
func ValidateMilestone(milestone string) error {
	return validateOptionalText("milestone", milestone)
}

// ValidateActor checks if an actor is valid.
func ValidateActor(actor string) error {
	return validateOptionalText("actor", actor)
}

// MaxSprintBytes is the maximum sprint length in bytes (SPEC 6.2, 8.3).
const MaxSprintBytes = 64

// ValidateSprint checks an optional sprint value: empty means absent, a
// whitespace-only value is rejected, and the trimmed value must be at most
// MaxSprintBytes bytes with no Unicode control characters.
func ValidateSprint(s string) error {
	if s == "" {
		return nil // field is optional
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return sprintError(s, "cannot be empty or whitespace")
	}
	if len(trimmed) > MaxSprintBytes {
		return sprintError(s, fmt.Sprintf("must be at most %d bytes", MaxSprintBytes))
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return sprintError(s, "must not contain control characters")
		}
	}
	return nil
}

// sprintError builds an INVALID_ARGUMENT error for a bad sprint value and
// carries the raw value in invalid_parameters.
func sprintError(raw, detail string) *CLIError {
	err := ValidationError("sprint", detail, "Provide a valid sprint name")
	err.InvalidParams = map[string]interface{}{"sprint": raw}
	return err
}

// canonicalStatusValue maps a raw status value to its canonical storable
// value. It trims and lowercases first, returns the canonical value for an
// alias, and returns "" for anything unknown (including "all", which is a
// list-only concept).
func canonicalStatusValue(s string) string {
	v := strings.ToLower(strings.TrimSpace(s))
	if slices.Contains(db.ValidStatuses, v) {
		return v
	}
	switch v {
	case "pending":
		return "todo"
	case "in-progress", "inprogress":
		return "in_progress"
	case "completed":
		return "done"
	}
	return ""
}

// validStatusListMessage lists the canonical statuses and the accepted
// aliases for an INVALID_ARGUMENT message.
func validStatusListMessage() string {
	return strings.Join(db.ValidStatuses, ", ") +
		" (or aliases: pending, in-progress, inprogress, completed)"
}

// ValidateStatuses normalizes and validates a list status filter. It accepts
// canonical statuses and the documented aliases, rejects an empty array,
// rejects "all" mixed with any other value (a lone "all" means no filter and
// becomes an empty canonical slice), caps the input at four entries before
// de-duplication, de-duplicates values that normalize to the same canonical
// status (first occurrence wins), and rejects unknown values.
func ValidateStatuses(values []string) ([]string, error) {
	if len(values) == 0 {
		return nil, statusListError(values,
			"The 'status' parameter must not be an empty array. Valid statuses: "+validStatusListMessage()+".")
	}
	if len(values) > 4 {
		return nil, statusListError(values,
			"The 'status' parameter accepts at most 4 values. Valid statuses: "+validStatusListMessage()+".")
	}

	// "all" is only meaningful alone: it means "no status filter".
	hasAll := false
	for _, value := range values {
		if strings.ToLower(strings.TrimSpace(value)) == "all" {
			hasAll = true
			break
		}
	}
	if hasAll {
		if len(values) != 1 {
			return nil, statusListError(values,
				"The 'status' value 'all' may only appear alone. Valid statuses: "+validStatusListMessage()+".")
		}
		return []string{}, nil
	}

	statuses := make([]string, 0, len(values))
	for _, value := range values {
		canonical := canonicalStatusValue(value)
		if canonical == "" {
			return nil, statusListError(value,
				fmt.Sprintf("'%s' is not valid. Valid statuses: %s.", value, validStatusListMessage()))
		}
		if !slices.Contains(statuses, canonical) {
			statuses = append(statuses, canonical)
		}
	}
	return statuses, nil
}

// statusListError builds an INVALID_ARGUMENT error whose invalid_parameters
// carries the raw status value under "status".
func statusListError(value interface{}, message string) *CLIError {
	return &CLIError{
		Code:          ErrInvalidArgument,
		Message:       message,
		InvalidParams: map[string]interface{}{"status": value},
	}
}

// ValidateTitle checks if a title is valid.
func ValidateTitle(title string) error {
	if strings.TrimSpace(title) == "" {
		return ValidationError("title", "cannot be empty", "Provide a valid task title")
	}
	if len(title) > 500 {
		return ValidationError("title", "exceeds maximum length of 500 characters", "Shorten the title")
	}
	return nil
}
