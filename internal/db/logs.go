package db

// This file is the SQL/database layer for the append-only project log. It holds
// only SQL and storage rules; input validation and response shaping live in the
// service layer. The log is append-only: this package deliberately exports no
// update or delete function. The FTS update and delete triggers exist only so a
// future retention path can remove rows out of band without corrupting the
// index (SPEC 6.3).

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// ValidCategories is the fixed set of log categories. The service layer reuses
// it; CreateLog re-checks it as defense in depth.
var ValidCategories = []string{"build", "test", "error", "decision", "note"}

const (
	// logExcerptChars is SPEC 7.4's no-query excerpt length.
	logExcerptChars = 280

	maxLogActorBytes    = 200   // SPEC 6.2: actor maximum
	maxLogContentBytes  = 16384 // SPEC 6.2: content maximum
	maxLogTaskIDBytes   = 128   // SPEC 6.2: task_id maximum
	maxLogMetadataBytes = 4096  // SPEC 6.2: metadata maximum
)

// LogEntry is one append-only process log row.
type LogEntry struct {
	ID       string
	Created  time.Time
	Actor    string
	TaskID   string
	Category string
	Content  string
	Metadata string // compact JSON object text, or ""
}

// LogFilter carries the optional search/tail filters. Query is expected to be
// already escaped by the service layer; the database layer does not modify it.
type LogFilter struct {
	Query    string // already escaped by the service layer
	Category string
	Actor    string
	TaskID   string
	Since    time.Time // zero means unset
	Until    time.Time // zero means unset
	Limit    int
	Offset   int
}

// LogHit is one search result. Entry.Content is always empty because the search
// projection intentionally omits the full content. Score is valid only when the
// filter carried a query.
type LogHit struct {
	Entry         LogEntry
	Excerpt       string
	ContentLength int
	Score         float64 // valid only when Query != ""
}

// logIDFunc is the test seam for ID generation. It is unexported so callers
// cannot replace it from outside the package.
var logIDFunc = generateLogID

// generateLogID returns "log-" plus 16 lowercase hex characters (8 random
// bytes), matching SPEC 6.2.
func generateLogID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("failed to generate log ID: %w", err)
	}
	return "log-" + hex.EncodeToString(b[:]), nil
}

