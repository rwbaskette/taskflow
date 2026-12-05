package service

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

// Task-operation errors (the remaining service-level sentinels).
var (
	ErrMissingBlockReason = errors.New("reason for blocking is required")
	ErrInvalidTimeout     = errors.New("timeout minutes must be a positive integer")
)

// DefaultListLimit is the page size used when list has no limit.
const DefaultListLimit = 20

// MaxListLimit is the largest accepted list page size (SPEC 8.12).
const MaxListLimit = 100

// MaxListOffset is the largest accepted list offset (SPEC 8.12).
const MaxListOffset = 100000

// MaxSprintBytes re-exports the clierr sprint length cap for the service layer
// and its callers.
const MaxSprintBytes = clierr.MaxSprintBytes

// ListTaskResult contains the result of listing tasks
type ListTaskResult struct {
	Tasks   []TaskItem `json:"tasks"`
	Total   int        `json:"total"`
	Limit   int        `json:"limit"`
	Offset  int        `json:"offset"`
	HasMore bool       `json:"has_more"`
	Deleted bool       `json:"deleted,omitempty"`
}

// TaskItem is the single task shape used by every JSON document. Every command
// returns this shape so one parser handles list and every state-changing
// command. Field order is the documented order in SPEC 8.12.
type TaskItem struct {
	ID           string   `json:"id"`
	Milestone    string   `json:"milestone,omitempty"`
	Sprint       string   `json:"sprint,omitempty"`
	Title        string   `json:"title"`
	Description  string   `json:"description,omitempty"`
	Status       string   `json:"status"`
	Actor        string   `json:"actor,omitempty"`
	BlockReasons []string `json:"block_reasons,omitempty"`
	Created      string   `json:"created"`
	LastUpdated  string   `json:"last_updated"`
	Version      int64    `json:"version"`
	LeaseUntil   string   `json:"lease_until,omitempty"`
	DeletedOn    string   `json:"deleted_on,omitempty"`
}

// TaskEnvelope is the JSON success document for state-changing commands.
type TaskEnvelope struct {
	Status    string   `json:"status"`
	Operation string   `json:"operation"`
	Task      TaskItem `json:"task"`
}

