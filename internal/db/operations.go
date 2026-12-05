package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Task represents a task in the database
type Task struct {
	ID           string     `json:"id"`
	Milestone    string     `json:"milestone,omitempty"`
	Sprint       string     `json:"sprint,omitempty"`
	Title        string     `json:"title"`
	Description  string     `json:"description,omitempty"`
	Status       string     `json:"status"`
	Actor        string     `json:"actor,omitempty"`
	BlockReasons []string   `json:"block_reasons,omitempty"`
	Created      time.Time  `json:"created"`
	LastUpdated  time.Time  `json:"last_updated"`
	Version      int64      `json:"version"`
	LeaseUntil   *time.Time `json:"lease_until,omitempty"`
}

// ValidSortKeys are the canonical sort keys accepted by TaskFilter.SortBy.
var ValidSortKeys = []string{
	"status",
	"milestone",
	"sprint",
	"created",
	"updated",
	"id",
	"title",
	"description",
	"actor",
}

// sortClauses maps each valid sort key to its ORDER BY clause. Keys not in
// the map, including the empty string, fall back to the default clause.
var sortClauses = map[string]string{
	"status":      " ORDER BY status ASC",
	"milestone":   " ORDER BY milestone ASC, last_updated DESC",
	"sprint":      " ORDER BY sprint ASC",
	"created":     " ORDER BY created DESC",
	"updated":     " ORDER BY last_updated DESC",
	"id":          " ORDER BY id ASC",
	"title":       " ORDER BY title ASC",
	"description": " ORDER BY description ASC",
	"actor":       " ORDER BY actor ASC",
}

// sortOrder returns the ORDER BY clause for the given raw sort key.
// Unknown keys (including "") fall back to the default ordering.
func sortOrder(sortBy string) string {
	if clause, ok := sortClauses[sortBy]; ok {
		return clause
	}
	return " ORDER BY last_updated DESC"
}

// DeletedTask is a soft-deleted task snapshot: the task row plus the
// deleted_on timestamp stamped when it moved to deleted_tasks. The snapshot
// has no lease column, so the embedded Task.LeaseUntil is always nil.
type DeletedTask struct {
	Task
	DeletedOn time.Time
}

// TaskFilter contains optional filters for listing tasks
type TaskFilter struct {
	Milestone   string
	Sprint      string
	Statuses    []string // ANDed as status IN (...); empty means any
	Actor       string
	ID          string
	BlockReason string   // already escaped by the service layer
	QueryTerms  []string // already escaped, ANDed one LIKE group per term
	SortBy      string
	Limit       int
	Offset      int
}

// scanTask scans one row of the standard task SELECT (id, milestone, sprint,
// title, description, status, actor, block_reasons, created, last_updated,
// version, lease_until) into a Task. It unmarshals block_reasons (SQL NULL or
// empty means no reasons) and parses created/last_updated/lease_until as
// RFC3339. The DB always writes those timestamps in RFC3339, so a parse
// failure means corrupt data and is propagated.
func scanTask(scan interface{ Scan(dest ...any) error }) (Task, error) {
	var t Task
	var createdStr string
	var lastUpdatedStr string
	var blockReasonsStr *string
	var leaseUntilStr *string

	if err := scan.Scan(
		&t.ID, &t.Milestone, &t.Sprint, &t.Title, &t.Description,
		&t.Status, &t.Actor, &blockReasonsStr, &createdStr, &lastUpdatedStr,
		&t.Version, &leaseUntilStr,
	); err != nil {
		return Task{}, err
	}

	if blockReasonsStr != nil && *blockReasonsStr != "" {
		if err := json.Unmarshal([]byte(*blockReasonsStr), &t.BlockReasons); err != nil {
			return Task{}, fmt.Errorf("parse block_reasons: %w", err)
		}
	}

	var err error
	t.Created, err = time.Parse(time.RFC3339, createdStr)
	if err != nil {
		return Task{}, fmt.Errorf("parse created: %w", err)
	}

	t.LastUpdated, err = time.Parse(time.RFC3339, lastUpdatedStr)
	if err != nil {
		return Task{}, fmt.Errorf("parse last_updated: %w", err)
	}

	if leaseUntilStr != nil && *leaseUntilStr != "" {
		leaseUntil, lerr := time.Parse(time.RFC3339, *leaseUntilStr)
		if lerr != nil {
			return Task{}, fmt.Errorf("parse lease_until: %w", lerr)
		}
		t.LeaseUntil = &leaseUntil
	}

	return t, nil
}