// CreateLog appends one log row. It fills ID, Created, and a default category
// when empty and validates the remaining fields as defense in depth. The AFTER
// INSERT trigger maintains logs_fts; CreateLog never touches the index directly.
func (db *DB) CreateLog(entry *LogEntry) error {
	if db == nil || db.conn == nil {
		return ErrNilDB
	}
	if entry == nil {
		return ErrNilLog
	}

	// Category: trim, lowercase, default to note, then check the fixed set.
	entry.Category = strings.ToLower(strings.TrimSpace(entry.Category))
	if entry.Category == "" {
		entry.Category = "note"
	}
	if !slices.Contains(ValidCategories, entry.Category) {
		return &InvalidLogError{Field: "category", Message: "category must be one of: " + strings.Join(ValidCategories, ", ")}
	}

	// Actor: required, trimmed, bounded.
	entry.Actor = strings.TrimSpace(entry.Actor)
	if entry.Actor == "" {
		return &InvalidLogError{Field: "actor", Message: "actor cannot be empty"}
	}
	if len(entry.Actor) > maxLogActorBytes {
		return &InvalidLogError{Field: "actor", Message: fmt.Sprintf("actor must be at most %d bytes", maxLogActorBytes)}
	}

	// Content: required, trailing whitespace removed, leading preserved,
	// bounded.
	if strings.TrimSpace(entry.Content) == "" {
		return &InvalidLogError{Field: "content", Message: "content cannot be empty"}
	}
	entry.Content = strings.TrimRightFunc(entry.Content, unicode.IsSpace)
	if len(entry.Content) > maxLogContentBytes {
		return &InvalidLogError{Field: "content", Message: fmt.Sprintf("content must be at most %d bytes", maxLogContentBytes)}
	}

	// TaskID: optional; trimmed. No existence check by design (SPEC 6.2).
	entry.TaskID = strings.TrimSpace(entry.TaskID)
	if len(entry.TaskID) > maxLogTaskIDBytes {
		return &InvalidLogError{Field: "task_id", Message: fmt.Sprintf("task_id must be at most %d bytes", maxLogTaskIDBytes)}
	}

	// Metadata: optional JSON object stored as compact text. Arrays, scalars,
	// null, and malformed JSON are rejected.
	var metadataArg any
	if strings.TrimSpace(entry.Metadata) == "" {
		entry.Metadata = ""
		metadataArg = nil
	} else {
		var obj map[string]interface{}
		if err := json.Unmarshal([]byte(strings.TrimSpace(entry.Metadata)), &obj); err != nil || obj == nil {
			return &InvalidLogError{Field: "metadata", Message: "metadata must be a JSON object"}
		}
		compact, err := json.Marshal(obj)
		if err != nil {
			return &InvalidLogError{Field: "metadata", Message: "metadata must be a JSON object"}
		}
		if len(compact) > maxLogMetadataBytes {
			return &InvalidLogError{Field: "metadata", Message: fmt.Sprintf("metadata must be at most %d bytes", maxLogMetadataBytes)}
		}
		entry.Metadata = string(compact)
		metadataArg = entry.Metadata
	}

	// Created: default to now, otherwise normalize to canonical UTC seconds.
	if entry.Created.IsZero() {
		entry.Created = time.Now().UTC().Truncate(time.Second)
	} else {
		entry.Created = entry.Created.UTC().Truncate(time.Second)
	}

	// ID: generate when absent. A caller-supplied ID is honored but never
	// retried on collision; only generated IDs loop (up to 3 attempts).
	generated := entry.ID == ""
	if generated {
		id, err := logIDFunc()
		if err != nil {
			return err
		}
		entry.ID = id
	}

	query := `INSERT INTO logs (id, created, actor, task_id, category, content, metadata) VALUES (?, ?, ?, ?, ?, ?, ?)`

	var taskArg any
	if entry.TaskID != "" {
		taskArg = entry.TaskID
	}

	attempts := 1
	if generated {
		attempts = 3
	}

	var err error
	for attempt := 0; attempt < attempts; attempt++ {
		_, err = db.conn.Exec(query,
			entry.ID,
			entry.Created.Format(time.RFC3339),
			entry.Actor,
			taskArg,
			entry.Category,
			entry.Content,
			metadataArg,
		)
		if err == nil {
			return nil
		}
		if !generated || !strings.Contains(err.Error(), "UNIQUE constraint failed") {
			break
		}
		// Do not regenerate after the final attempt; the loop exits with the
		// last error wrapped below.
		if attempt == attempts-1 {
			break
		}
		id, gerr := logIDFunc()
		if gerr != nil {
			return gerr
		}
		entry.ID = id
	}

	return fmt.Errorf("failed to create log: %w", err)
}

// buildLogWhere builds the " AND ..." filter suffix shared by SearchLogs,
// CountLogs, and TailLogs. Clauses are added only for non-empty values / non-zero
// times, in a fixed order. alias prefixes the columns (for example "l").
//
// Since/Until are formatted with t.UTC().Truncate(time.Second).Format(RFC3339)
// so the comparison is lexicographic against the canonical second-precision
// values stored in logs. RFC3339Nano is deliberately not used: a fractional
// bound would sort incorrectly against the second-precision column.
func buildLogWhere(filter LogFilter, alias string) (string, []any) {
	where := ""
	args := []any{}

	prefix := ""
	if alias != "" {
		prefix = alias + "."
	}

	if filter.Category != "" {
		where += " AND " + prefix + "category = ?"
		args = append(args, filter.Category)
	}
	if filter.Actor != "" {
		where += " AND " + prefix + "actor = ?"
		args = append(args, filter.Actor)
	}
	if filter.TaskID != "" {
		where += " AND " + prefix + "task_id = ?"
		args = append(args, filter.TaskID)
	}
	if !filter.Since.IsZero() {
		where += " AND " + prefix + "created >= ?"
		args = append(args, filter.Since.UTC().Truncate(time.Second).Format(time.RFC3339))
	}
	if !filter.Until.IsZero() {
		where += " AND " + prefix + "created <= ?"
		args = append(args, filter.Until.UTC().Truncate(time.Second).Format(time.RFC3339))
	}

	return where, args
}

