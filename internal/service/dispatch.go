package service

import (
	"fmt"
	"math"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

// Dispatch runs one batch operation. The op names and the accepted documents
// match the single-shot commands; the returned value is the same typed document
// the command emits.
func Dispatch(database *db.DB, op string, doc map[string]interface{}) (any, error) {
	switch op {
	case "add":
		return dispatchAdd(database, doc)
	case "update":
		return dispatchUpdate(database, doc)
	case "start":
		return dispatchStart(database, doc)
	case "touch":
		return dispatchTouch(database, doc)
	case "complete":
		return dispatchComplete(database, doc)
	case "block":
		return dispatchBlock(database, doc)
	case "unblock":
		return dispatchUnblock(database, doc)
	case "delete":
		return dispatchDelete(database, doc)
	case "restore":
		return dispatchRestore(database, doc)
	case "list":
		return dispatchList(database, doc)
	case "log-add":
		return dispatchLogAdd(database, doc)
	case "log-search":
		return dispatchLogSearch(database, doc)
	case "log-tail":
		return dispatchLogTail(database, doc)
	default:
		return nil, invalidParamError("op", op, "Unknown batch operation: "+op)
	}
}

// DispatchableOps lists the canonical operation names batch accepts.
var DispatchableOps = []string{
	"add", "update", "start", "touch", "complete", "block", "unblock",
	"delete", "restore", "list", "log-add", "log-search", "log-tail",
}

func dispatchAdd(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	milestone, _ := GetStringFieldTrim(doc, "milestone")
	sprint, _ := GetStringFieldTrim(doc, "sprint")
	title, _ := GetStringFieldTrim(doc, "title")
	description, _ := GetStringFieldTrim(doc, "description")
	actor, _ := GetStringFieldTrim(doc, "actor")

	task, err := AddTask(database, &AddTaskInput{
		ID:          id,
		Milestone:   milestone,
		Sprint:      sprint,
		Title:       title,
		Description: description,
		Actor:       actor,
	})
	if err != nil {
		return nil, err
	}
	return &TaskEnvelope{Status: "ok", Operation: "add", Task: TaskToItem(*task)}, nil
}

func dispatchUpdate(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	title, hasTitle := GetStringFieldTrim(doc, "title")
	description, hasDescription := GetStringFieldTrim(doc, "description")
	milestone, hasMilestone := GetStringFieldTrim(doc, "milestone")
	sprint, hasSprint := GetStringFieldTrim(doc, "sprint")
	actor, hasActor := GetStringFieldTrim(doc, "actor")
	status, hasStatus, err := optionalStatus(doc)
	if err != nil {
		return nil, err
	}
	expected, err := optionalExpectedVersion(doc)
	if err != nil {
		return nil, err
	}

	if !hasTitle && !hasDescription && !hasMilestone && !hasSprint && !hasActor && !hasStatus && expected == nil {
		return nil, clierr.MissingArgumentError("update field", "at least one of title, description, status, milestone, sprint, actor, or expected_version is required in JSON")
	}

	task, err := UpdateTask(database, &UpdateTaskInput{
		ID:              id,
		Title:           title,
		Description:     description,
		Milestone:       milestone,
		Sprint:          sprint,
		Status:          status,
		Actor:           actor,
		ExpectedVersion: expected,
	})
	if err != nil {
		return nil, err
	}
	return &TaskEnvelope{Status: "ok", Operation: "update", Task: TaskToItem(*task)}, nil
}

func dispatchStart(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	actor, _ := GetStringFieldTrim(doc, "actor")
	minutes, err := optionalLeaseMinutes(doc)
	if err != nil {
		return nil, err
	}
	expected, err := optionalExpectedVersion(doc)
	if err != nil {
		return nil, err
	}
	task, err := StartTask(database, &StartTaskInput{
		ID:              id,
		Actor:           actor,
		LeaseMinutes:    minutes,
		ExpectedVersion: expected,
	})
	if err != nil {
		return nil, err
	}
	return &TaskEnvelope{Status: "ok", Operation: "start", Task: TaskToItem(*task)}, nil
}

func dispatchTouch(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	actor, _ := GetStringFieldTrim(doc, "actor")
	minutes, err := optionalLeaseMinutes(doc)
	if err != nil {
		return nil, err
	}
	expected, err := optionalExpectedVersion(doc)
	if err != nil {
		return nil, err
	}
	task, err := TouchTask(database, &TouchTaskInput{
		ID:              id,
		Actor:           actor,
		LeaseMinutes:    minutes,
		ExpectedVersion: expected,
	})
	if err != nil {
		return nil, err
	}
	return &TaskEnvelope{Status: "ok", Operation: "touch", Task: TaskToItem(*task)}, nil
}

func dispatchComplete(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	title, _ := GetStringFieldTrim(doc, "title")
	description, _ := GetStringFieldTrim(doc, "description")
	milestone, _ := GetStringFieldTrim(doc, "milestone")
	sprint, _ := GetStringFieldTrim(doc, "sprint")
	actor, _ := GetStringFieldTrim(doc, "actor")
	status, hasStatus, err := optionalStatus(doc)
	if err != nil {
		return nil, err
	}
	if !hasStatus {
		status = "done"
	}
	task, err := UpdateTask(database, &UpdateTaskInput{
		ID:          id,
		Title:       title,
		Description: description,
		Milestone:   milestone,
		Sprint:      sprint,
		Status:      status,
		Actor:       actor,
	})
	if err != nil {
		return nil, err
	}
	return &TaskEnvelope{Status: "ok", Operation: "complete", Task: TaskToItem(*task)}, nil
}

func dispatchBlock(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	reason, _ := GetStringFieldTrim(doc, "reason")
	expected, err := optionalExpectedVersion(doc)
	if err != nil {
		return nil, err
	}
	task, err := BlockTask(database, &BlockTaskInput{ID: id, Reason: reason, ExpectedVersion: expected})
	if err != nil {
		return nil, err
	}
	return &TaskEnvelope{Status: "ok", Operation: "block", Task: TaskToItem(*task)}, nil
}

func dispatchUnblock(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	description := ""
	if raw, exists := doc["description"]; exists {
		s, ok := raw.(string)
		if !ok {
			return nil, invalidParamError("description", raw, "The 'description' parameter must be a string.")
		}
		description = s
	}
	expected, err := optionalExpectedVersion(doc)
	if err != nil {
		return nil, err
	}
	task, err := UnblockTask(database, &UnblockTaskInput{ID: id, Description: description, ExpectedVersion: expected})
	if err != nil {
		return nil, err
	}
	return &TaskEnvelope{Status: "ok", Operation: "unblock", Task: TaskToItem(*task)}, nil
}

func dispatchDelete(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	result, err := DeleteTask(database, id)
	if err != nil {
		return nil, mapDBError(err)
	}
	return &DeleteEnvelope{
		Status:    "ok",
		Operation: "delete",
		ID:        result.ID,
		Title:     result.Title,
		DeletedOn: FormatTime(result.DeletedOn),
	}, nil
}

func dispatchRestore(database *db.DB, doc map[string]interface{}) (any, error) {
	id, err := GetIDField(doc)
	if err != nil {
		return nil, err
	}
	task, err := RestoreTask(database, &RestoreTaskInput{ID: id})
	if err != nil {
		return nil, err
	}
	return &TaskEnvelope{Status: "ok", Operation: "restore", Task: TaskToItem(*task)}, nil
}

func dispatchList(database *db.DB, doc map[string]interface{}) (any, error) {
	input := &ListTasksInput{}
	input.ID, _ = GetStringFieldTrim(doc, "id")
	input.Milestone, _ = GetStringFieldTrim(doc, "milestone")
	input.Sprint, _ = GetStringFieldTrim(doc, "sprint")
	input.Actor, _ = GetStringFieldTrim(doc, "actor")
	input.BlockReason, _ = GetStringFieldTrim(doc, "block_reason")
	input.Query, _ = GetStringFieldTrim(doc, "query")
	input.SortBy, _ = GetStringFieldTrim(doc, "sort_by")

	statuses, err := listStatuses(doc)
	if err != nil {
		return nil, err
	}
	input.Statuses = statuses

	if raw, exists := doc["deleted"]; exists {
		value, ok := GetBoolField(doc, "deleted")
		if !ok {
			return nil, invalidParamError("deleted", raw, "The 'deleted' parameter must be a boolean.")
		}
		input.Deleted = value
	}

	input.Limit = DefaultListLimit
	if raw, exists := doc["limit"]; exists {
		value, ok := GetIntField(doc, "limit")
		if !ok {
			return nil, invalidParamError("limit", raw, "The 'limit' parameter must be an integer.")
		}
		input.Limit = int(value)
	}
	if raw, exists := doc["offset"]; exists {
		value, ok := GetIntField(doc, "offset")
		if !ok {
			return nil, invalidParamError("offset", raw, "The 'offset' parameter must be an integer.")
		}
		input.Offset = int(value)
	}

	return ListTasks(database, input)
}

// logAddOutput is the compact success document for a log-add batch line.
type logAddOutput struct {
	Status   string   `json:"status"`
	ID       string   `json:"id"`
	Created  string   `json:"created"`
	Category string   `json:"category"`
	TaskID   string   `json:"task_id,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
}

func dispatchLogAdd(database *db.DB, doc map[string]interface{}) (any, error) {
	if raw, exists := doc["id"]; exists {
		return nil, invalidParamError("id", raw, "Log IDs are generated by taskflow and cannot be supplied")
	}
	actor, _ := GetStringFieldTrim(doc, "actor")
	taskID, _ := GetStringFieldTrim(doc, "task_id")
	created, _ := GetStringFieldTrim(doc, "created")
	content, _ := doc["content"].(string)
	category, _ := doc["category"].(string)

	metadata, err := ParseMetadataField(doc)
	if err != nil {
		return nil, err
	}

	entry, err := AddLog(database, &AddLogInput{
		Actor:    actor,
		Category: category,
		TaskID:   taskID,
		Content:  content,
		Metadata: metadata,
		Created:  created,
	})
	if err != nil {
		return nil, err
	}

	return &logAddOutput{
		Status:   "ok",
		ID:       entry.ID,
		Created:  formatTaskTime(entry.Created),
		Category: entry.Category,
		TaskID:   entry.TaskID,
		Warnings: ScanForSecrets(entry.Content, entry.Metadata),
	}, nil
}

func dispatchLogSearch(database *db.DB, doc map[string]interface{}) (any, error) {
	query, _ := GetStringFieldTrim(doc, "query")
	category, _ := GetStringFieldTrim(doc, "category")
	actor, _ := GetStringFieldTrim(doc, "actor")
	taskID, _ := GetStringFieldTrim(doc, "task_id")
	since, _ := GetStringFieldTrim(doc, "since")
	until, _ := GetStringFieldTrim(doc, "until")
	limit, err := optionalBatchInt(doc, "limit")
	if err != nil {
		return nil, err
	}
	offset, err := optionalBatchInt(doc, "offset")
	if err != nil {
		return nil, err
	}
	return SearchLogs(database, &SearchLogsInput{
		Query:    query,
		Category: category,
		Actor:    actor,
		TaskID:   taskID,
		Since:    since,
		Until:    until,
		Limit:    limit,
		Offset:   offset,
	})
}

func dispatchLogTail(database *db.DB, doc map[string]interface{}) (any, error) {
	category, _ := GetStringFieldTrim(doc, "category")
	actor, _ := GetStringFieldTrim(doc, "actor")
	taskID, _ := GetStringFieldTrim(doc, "task_id")
	since, _ := GetStringFieldTrim(doc, "since")
	until, _ := GetStringFieldTrim(doc, "until")
	limit, err := optionalBatchInt(doc, "limit")
	if err != nil {
		return nil, err
	}
	return TailLogs(database, &TailLogsInput{
		Category: category,
		Actor:    actor,
		TaskID:   taskID,
		Since:    since,
		Until:    until,
		Limit:    limit,
	})
}

// optionalStatus returns the canonical status when the key is present.
func optionalStatus(doc map[string]interface{}) (string, bool, error) {
	raw, exists := doc["status"]
	if !exists {
		return "", false, nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", false, invalidParamError("status", raw, "The 'status' parameter must be a string.")
	}
	if err := clierr.ValidateStatus(value); err != nil {
		return "", false, err
	}
	canonical, ok := clierr.CanonicalStatus(value)
	if !ok {
		return "", false, invalidParamError("status", value, "The 'status' parameter must be one of: todo, in_progress, done, blocked.")
	}
	return canonical, true, nil
}

// optionalExpectedVersion parses an optional non-negative integer.
func optionalExpectedVersion(doc map[string]interface{}) (*int64, error) {
	raw, exists := doc["expected_version"]
	if !exists {
		return nil, nil
	}
	value, ok := GetIntField(doc, "expected_version")
	if !ok || value < 0 {
		return nil, invalidParamError("expected_version", raw, "The 'expected_version' parameter must be a non-negative integer.")
	}
	return &value, nil
}

// optionalLeaseMinutes parses an optional lease length with the documented
// default and bounds.
func optionalLeaseMinutes(doc map[string]interface{}) (int, error) {
	raw, exists := doc["lease_minutes"]
	if !exists {
		return DefaultLeaseMinutes, nil
	}
	value, ok := GetIntField(doc, "lease_minutes")
	if !ok || value < 1 || value > MaxLeaseMinutes {
		return 0, invalidParamError("lease_minutes", raw,
			fmt.Sprintf("The 'lease_minutes' parameter must be an integer between 1 and %d.", MaxLeaseMinutes))
	}
	return int(value), nil
}

// optionalBatchInt parses an optional integer for the log limit/offset fields.
func optionalBatchInt(doc map[string]interface{}, field string) (int, error) {
	raw, exists := doc[field]
	if !exists {
		return 0, nil
	}
	num, ok := raw.(float64)
	if !ok || math.Trunc(num) != num || num < math.MinInt32 || num > math.MaxInt32 {
		return 0, invalidParamError(field, raw, "The '"+field+"' parameter must be an integer.")
	}
	return int(num), nil
}

// listStatuses accepts a status string or an array of strings; the list
// service normalizes and validates the values.
func listStatuses(doc map[string]interface{}) ([]string, error) {
	raw, exists := doc["status"]
	if !exists {
		return nil, nil
	}
	switch value := raw.(type) {
	case string:
		return []string{value}, nil
	case []interface{}:
		statuses := make([]string, 0, len(value))
		for _, item := range value {
			s, ok := item.(string)
			if !ok {
				return nil, invalidParamError("status", raw, "Every 'status' array element must be a string.")
			}
			statuses = append(statuses, s)
		}
		return statuses, nil
	default:
		return nil, invalidParamError("status", raw, "The 'status' parameter must be a string or an array of strings.")
	}
}