// scanDeletedTask scans one row of the standard deleted-task SELECT (id,
// milestone, sprint, title, description, status, actor, block_reasons, created,
// last_updated, version, deleted_on) into a DeletedTask. It uses the same
// block_reasons JSON decoding as scanTask and parses deleted_on as RFC3339.
// deleted_tasks has no lease column, so LeaseUntil stays nil.
func scanDeletedTask(scan interface{ Scan(dest ...any) error }) (DeletedTask, error) {
	var d DeletedTask
	var createdStr string
	var lastUpdatedStr string
	var deletedOnStr string
	var blockReasonsStr *string

	if err := scan.Scan(
		&d.ID, &d.Milestone, &d.Sprint, &d.Title, &d.Description,
		&d.Status, &d.Actor, &blockReasonsStr, &createdStr, &lastUpdatedStr,
		&d.Version, &deletedOnStr,
	); err != nil {
		return DeletedTask{}, err
	}

	if blockReasonsStr != nil && *blockReasonsStr != "" {
		if err := json.Unmarshal([]byte(*blockReasonsStr), &d.BlockReasons); err != nil {
			return DeletedTask{}, fmt.Errorf("parse block_reasons: %w", err)
		}
	}

	var err error
	d.Created, err = time.Parse(time.RFC3339, createdStr)
	if err != nil {
		return DeletedTask{}, fmt.Errorf("parse created: %w", err)
	}

	d.LastUpdated, err = time.Parse(time.RFC3339, lastUpdatedStr)
	if err != nil {
		return DeletedTask{}, fmt.Errorf("parse last_updated: %w", err)
	}

	d.DeletedOn, err = time.Parse(time.RFC3339, deletedOnStr)
	if err != nil {
		return DeletedTask{}, fmt.Errorf("parse deleted_on: %w", err)
	}

	return d, nil
}

// ValidStatuses are the canonical status values stored in the database.
var ValidStatuses = []string{"todo", "in_progress", "done", "blocked"}

// validateTask validates task data before creation/update
func validateTask(t *Task) error {
	if t == nil {
		return ErrNilTask
	}

	if strings.TrimSpace(t.ID) == "" {
		return &InvalidTaskError{Field: "id", Message: "ID cannot be empty"}
	}

	if strings.TrimSpace(t.Title) == "" {
		return &InvalidTaskError{Field: "title", Message: "title cannot be empty"}
	}

	if !slices.Contains(ValidStatuses, t.Status) {
		return &InvalidTaskError{Field: "status", Message: "status must be one of: " + strings.Join(ValidStatuses, ", ")}
	}

	return nil
}

// CreateTask creates a new task in the database
func (db *DB) CreateTask(t *Task) error {
	if db == nil || db.conn == nil {
		return ErrNilDB
	}

	if err := validateTask(t); err != nil {
		return err
	}

	// Set Created to now if not set
	if t.Created.IsZero() {
		t.Created = time.Now().UTC()
	}
	// Set LastUpdated to now if not set
	if t.LastUpdated.IsZero() {
		t.LastUpdated = time.Now().UTC()
	}

	blockReasonsJSON, _ := json.Marshal(t.BlockReasons)

	query := `
		INSERT INTO tasks (id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, lease_until)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, NULL)
	`

	_, err := db.execWrite(query,
		t.ID,
		t.Milestone,
		t.Sprint,
		t.Title,
		t.Description,
		t.Status,
		t.Actor,
		string(blockReasonsJSON),
		t.Created.Format(time.RFC3339),
		t.LastUpdated.Format(time.RFC3339),
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return &TaskAlreadyExistsError{ID: t.ID}
		}
		return fmt.Errorf("failed to create task: %w", err)
	}

	t.Version = 0
	t.LeaseUntil = nil

	return nil
}

// ReadTask retrieves a task by ID
func (db *DB) ReadTask(id string) (*Task, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	if strings.TrimSpace(id) == "" {
		return nil, ErrInvalidID
	}

	query := `
		SELECT id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, lease_until
		FROM tasks
		WHERE id = ?
	`

	t, err := scanTask(db.conn.QueryRow(query, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &TaskNotFoundError{ID: id}
		}
		return nil, fmt.Errorf("failed to read task: %w", err)
	}

	return &t, nil
}

