package db

// This file is the SQL/storage layer for the local usage metrics table
// (usage_events). It holds only SQL and storage rules; environment parsing,
// recording policy, and the export document live in internal/telemetry.
// The table stores counts only: no content, path, task ID, actor, session ID,
// user name, hostname, or device identifier (SPEC 11.1).

import (
	"fmt"
)

// GroupCount is one value/count pair in a grouped snapshot. The stats
// snapshot (SPEC 7.1) uses the same type; it is declared here so the usage
// snapshot compiles without the stats file.

// UsageCommandCount is one command's usage totals.
type UsageCommandCount struct {
	Value    string // canonical operation name
	Count    int
	Failures int
}

// UsageSnapshot is the read-only view of usage_events (SPEC 7.1).
type UsageSnapshot struct {
	Total     int
	Failures  int
	ByCommand []UsageCommandCount
	ByDay     []GroupCount // Value = YYYY-MM-DD
	ByClient  map[string]int
}

// RecordUsage increments the one row for the given day, command, outcome,
// error code, and client. It executes exactly one UPSERT statement.
func (db *DB) RecordUsage(day, command string, success bool, errorCode, client string) error {
	if db == nil || db.conn == nil {
		return ErrNilDB
	}

	successValue := 0
	if success {
		successValue = 1
	}

	const query = `INSERT INTO usage_events (day, command, success, error_code, client, count)
VALUES (?, ?, ?, ?, ?, 1)
ON CONFLICT (day, command, success, error_code, client)
DO UPDATE SET count = count + 1`

	if _, err := db.execWrite(query, day, command, successValue, errorCode, client); err != nil {
		return fmt.Errorf("failed to record usage: %w", err)
	}
	return nil
}

// UsageSnapshot reads usage_events and returns totals grouped by command, day,
// and client. Empty tables yield zero totals and empty non-nil collections.
func (db *DB) UsageSnapshot() (*UsageSnapshot, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	snapshot := &UsageSnapshot{
		ByCommand: []UsageCommandCount{},
		ByDay:     []GroupCount{},
		ByClient:  map[string]int{},
	}

	if err := db.conn.QueryRow(
		`SELECT COALESCE(SUM(count), 0) FROM usage_events`,
	).Scan(&snapshot.Total); err != nil {
		return nil, fmt.Errorf("failed to read usage total: %w", err)
	}

	if err := db.conn.QueryRow(
		`SELECT COALESCE(SUM(count), 0) FROM usage_events WHERE success = 0`,
	).Scan(&snapshot.Failures); err != nil {
		return nil, fmt.Errorf("failed to read usage failures: %w", err)
	}

	cmdRows, err := db.conn.Query(
		`SELECT command,
		        COALESCE(SUM(count), 0) AS total,
		        COALESCE(SUM(CASE WHEN success = 0 THEN count ELSE 0 END), 0) AS failures
		   FROM usage_events
		  GROUP BY command
		  ORDER BY total DESC, command ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to read usage by command: %w", err)
	}
	defer cmdRows.Close()
	for cmdRows.Next() {
		var row UsageCommandCount
		if err := cmdRows.Scan(&row.Value, &row.Count, &row.Failures); err != nil {
			return nil, fmt.Errorf("failed to scan usage by command: %w", err)
		}
		snapshot.ByCommand = append(snapshot.ByCommand, row)
	}
	if err := cmdRows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read usage by command: %w", err)
	}

	dayRows, err := db.conn.Query(
		`SELECT day, COALESCE(SUM(count), 0) AS total
		   FROM usage_events
		  GROUP BY day
		  ORDER BY day ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to read usage by day: %w", err)
	}
	defer dayRows.Close()
	for dayRows.Next() {
		var row GroupCount
		if err := dayRows.Scan(&row.Value, &row.Count); err != nil {
			return nil, fmt.Errorf("failed to scan usage by day: %w", err)
		}
		snapshot.ByDay = append(snapshot.ByDay, row)
	}
	if err := dayRows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read usage by day: %w", err)
	}

	clientRows, err := db.conn.Query(
		`SELECT client, COALESCE(SUM(count), 0)
		   FROM usage_events
		  GROUP BY client`,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to read usage by client: %w", err)
	}
	defer clientRows.Close()
	for clientRows.Next() {
		var client string
		var count int
		if err := clientRows.Scan(&client, &count); err != nil {
			return nil, fmt.Errorf("failed to scan usage by client: %w", err)
		}
		snapshot.ByClient[client] = count
	}
	if err := clientRows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read usage by client: %w", err)
	}

	return snapshot, nil
}
