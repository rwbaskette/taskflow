package db

// Portability: the versioned export document and the single-transaction import.
// This file holds only SQL and storage rules. The service layer owns document
// validation and the 64 MiB cap; the database layer assumes a well-formed
// document that is within the size limit.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ImportMode selects how ImportExportDocument treats the two task tables.
type ImportMode string

const (
	// ImportMerge inserts rows whose IDs are absent and applies the conflict
	// policy to existing IDs.
	ImportMerge ImportMode = "merge"
	// ImportReplace deletes every task and deleted-task row first, then
	// inserts the document rows. Log rows are never deleted.
	ImportReplace ImportMode = "replace"
)

// ConflictPolicy selects what a merge import does when an ID already exists.
type ConflictPolicy string

const (
	// ConflictError rolls the whole transaction back with an id_in_use
	// conflict.
	ConflictError ConflictPolicy = "error"
	// ConflictSkip counts the existing row as skipped and continues.
	ConflictSkip ConflictPolicy = "skip"
)

// ExportDocument is the in-memory form of a taskflow export file. The service
// layer shapes the wire document; this type carries the database rows.
type ExportDocument struct {
	Format        string        `json:"format"`
	FormatVersion int           `json:"format_version"`
	ExportedAt    time.Time     `json:"exported_at"`
	SchemaVersion int           `json:"schema_version"`
	Tasks         []Task        `json:"tasks"`
	DeletedTasks  []DeletedTask `json:"deleted_tasks"`
	Logs          []LogEntry    `json:"logs"`
}

// ImportCounts reports how many rows of one section were inserted and skipped.
type ImportCounts struct {
	Inserted int `json:"inserted"`
	Skipped  int `json:"skipped"`
}

// ImportResult reports the outcome of ImportExportDocument for each section.
type ImportResult struct {
	Mode         ImportMode
	Tasks        ImportCounts
	DeletedTasks ImportCounts
	Logs         ImportCounts
}