// UpdateTask updates an existing task and bumps its version. When
// expectedVersion is non-nil the write is conditional on the stored version
// still matching it; a stale expectation returns *VersionConflictError.
func (db *DB) UpdateTask(t *Task, expectedVersion *int64) error {
	if db == nil || db.conn == nil {
		return ErrNilDB
	}

	if err := validateTask(t); err != nil {
		return err
	}

	// Always update LastUpdated to current time
	t.LastUpdated = time.Now().UTC()

	blockReasonsJSON, _ := json.Marshal(t.BlockReasons)

	// A lease survives only while the task stays in_progress. Every other
	// resulting status clears it, and an in_progress row without a stored
	// lease stays unleased (update never creates a lease).
	var leaseArg any
	if t.Status == "in_progress" && t.LeaseUntil != nil {
		leaseArg = formatLeaseTime(*t.LeaseUntil)
	}

	query := `
		UPDATE tasks
		SET milestone = ?, sprint = ?, title = ?, description = ?, status = ?, actor = ?, block_reasons = ?, lease_until = ?, last_updated = ?, version = version + 1
		WHERE id = ?
	`
	args := []any{
		t.Milestone,
		t.Sprint,
		t.Title,
		t.Description,
		t.Status,
		t.Actor,
		string(blockReasonsJSON),
		leaseArg,
		t.LastUpdated.Format(time.RFC3339),
		t.ID,
	}
	if expectedVersion != nil {
		query += " AND version = ?"
		args = append(args, *expectedVersion)
	}

	result, err := db.execWrite(query, args...)
	if err != nil {
		return fmt.Errorf("failed to update task: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		if expectedVersion == nil {
			return &TaskNotFoundError{ID: t.ID}
		}
		current, readErr := db.ReadTask(t.ID)
		if readErr != nil {
			return readErr // *TaskNotFoundError
		}
		return &VersionConflictError{ID: t.ID, Expected: *expectedVersion, Current: current.Version}
	}

	t.Version++
	if t.Status != "in_progress" {
		t.LeaseUntil = nil
	}

	return nil
}

// SoftDeleteTask moves a task to the deleted_tasks table with a deleted_on
// timestamp. One transaction copies the row verbatim (including block_reasons
// and the stored version) and stamps deleted_on, so no pre-read scan or parse
// is needed. It returns the deleted_on value it stored, so callers display
// exactly the timestamp that was persisted instead of guessing their own.
func (db *DB) SoftDeleteTask(id string) (time.Time, error) {
	if db == nil || db.conn == nil {
		return time.Time{}, ErrNilDB
	}

	if strings.TrimSpace(id) == "" {
		return time.Time{}, ErrInvalidID
	}

	deletedOn := time.Now().UTC()
	err := db.withWriteTx(func(tx *sql.Tx) error {
		insertQuery := `
			INSERT OR REPLACE INTO deleted_tasks (id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, deleted_on)
			SELECT id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, ?
			FROM tasks WHERE id = ?
		`
		result, err := tx.Exec(insertQuery, deletedOn.Format(time.RFC3339), id)
		if err != nil {
			return fmt.Errorf("failed to insert into deleted_tasks: %w", err)
		}

		// RowsAffected == 0 means the SELECT matched no row, i.e. the task
		// does not exist.
		rowsAffected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("failed to get rows affected: %w", err)
		}
		if rowsAffected == 0 {
			return &TaskNotFoundError{ID: id}
		}

		if _, err := tx.Exec(`DELETE FROM tasks WHERE id = ?`, id); err != nil {
			return fmt.Errorf("failed to delete from tasks: %w", err)
		}
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}

	return deletedOn, nil
}