// appendLogPagination appends the LIMIT/OFFSET clause, mirroring ListTasks:
// SQLite requires LIMIT whenever OFFSET is present, so an offset-only filter
// uses a large default limit. The 10000 fallback therefore mirrors ListTasks;
// the service layer always supplies a bounded limit, so it is only a safety net.
func appendLogPagination(query string, args []any, filter LogFilter) (string, []any) {
	if filter.Offset > 0 {
		if filter.Limit > 0 {
			query += " LIMIT ?"
			args = append(args, filter.Limit)
		} else {
			query += " LIMIT ?"
			args = append(args, 10000)
		}
		query += " OFFSET ?"
		args = append(args, filter.Offset)
	} else if filter.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, filter.Limit)
	}
	return query, args
}

// SearchLogs returns ranked excerpts. The projection never selects l.content, so
// LogHit.Entry.Content stays empty and results stay cheap. With a query it joins
// logs_fts and orders by bm25, then recency; without a query it returns the
// newest rows ordered by created and rowid.
func (db *DB) SearchLogs(filter LogFilter) ([]LogHit, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	query := strings.TrimSpace(filter.Query)
	args := []any{}

	var q string
	if query != "" {
		q = `SELECT l.id, l.created, l.actor, l.task_id, l.category, l.metadata,
       snippet(logs_fts, 0, '«', '»', '…', 32) AS excerpt,
       length(l.content) AS content_length,
       bm25(logs_fts) AS score
FROM logs_fts
JOIN logs l ON l.rowid = logs_fts.rowid
WHERE logs_fts MATCH ?`
		args = append(args, query)
	} else {
		q = fmt.Sprintf(`SELECT l.id, l.created, l.actor, l.task_id, l.category, l.metadata,
       substr(l.content, 1, %d) AS excerpt,
       length(l.content) AS content_length
FROM logs l
WHERE 1=1`, logExcerptChars)
	}

	where, whereArgs := buildLogWhere(filter, "l")
	q += where
	args = append(args, whereArgs...)

	if query != "" {
		q += " ORDER BY bm25(logs_fts) ASC, l.created DESC, l.rowid DESC"
	} else {
		q += " ORDER BY l.created DESC, l.rowid DESC"
	}

	q, args = appendLogPagination(q, args, filter)

	rows, err := db.conn.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to search logs: %w", err)
	}
	defer rows.Close()

	hits := []LogHit{}
	for rows.Next() {
		hit, err := scanLogHit(rows, query != "")
		if err != nil {
			return nil, fmt.Errorf("failed to scan log: %w", err)
		}
		hits = append(hits, hit)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating logs: %w", err)
	}

	return hits, nil
}

// scanLogHit scans the search projection. withScore is true only for the
// query form, which adds bm25 as the final column.
func scanLogHit(scan interface{ Scan(dest ...any) error }, withScore bool) (LogHit, error) {
	var (
		hit        LogHit
		createdStr string
		taskID     *string
		metadata   *string
	)

	var err error
	if withScore {
		err = scan.Scan(
			&hit.Entry.ID, &createdStr, &hit.Entry.Actor, &taskID,
			&hit.Entry.Category, &metadata, &hit.Excerpt, &hit.ContentLength, &hit.Score,
		)
	} else {
		err = scan.Scan(
			&hit.Entry.ID, &createdStr, &hit.Entry.Actor, &taskID,
			&hit.Entry.Category, &metadata, &hit.Excerpt, &hit.ContentLength,
		)
	}
	if err != nil {
		return LogHit{}, err
	}

	hit.Entry.Created, err = time.Parse(time.RFC3339, createdStr)
	if err != nil {
		return LogHit{}, fmt.Errorf("parse created: %w", err)
	}
	if taskID != nil {
		hit.Entry.TaskID = *taskID
	}
	if metadata != nil {
		hit.Entry.Metadata = *metadata
	}

	return hit, nil
}