// DeleteEnvelope is the JSON success document for delete.
type DeleteEnvelope struct {
	Status    string `json:"status"`
	Operation string `json:"operation"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	DeletedOn string `json:"deleted_on"`
}

// formatTaskTime renders a time as RFC3339 UTC with second precision.
func formatTaskTime(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// FormatTime renders a time as RFC3339 UTC with second precision for JSON
// documents built outside this package (for example delete).
func FormatTime(t time.Time) string {
	return formatTaskTime(t)
}

// TaskToItem maps a database task to the shared JSON task shape.
func TaskToItem(task db.Task) TaskItem {
	item := TaskItem{
		ID:           task.ID,
		Milestone:    task.Milestone,
		Sprint:       task.Sprint,
		Title:        task.Title,
		Description:  task.Description,
		Status:       task.Status,
		Actor:        task.Actor,
		BlockReasons: task.BlockReasons,
		Created:      formatTaskTime(task.Created),
		LastUpdated:  formatTaskTime(task.LastUpdated),
		Version:      task.Version,
	}
	if task.LeaseUntil != nil {
		item.LeaseUntil = formatTaskTime(*task.LeaseUntil)
	}
	return item
}

// AddTaskInput contains the input parameters for adding a task.
type AddTaskInput struct {
	ID          string
	Milestone   string
	Sprint      string
	Title       string
	Description string
	Actor       string
}

// AddTask validates and creates a todo task with version 0. It is the single
// add implementation shared by the CLI and the batch path.
func AddTask(database *db.DB, input *AddTaskInput) (*db.Task, error) {
	if input == nil {
		return nil, clierr.MissingArgumentError("input", "add requires an input document")
	}

	id := strings.TrimSpace(input.ID)
	if id == "" {
		return nil, clierr.MissingIDError()
	}

	milestone := strings.TrimSpace(input.Milestone)
	if err := clierr.ValidateMilestone(milestone); err != nil {
		return nil, err
	}

	sprint := strings.TrimSpace(input.Sprint)
	if err := clierr.ValidateSprint(sprint); err != nil {
		return nil, err
	}

	title := strings.TrimSpace(input.Title)
	if err := clierr.ValidateTitle(title); err != nil {
		return nil, err
	}

	description := strings.TrimSpace(input.Description)
	if description == "" {
		return nil, clierr.MissingArgumentError("description", "description is required in JSON document")
	}

	actor := strings.TrimSpace(input.Actor)
	if err := clierr.ValidateActor(actor); err != nil {
		return nil, err
	}

	task := &db.Task{
		ID:          id,
		Milestone:   milestone,
		Sprint:      sprint,
		Title:       title,
		Description: description,
		Status:      "todo",
		Actor:       actor,
	}

	if err := database.CreateTask(task); err != nil {
		return nil, mapDBError(err)
	}

	return task, nil
}

// ListTasksInput contains the filters for listing tasks. Statuses nil means no
// status filter; a non-nil slice (including an empty array) is validated by
// clierr.ValidateStatuses. Deleted selects the soft-deleted branch.
type ListTasksInput struct {
	ID          string
	Milestone   string
	Sprint      string
	Actor       string
	Statuses    []string
	Query       string
	BlockReason string
	SortBy      string
	Limit       int
	Offset      int
	Deleted     bool
}

// ListTasks is the single list implementation shared by the CLI and the batch
// path. It validates the filters, defaults the page size, builds the database
// filter, and shapes the response. The deleted branch reads deleted_tasks with
// the fixed deleted_on DESC, id ASC ordering and reports Deleted on the
// envelope; a live single-ID lookup reports RESOURCE_NOT_FOUND for a missing or
// soft-deleted ID.
func ListTasks(database *db.DB, input *ListTasksInput) (*ListTaskResult, error) {
	if input == nil {
		return nil, invalidParamError("input", nil, "list requires an input document")
	}

	milestone := strings.TrimSpace(input.Milestone)
	if err := clierr.ValidateMilestone(milestone); err != nil {
		return nil, err
	}

	actor := strings.TrimSpace(input.Actor)
	if err := clierr.ValidateActor(actor); err != nil {
		return nil, err
	}

	id := strings.TrimSpace(input.ID)
	if id != "" {
		if err := clierr.ValidateID(id); err != nil {
			return nil, err
		}
	}

	sortBy := strings.TrimSpace(input.SortBy)
	if sortBy != "" && !slices.Contains(db.ValidSortKeys, sortBy) {
		return nil, clierr.ValidationError("sort-by",
			fmt.Sprintf("'%s' is not valid", sortBy),
			fmt.Sprintf("Valid sort values: %s", strings.Join(db.ValidSortKeys, ", ")))
	}

	blockReason := ""
	if input.BlockReason != "" {
		escaped, err := EscapeBlockReason(input.BlockReason)
		if err != nil {
			return nil, err
		}
		blockReason = escaped
	}

	sprint := strings.TrimSpace(input.Sprint)
	if err := clierr.ValidateSprint(sprint); err != nil {
		return nil, err
	}

	// A nil Statuses slice means "no status filter". A non-nil slice (including
	// an explicitly empty JSON array) is validated; a lone "all" becomes nil.
	var statuses []string
	if input.Statuses != nil {
		validated, err := clierr.ValidateStatuses(input.Statuses)
		if err != nil {
			return nil, err
		}
		statuses = validated
	}

	var queryTerms []string
	if input.Query != "" {
		terms, err := EscapeTaskQuery(input.Query)
		if err != nil {
			return nil, err
		}
		queryTerms = terms
	}

	// The single-ID branch keeps its synthetic envelope and ignores the page
	// window, so limit/offset are not validated on this path.
	if id != "" {
		return listByID(database, id, input.Deleted)
	}

	limit := input.Limit
	if limit < 1 || limit > MaxListLimit {
		return nil, invalidParamError("limit", input.Limit,
			fmt.Sprintf("The 'limit' parameter must be an integer between 1 and %d.", MaxListLimit))
	}

	offset := input.Offset
	if offset < 0 || offset > MaxListOffset {
		return nil, invalidParamError("offset", input.Offset,
			fmt.Sprintf("The 'offset' parameter must be an integer between 0 and %d.", MaxListOffset))
	}

	dbFilter := db.TaskFilter{
		Milestone:   milestone,
		Sprint:      sprint,
		Statuses:    statuses,
		Actor:       actor,
		BlockReason: blockReason,
		QueryTerms:  queryTerms,
		SortBy:      sortBy,
		Limit:       limit,
		Offset:      offset,
	}

	if input.Deleted {
		deleted, err := database.ListDeletedTasks(dbFilter)
		if err != nil {
			return nil, err
		}

		items := make([]TaskItem, 0, len(deleted))
		for _, snapshot := range deleted {
			item := TaskToItem(snapshot.Task)
			item.DeletedOn = formatTaskTime(snapshot.DeletedOn)
			items = append(items, item)
		}

		// The count ignores SortBy, Limit, and Offset.
		dbFilter.SortBy, dbFilter.Limit, dbFilter.Offset = "", 0, 0
		total, err := database.CountDeletedTasks(dbFilter)
		if err != nil {
			return nil, err
		}

		return &ListTaskResult{
			Tasks:   items,
			Total:   total,
			Limit:   limit,
			Offset:  offset,
			HasMore: offset+len(items) < total,
			Deleted: true,
		}, nil
	}

	tasks, err := database.ListTasks(dbFilter)
	if err != nil {
		return nil, err
	}

	items := make([]TaskItem, 0, len(tasks))
	for _, task := range tasks {
		items = append(items, TaskToItem(task))
	}

	// The count ignores SortBy, Limit, and Offset.
	dbFilter.SortBy, dbFilter.Limit, dbFilter.Offset = "", 0, 0
	total, err := database.CountTasks(dbFilter)
	if err != nil {
		return nil, err
	}

	return &ListTaskResult{
		Tasks:   items,
		Total:   total,
		Limit:   limit,
		Offset:  offset,
		HasMore: offset+len(items) < total,
	}, nil
}

// listByID renders the synthetic single-task envelope. The live branch reads
// tasks only; the deleted branch reads deleted_tasks and reports deleted_on.
func listByID(database *db.DB, id string, deleted bool) (*ListTaskResult, error) {
	if deleted {
		snapshots, err := database.ListDeletedTasks(db.TaskFilter{ID: id, Limit: 1})
		if err != nil {
			return nil, err
		}
		if len(snapshots) == 0 {
			return nil, clierr.ResourceNotFoundError("task", id)
		}
		item := TaskToItem(snapshots[0].Task)
		item.DeletedOn = formatTaskTime(snapshots[0].DeletedOn)
		return &ListTaskResult{
			Tasks:   []TaskItem{item},
			Total:   1,
			Limit:   1,
			Offset:  0,
			HasMore: false,
			Deleted: true,
		}, nil
	}

	task, err := database.ReadTask(id)
	if err != nil {
		return nil, mapDBError(err)
	}

	return &ListTaskResult{
		Tasks:   []TaskItem{TaskToItem(*task)},
		Total:   1,
		Limit:   1,
		Offset:  0,
		HasMore: false,
	}, nil
}

// UpdateTaskInput contains the input parameters for updating a task
type UpdateTaskInput struct {
	ID              string
	Title           string
	Description     string
	Milestone       string
	Sprint          string
	Status          string
	Actor           string
	ExpectedVersion *int64
}

// UpdateTask updates an existing task with partial update support: only
// fields that are provided (non-empty) are applied. It reads the row for field
// defaults and lets the SQL statement bump the version, so there is no
// read-then-write version race in this layer. A non-nil ExpectedVersion makes
// the write conditional on the stored version and a mismatch returns
// RESOURCE_CONFLICT.
func UpdateTask(database *db.DB, input *UpdateTaskInput) (*db.Task, error) {
	existingTask, err := database.ReadTask(input.ID)
	if err != nil {
		return nil, mapDBError(err)
	}

	// Apply partial updates only for provided fields
	if input.Title != "" {
		existingTask.Title = input.Title
	}

	if input.Description != "" {
		existingTask.Description = input.Description
	}

	if input.Milestone != "" {
		existingTask.Milestone = input.Milestone
	}

	if input.Sprint != "" {
		if err := clierr.ValidateSprint(input.Sprint); err != nil {
			return nil, err
		}
		existingTask.Sprint = input.Sprint
	}

	if input.Status != "" {
		existingTask.Status = input.Status
	}

	if input.Actor != "" {
		existingTask.Actor = input.Actor
	}

	// A lease survives only while the resulting status is in_progress. Any
	// other status clears it; an in_progress result keeps the stored lease,
	// because update never creates a lease.
	if existingTask.Status != "in_progress" {
		existingTask.LeaseUntil = nil
	}

	// t.Version is left unchanged on purpose: the database bumps it.
	if err := database.UpdateTask(existingTask, input.ExpectedVersion); err != nil {
		return nil, mapDBError(err)
	}

	return existingTask, nil
}

// BlockTaskInput contains the input parameters for blocking a task.
type BlockTaskInput struct {
	ID              string
	Reason          string
	ExpectedVersion *int64
}

// UnblockTaskInput contains the input parameters for unblocking a task.
type UnblockTaskInput struct {
	ID              string
	Description     string
	ExpectedVersion *int64
}

// BlockTask blocks an existing 'todo' or 'in_progress' task with a reason. It
// validates the required reason, then asks the database to append the reason
// to block_reasons atomically. The description is never read or written here.
// The returned task reflects the true stored state.
func BlockTask(database *db.DB, input *BlockTaskInput) (*db.Task, error) {
	if input == nil {
		return nil, clierr.MissingArgumentError("input", "block requires an input document")
	}

	id := strings.TrimSpace(input.ID)
	if id == "" {
		return nil, clierr.MissingIDError()
	}

	reason := strings.TrimSpace(input.Reason)
	if reason == "" {
		return nil, &clierr.CLIError{
			Code:          clierr.ErrMissingArgument,
			Message:       "Missing required argument: reason\nUsage: reason is required to block a task",
			MissingParams: []string{"reason"},
		}
	}
	if len(reason) > MaxBlockReasonBytes {
		return nil, invalidParamError("reason", input.Reason,
			fmt.Sprintf("The 'reason' parameter must be at most %d bytes.", MaxBlockReasonBytes))
	}

	task, err := database.BlockTask(id, reason, input.ExpectedVersion)
	if err != nil {
		return nil, mapDBError(err)
	}

	return task, nil
}

// UnblockTask unblocks a previously blocked task, transitioning it from
// 'blocked' back to 'todo' status. It clears the block_reasons field and
// optionally overwrites the description (when a non-empty description is
// given). The database-level UPDATE includes a WHERE status = 'blocked' guard
// and the optional version guard; the returned task reflects the true stored
// state.
func UnblockTask(database *db.DB, input *UnblockTaskInput) (*db.Task, error) {
	if input == nil {
		return nil, clierr.MissingArgumentError("input", "unblock requires an input document")
	}

	id := strings.TrimSpace(input.ID)
	if id == "" {
		return nil, clierr.MissingIDError()
	}

	task, err := database.UnblockTask(id, strings.TrimSpace(input.Description), input.ExpectedVersion)
	if err != nil {
		return nil, mapDBError(err)
	}

	return task, nil
}

// DeleteTaskResult contains the result of deleting a task
type DeleteTaskResult struct {
	ID        string
	Title     string
	DeletedOn time.Time
}

// DeleteTask soft-deletes a task by moving it to the deleted_tasks table
func DeleteTask(database *db.DB, id string) (*DeleteTaskResult, error) {
	existingTask, err := database.ReadTask(id)
	if err != nil {
		return nil, err
	}

	deletedOn, err := database.SoftDeleteTask(id)
	if err != nil {
		return nil, err
	}

	return &DeleteTaskResult{
		ID:        existingTask.ID,
		Title:     existingTask.Title,
		DeletedOn: deletedOn,
	}, nil
}

// ResetTimedOut finds in-progress tasks with an expired lease (or, when
// unleased, an old last_updated) and atomically resets them to todo status.
// Each returned entry carries the updated task state plus the stored values
// from before the reset, including PreviousOwner.
func ResetTimedOut(database *db.DB, timeoutMinutes int) ([]db.ResetTaskResult, error) {
	if timeoutMinutes <= 0 {
		return nil, ErrInvalidTimeout
	}

	now := time.Now().UTC()
	cutoff := now.Add(-time.Duration(timeoutMinutes) * time.Minute)
	return database.ResetTimedOutTasks(now, cutoff)
}