// RestoreTask moves a soft-deleted task back into tasks in one transaction
// (SPEC 8.11). It selects the deleted_tasks row, refuses to run when a live row
// already uses the ID (*RestoreConflictError, reason "id_in_use"), inserts the
// snapshot with lease_until NULL, status normalized from 'in_progress' to
// 'todo', last_updated stamped with the current UTC second, and version bumped
// by one, then deletes the snapshot and returns the restored row. A
// unique-constraint failure at the INSERT maps to the same id_in_use conflict
// (defense in depth against a concurrent add).
func (db *DB) RestoreTask(id string) (*Task, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	if strings.TrimSpace(id) == "" {
		return nil, ErrInvalidID
	}

	now := time.Now().UTC().Truncate(time.Second)
	nowStr := now.Format(time.RFC3339)

	var restored Task
	err := db.withWriteTx(func(tx *sql.Tx) error {
		selectQuery := `
			SELECT id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, deleted_on
			FROM deleted_tasks
			WHERE id = ?
		`
		if _, err := scanDeletedTask(tx.QueryRow(selectQuery, id)); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return &TaskNotFoundError{ID: id}
			}
			return fmt.Errorf("failed to read deleted task: %w", err)
		}

		var exists int
		liveErr := tx.QueryRow(`SELECT 1 FROM tasks WHERE id = ?`, id).Scan(&exists)
		if liveErr == nil {
			return &RestoreConflictError{ID: id, Reason: "id_in_use"}
		}
		if !errors.Is(liveErr, sql.ErrNoRows) {
			return fmt.Errorf("failed to check for a live task: %w", liveErr)
		}

		insertQuery := `
			INSERT INTO tasks (id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, lease_until)
			SELECT id, milestone, sprint, title, description,
			       CASE WHEN status = 'in_progress' THEN 'todo' ELSE status END,
			       actor, block_reasons, created, ?, version + 1, NULL
			FROM deleted_tasks
			WHERE id = ?
		`
		if _, err := tx.Exec(insertQuery, nowStr, id); err != nil {
			if strings.Contains(err.Error(), "UNIQUE constraint failed") {
				return &RestoreConflictError{ID: id, Reason: "id_in_use"}
			}
			return fmt.Errorf("failed to restore task: %w", err)
		}

		if _, err := tx.Exec(`DELETE FROM deleted_tasks WHERE id = ?`, id); err != nil {
			return fmt.Errorf("failed to delete restored snapshot: %w", err)
		}

		readQuery := `
			SELECT id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, lease_until
			FROM tasks
			WHERE id = ?
		`
		task, err := scanTask(tx.QueryRow(readQuery, id))
		if err != nil {
			return fmt.Errorf("failed to read restored task: %w", err)
		}
		restored = task
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &restored, nil
}

// ListDeletedTasks retrieves soft-deleted task snapshots with the shared task
// filters (milestone, sprint, status, actor, id, block_reason). SortBy is
// ignored: the fixed order is deleted_on DESC, id ASC, so the newest deletion
// comes first. Limit and Offset behave exactly like ListTasks.
func (db *DB) ListDeletedTasks(filter TaskFilter) ([]DeletedTask, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	query := "SELECT id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, deleted_on FROM deleted_tasks WHERE 1=1"
	where, args := buildTaskWhere(filter)
	query += where
	query += " ORDER BY deleted_on DESC, id ASC"
	query, args = applyPagination(query, args, filter.Limit, filter.Offset)

	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list deleted tasks: %w", err)
	}
	defer rows.Close()

	deleted := make([]DeletedTask, 0)
	for rows.Next() {
		d, err := scanDeletedTask(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan deleted task: %w", err)
		}
		deleted = append(deleted, d)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating deleted tasks: %w", err)
	}

	return deleted, nil
}

// CountDeletedTasks returns the total number of soft-deleted snapshots matching
// the given filter, ignoring Limit, Offset, and SortBy. It mirrors CountTasks
// for the deleted branch of list.
func (db *DB) CountDeletedTasks(filter TaskFilter) (int, error) {
	if db == nil || db.conn == nil {
		return 0, ErrNilDB
	}

	query := "SELECT COUNT(*) FROM deleted_tasks WHERE 1=1"
	where, args := buildTaskWhere(filter)
	query += where

	var count int
	err := db.conn.QueryRow(query, args...).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count deleted tasks: %w", err)
	}

	return count, nil
}