// CountLogs returns the total matching rows, ignoring Limit and Offset. It uses
// the same filters as SearchLogs and the same FTS join when a query is present,
// without ORDER BY, LIMIT, or OFFSET.
func (db *DB) CountLogs(filter LogFilter) (int, error) {
	if db == nil || db.conn == nil {
		return 0, ErrNilDB
	}

	query := strings.TrimSpace(filter.Query)
	args := []any{}

	var q string
	if query != "" {
		q = "SELECT COUNT(*) FROM logs_fts JOIN logs l ON l.rowid = logs_fts.rowid WHERE logs_fts MATCH ?"
		args = append(args, query)
	} else {
		q = "SELECT COUNT(*) FROM logs l WHERE 1=1"
	}

	where, whereArgs := buildLogWhere(filter, "l")
	q += where
	args = append(args, whereArgs...)

	var count int
	if err := db.conn.QueryRow(q, args...).Scan(&count); err != nil {
		return 0, fmt.Errorf("failed to count logs: %w", err)
	}

	return count, nil
}

// TailLogs returns the newest full entries, newest first. It reads only logs
// (never logs_fts), applies the non-query filters, and fetches Limit+1 rows so
// the caller can detect "has more"; the probe row is dropped before returning.
// TailLogs is the full-content read tool and includes metadata.
//
// LogFilter.Offset is deliberately ignored because SPEC 10.4 gives tail no
// offset; paging belongs to search. Because the probe row is dropped here,
// callers compute has_more themselves (for example with CountLogs) from the
// returned rows.
func (db *DB) TailLogs(filter LogFilter) ([]LogEntry, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	q := "SELECT l.id, l.created, l.actor, l.task_id, l.category, l.content, l.metadata FROM logs l WHERE 1=1"
	where, args := buildLogWhere(filter, "l")
	q += where
	q += " ORDER BY l.created DESC, l.rowid DESC"

	if filter.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, filter.Limit+1)
	}

	rows, err := db.conn.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to tail logs: %w", err)
	}
	defer rows.Close()

	entries := []LogEntry{}
	for rows.Next() {
		entry, err := scanLogEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan log: %w", err)
		}
		entries = append(entries, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating logs: %w", err)
	}

	// Drop the probe row without exposing it.
	if filter.Limit > 0 && len(entries) > filter.Limit {
		entries = entries[:filter.Limit]
	}

	return entries, nil
}

// scanLogEntry scans the tail projection, which includes the full content and
// metadata.
func scanLogEntry(scan interface{ Scan(dest ...any) error }) (LogEntry, error) {
	var (
		entry      LogEntry
		createdStr string
		taskID     *string
		metadata   *string
	)

	if err := scan.Scan(&entry.ID, &createdStr, &entry.Actor, &taskID, &entry.Category, &entry.Content, &metadata); err != nil {
		return LogEntry{}, err
	}

	var err error
	entry.Created, err = time.Parse(time.RFC3339, createdStr)
	if err != nil {
		return LogEntry{}, fmt.Errorf("parse created: %w", err)
	}
	if taskID != nil {
		entry.TaskID = *taskID
	}
	if metadata != nil {
		entry.Metadata = *metadata
	}

	return entry, nil
}

// RebuildLogIndex rebuilds logs_fts from the logs content table. It is for
// maintenance and tests only and is not wired to the CLI.
func (db *DB) RebuildLogIndex() error {
	if db == nil || db.conn == nil {
		return ErrNilDB
	}

	if _, err := db.conn.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('rebuild')`); err != nil {
		return fmt.Errorf("failed to rebuild log index: %w", err)
	}

	return nil
}