// ReadExportDocument reads the whole export document with deterministic
// ordering: tasks by id ASC, deleted tasks by deleted_on DESC then id ASC, and
// logs by created ASC then id ASC. usage_events is excluded. Lease state is
// process state, not project data, so every exported task reports a nil
// LeaseUntil. The returned log entries carry their full content.
func (db *DB) ReadExportDocument(now time.Time) (*ExportDocument, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	schemaVersion, err := db.SchemaVersion()
	if err != nil {
		return nil, err
	}

	doc := &ExportDocument{
		Format:        "taskflow-export",
		FormatVersion: 1,
		ExportedAt:    now.UTC().Truncate(time.Second),
		SchemaVersion: schemaVersion,
		Tasks:         []Task{},
		DeletedTasks:  []DeletedTask{},
		Logs:          []LogEntry{},
	}

	taskRows, err := db.conn.Query(`
		SELECT id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, lease_until
		FROM tasks
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to read export tasks: %w", err)
	}
	for taskRows.Next() {
		task, scanErr := scanTask(taskRows)
		if scanErr != nil {
			taskRows.Close()
			return nil, fmt.Errorf("failed to scan export task: %w", scanErr)
		}
		task.LeaseUntil = nil
		doc.Tasks = append(doc.Tasks, task)
	}
	if err := taskRows.Err(); err != nil {
		taskRows.Close()
		return nil, fmt.Errorf("error iterating export tasks: %w", err)
	}
	taskRows.Close()

	deletedRows, err := db.conn.Query(`
		SELECT id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, deleted_on
		FROM deleted_tasks
		ORDER BY deleted_on DESC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to read export deleted tasks: %w", err)
	}
	for deletedRows.Next() {
		deleted, scanErr := scanDeletedTask(deletedRows)
		if scanErr != nil {
			deletedRows.Close()
			return nil, fmt.Errorf("failed to scan export deleted task: %w", scanErr)
		}
		doc.DeletedTasks = append(doc.DeletedTasks, deleted)
	}
	if err := deletedRows.Err(); err != nil {
		deletedRows.Close()
		return nil, fmt.Errorf("error iterating export deleted tasks: %w", err)
	}
	deletedRows.Close()

	logRows, err := db.conn.Query(`
		SELECT id, created, actor, task_id, category, content, metadata
		FROM logs
		ORDER BY created ASC, id ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to read export logs: %w", err)
	}
	for logRows.Next() {
		entry, scanErr := scanLogEntry(logRows)
		if scanErr != nil {
			logRows.Close()
			return nil, fmt.Errorf("failed to scan export log: %w", scanErr)
		}
		doc.Logs = append(doc.Logs, entry)
	}
	if err := logRows.Err(); err != nil {
		logRows.Close()
		return nil, fmt.Errorf("error iterating export logs: %w", err)
	}
	logRows.Close()

	return doc, nil
}

// ImportExportDocument writes a whole export document in one transaction.
//
// merge inserts every row whose ID is absent from its section and applies
// policy to an existing ID. replace deletes every task and deleted-task row
// first, then inserts the document rows; policy is ignored. Log rows are never
// deleted: they always merge by ID and existing IDs are skipped. Imported task
// and deleted-task rows always have lease_until NULL, whatever the document
// says. Version values are inserted as stored. Any error rolls the whole
// transaction back, including a partial replace.
func (db *DB) ImportExportDocument(doc *ExportDocument, mode ImportMode, policy ConflictPolicy) (*ImportResult, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}
	if doc == nil {
		return nil, errors.New("nil export document")
	}
	if mode != ImportMerge && mode != ImportReplace {
		return nil, fmt.Errorf("unsupported import mode %q", mode)
	}

	result := &ImportResult{Mode: mode}

	err := db.withWriteTx(func(tx *sql.Tx) error {
		// Reset the counters on each transaction attempt: withWriteTx may run
		// the body again after a busy error.
		result.Tasks = ImportCounts{}
		result.DeletedTasks = ImportCounts{}
		result.Logs = ImportCounts{}

		if mode == ImportReplace {
			if _, err := tx.Exec(`DELETE FROM tasks`); err != nil {
				return fmt.Errorf("failed to clear tasks: %w", err)
			}
			if _, err := tx.Exec(`DELETE FROM deleted_tasks`); err != nil {
				return fmt.Errorf("failed to clear deleted_tasks: %w", err)
			}
			for i := range doc.Tasks {
				if err := insertTaskTx(tx, &doc.Tasks[i]); err != nil {
					return err
				}
				result.Tasks.Inserted++
			}
			for i := range doc.DeletedTasks {
				if err := insertDeletedTaskTx(tx, &doc.DeletedTasks[i]); err != nil {
					return err
				}
				result.DeletedTasks.Inserted++
			}
		} else {
			for i := range doc.Tasks {
				task := &doc.Tasks[i]
				exists, err := rowExistsTx(tx, "tasks", task.ID)
				if err != nil {
					return err
				}
				if exists {
					if policy == ConflictError {
						return &TaskAlreadyExistsError{ID: task.ID}
					}
					result.Tasks.Skipped++
					continue
				}
				if err := insertTaskTx(tx, task); err != nil {
					return err
				}
				result.Tasks.Inserted++
			}
			for i := range doc.DeletedTasks {
				deleted := &doc.DeletedTasks[i]
				exists, err := rowExistsTx(tx, "deleted_tasks", deleted.ID)
				if err != nil {
					return err
				}
				if exists {
					if policy == ConflictError {
						return &TaskAlreadyExistsError{ID: deleted.ID}
					}
					result.DeletedTasks.Skipped++
					continue
				}
				if err := insertDeletedTaskTx(tx, deleted); err != nil {
					return err
				}
				result.DeletedTasks.Inserted++
			}
		}

		// Logs always merge by ID and are never deleted, whatever the mode.
		for i := range doc.Logs {
			entry := &doc.Logs[i]
			exists, err := rowExistsTx(tx, "logs", entry.ID)
			if err != nil {
				return err
			}
			if exists {
				result.Logs.Skipped++
				continue
			}
			if err := insertLogTx(tx, entry); err != nil {
				return err
			}
			result.Logs.Inserted++
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}

// rowExistsTx reports whether a row with the given ID exists in table. table is
// always one of the fixed internal names, never caller input.
func rowExistsTx(tx *sql.Tx, table, id string) (bool, error) {
	var one int
	err := tx.QueryRow(fmt.Sprintf("SELECT 1 FROM %s WHERE id = ?", table), id).Scan(&one)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, fmt.Errorf("failed to check %s for id %q: %w", table, id, err)
}

// insertTaskTx inserts one task row with the stored version and a NULL lease.
func insertTaskTx(tx *sql.Tx, task *Task) error {
	blockReasons, err := json.Marshal(task.BlockReasons)
	if err != nil {
		return fmt.Errorf("failed to encode block_reasons for %q: %w", task.ID, err)
	}
	_, err = tx.Exec(`
		INSERT INTO tasks (id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, lease_until)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL)
	`,
		task.ID,
		task.Milestone,
		task.Sprint,
		task.Title,
		task.Description,
		task.Status,
		task.Actor,
		string(blockReasons),
		task.Created.UTC().Truncate(time.Second).Format(time.RFC3339),
		task.LastUpdated.UTC().Truncate(time.Second).Format(time.RFC3339),
		task.Version,
	)
	if err != nil {
		return fmt.Errorf("failed to insert task %q: %w", task.ID, err)
	}
	return nil
}

// insertDeletedTaskTx inserts one deleted-task snapshot with the stored version
// and deleted_on value.
func insertDeletedTaskTx(tx *sql.Tx, deleted *DeletedTask) error {
	blockReasons, err := json.Marshal(deleted.BlockReasons)
	if err != nil {
		return fmt.Errorf("failed to encode block_reasons for %q: %w", deleted.ID, err)
	}
	_, err = tx.Exec(`
		INSERT INTO deleted_tasks (id, milestone, sprint, title, description, status, actor, block_reasons, created, last_updated, version, deleted_on)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`,
		deleted.ID,
		deleted.Milestone,
		deleted.Sprint,
		deleted.Title,
		deleted.Description,
		deleted.Status,
		deleted.Actor,
		string(blockReasons),
		deleted.Created.UTC().Truncate(time.Second).Format(time.RFC3339),
		deleted.LastUpdated.UTC().Truncate(time.Second).Format(time.RFC3339),
		deleted.Version,
		deleted.DeletedOn.UTC().Truncate(time.Second).Format(time.RFC3339),
	)
	if err != nil {
		return fmt.Errorf("failed to insert deleted task %q: %w", deleted.ID, err)
	}
	return nil
}

// insertLogTx inserts one log row directly (not through CreateLog, because the
// original ID and created value are kept) so the logs_ai trigger maintains the
// FTS index normally.
func insertLogTx(tx *sql.Tx, entry *LogEntry) error {
	var taskArg any
	if entry.TaskID != "" {
		taskArg = entry.TaskID
	}
	var metadataArg any
	if entry.Metadata != "" {
		metadataArg = entry.Metadata
	}
	_, err := tx.Exec(
		`INSERT INTO logs (id, created, actor, task_id, category, content, metadata) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		entry.ID,
		entry.Created.UTC().Truncate(time.Second).Format(time.RFC3339),
		entry.Actor,
		taskArg,
		entry.Category,
		entry.Content,
		metadataArg,
	)
	if err != nil {
		return fmt.Errorf("failed to insert log %q: %w", entry.ID, err)
	}
	return nil
}