// buildTaskWhere builds the " AND ..." WHERE suffix and query args shared by
// ListTasks and CountTasks so the filter conditions cannot drift apart.
func buildTaskWhere(filter TaskFilter) (string, []interface{}) {
	where := ""
	args := []interface{}{}

	if filter.Milestone != "" {
		where += " AND milestone = ?"
		args = append(args, filter.Milestone)
	}

	if filter.Sprint != "" {
		where += " AND sprint = ?"
		args = append(args, filter.Sprint)
	}

	if len(filter.Statuses) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(filter.Statuses)), ",")
		where += " AND status IN (" + placeholders + ")"
		for _, status := range filter.Statuses {
			args = append(args, status)
		}
	}

	if filter.Actor != "" {
		where += " AND actor = ?"
		args = append(args, filter.Actor)
	}

	if filter.ID != "" {
		where += " AND id = ?"
		args = append(args, filter.ID)
	}

	// block_reason is appended last, after every other filter, so argument
	// binding stays deterministic. The caller already escaped '%', '_', and
	// '\'; the value is a substring match on the stored JSON text.
	if filter.BlockReason != "" {
		where += ` AND block_reasons LIKE ? ESCAPE '\'`
		args = append(args, "%"+filter.BlockReason+"%")
	}

	// One escaped LIKE group per query term, joined with AND, so a multi-term
	// query matches only rows that contain every term.
	for _, term := range filter.QueryTerms {
		where += ` AND (title LIKE ? ESCAPE '\' OR description LIKE ? ESCAPE '\' OR id LIKE ? ESCAPE '\')`
		pattern := "%" + term + "%"
		args = append(args, pattern, pattern, pattern)
	}

	return where, args
}

// applyPagination appends the LIMIT/OFFSET suffix shared by the task and
// deleted-task listings. SQLite requires LIMIT when using OFFSET, so an offset
// without a limit falls back to 10000 rows. A zero limit with a zero offset
// means "no LIMIT".
func applyPagination(query string, args []interface{}, limit, offset int) (string, []interface{}) {
	if offset > 0 {
		if limit > 0 {
			query += " LIMIT ?"
			args = append(args, limit)
		} else {
			// Use a large default limit when only offset is specified
			query += " LIMIT ?"
			args = append(args, 10000)
		}
		query += " OFFSET ?"
		args = append(args, offset)
	} else if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	return query, args
}

// ListTasks retrieves tasks with optional filters
func (db *DB) ListTasks(filter TaskFilter) ([]Task, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	// Build query with filters
	query := "SELECT id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, lease_until FROM tasks WHERE 1=1"
	where, args := buildTaskWhere(filter)
	query += where

	// Apply sorting
	orderBy := sortOrder(filter.SortBy)
	query += orderBy

	// Apply pagination
	query, args = applyPagination(query, args, filter.Limit, filter.Offset)

	rows, err := db.conn.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to list tasks: %w", err)
	}
	defer rows.Close()

	var tasks []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan task: %w", err)
		}

		tasks = append(tasks, t)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating tasks: %w", err)
	}

	// Return empty slice instead of nil for consistency
	if tasks == nil {
		tasks = []Task{}
	}

	return tasks, nil
}

// CountTasks returns the total number of tasks matching the given filter,
// ignoring Limit and Offset. This is used for pagination metadata so that
// callers can know the full result-set size without fetching all rows.
func (db *DB) CountTasks(filter TaskFilter) (int, error) {
	if db == nil || db.conn == nil {
		return 0, ErrNilDB
	}

	// Build the COUNT query using the same WHERE conditions as ListTasks
	// but without ORDER BY, LIMIT, or OFFSET.
	query := "SELECT COUNT(*) FROM tasks WHERE 1=1"
	where, args := buildTaskWhere(filter)
	query += where

	var count int
	err := db.conn.QueryRow(query, args...).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to count tasks: %w", err)
	}

	return count, nil
}

// UnblockTask transitions a task from 'blocked' to 'todo' in one guarded
// UPDATE. The WHERE clause keeps the status = 'blocked' guard and adds the
// version guard when expectedVersion is supplied (SPEC 8.9). block_reasons and
// lease_until are cleared, actor is preserved, the version is bumped, and
// last_updated is stamped with the current UTC time. A non-empty
// newDescription overwrites the description; an empty value preserves it
// through COALESCE(NULL, description).
//
// On 0 rows the row is re-read: a missing row returns *TaskNotFoundError, a
// stored status other than 'blocked' returns *TaskNotBlockedError, and a
// stale expected version returns *VersionConflictError. On success the
// freshly read row is returned.
func (db *DB) UnblockTask(id, newDescription string, expectedVersion *int64) (*Task, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	if strings.TrimSpace(id) == "" {
		return nil, ErrInvalidID
	}

	// An empty description binds an untyped nil so COALESCE keeps the stored
	// text. The same untyped value is bound twice for the version guard; a
	// typed nil *int64 would bind a pointer, not SQL NULL.
	var descriptionArg any
	if newDescription != "" {
		descriptionArg = newDescription
	}
	var expectedVersionArg any
	if expectedVersion != nil {
		expectedVersionArg = *expectedVersion
	}

	query := `
		UPDATE tasks
		SET status = 'todo',
		    block_reasons = NULL,
		    lease_until = NULL,
		    description = COALESCE(?, description),
		    last_updated = ?,
		    version = version + 1
		WHERE id = ?
		  AND status = 'blocked'
		  AND (? IS NULL OR version = ?)
	`

	result, err := db.execWrite(query, descriptionArg, formatLeaseTime(time.Now().UTC()), id, expectedVersionArg, expectedVersionArg)
	if err != nil {
		return nil, fmt.Errorf("failed to unblock task: %w", err)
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
		if task.Status != "blocked" {
			return nil, &TaskNotBlockedError{ID: task.ID, Status: task.Status}
		}
		if expectedVersion != nil && task.Version != *expectedVersion {
			return nil, &VersionConflictError{
				ID:       task.ID,
				Expected: *expectedVersion,
				Current:  task.Version,
			}
		}
		// The row vanished or changed between the UPDATE and the re-read.
		return nil, fmt.Errorf("failed to unblock task %q: no rows affected", id)
	}

	return db.ReadTask(id)
}

// ResetTaskResult pairs a reset task (in its new stored 'todo' state) with the
// stored values from before the reset, so callers can report when the task
// originally entered in_progress and who owned it.
type ResetTaskResult struct {
	Task
	PreviousLastUpdated time.Time
	PreviousVersion     int64
	PreviousOwner       string
	PreviousStatus      string
}

// ResetTimedOutTasks transitions in-progress tasks back to 'todo'. A leased
// task is reset when its lease is expired (lease_until <= now); an unleased
// task is reset only when last_updated is older than unleasedCutoff, so the
// caller's minutes value never shortens a live lease. Each UPDATE guards on
// status = 'in_progress' and the version observed in the candidate scan, so a
// concurrent write wins and the task is skipped without an error. A reset
// clears lease_until, keeps actor (reportable as PreviousOwner), and bumps
// version.
func (db *DB) ResetTimedOutTasks(now, unleasedCutoff time.Time) ([]ResetTaskResult, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	// Limit: 0 records intent: the reaper must never inherit the list default
	// of 20.
	candidates, err := db.ListTasks(TaskFilter{Statuses: []string{"in_progress"}, Limit: 0})
	if err != nil {
		return nil, err
	}

	now = now.UTC().Truncate(time.Second)
	nowStr := now.Format(time.RFC3339)
	results := make([]ResetTaskResult, 0, len(candidates))

	for _, task := range candidates {
		reset := false
		if task.LeaseUntil != nil {
			reset = !task.LeaseUntil.After(now)
		} else {
			reset = task.LastUpdated.Before(unleasedCutoff)
		}
		if !reset {
			continue
		}

		prev := task
		res, err := db.execWrite(
			`UPDATE tasks SET status = 'todo', lease_until = NULL, last_updated = ?, version = version + 1 WHERE id = ? AND status = 'in_progress' AND version = ?`,
			nowStr, prev.ID, prev.Version,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to reset timed-out task %q: %w", prev.ID, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("failed to get rows affected for %q: %w", prev.ID, err)
		}
		if affected == 0 {
			// A concurrent write won; skip safely.
			continue
		}

		task.Status = "todo"
		task.LeaseUntil = nil
		task.LastUpdated = now
		task.Version = prev.Version + 1
		results = append(results, ResetTaskResult{
			Task:                task,
			PreviousLastUpdated: prev.LastUpdated,
			PreviousVersion:     prev.Version,
			PreviousOwner:       prev.Actor,
			PreviousStatus:      prev.Status,
		})
	}

	return results, nil
}
