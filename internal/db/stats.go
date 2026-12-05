package db

// This file holds the read-only aggregate queries behind `taskflow stats`
// (SPEC 7.1 and 8.14). It contains SQL only; document shaping lives in
// internal/service. Every aggregate is one query and the caller opens the
// database read-only, so nothing here writes.

import (
	"database/sql"
	"fmt"
	"time"
)

const (
	// statsGroupLimit is the maximum number of entries in a group list.
	statsGroupLimit = 20

	// statsTimeLayout is the canonical timestamp layout stored in the file.
	statsTimeLayout = time.RFC3339
)

// GroupCount is one value/count pair in a grouped aggregate.
type GroupCount struct {
	Value string
	Count int
}

// TaskStats holds the aggregate task counts.
type TaskStats struct {
	Total         int
	ByStatus      map[string]int
	ByMilestone   []GroupCount
	BySprint      []GroupCount
	ByActor       []GroupCount
	OmittedGroups int
	// The per-key omitted counters feed the omitted_groups object in the
	// stats document (SPEC 8.14). OmittedGroups is their total.
	OmittedMilestone int
	OmittedSprint    int
	OmittedActor     int
	Leased           int
	ExpiredLeases    int
	AgeBuckets       map[string]int
	OldestCreated    *time.Time
	NewestCreated    *time.Time
}

// DeletedStats holds the aggregate deleted-task counts.
type DeletedStats struct {
	Total           int
	OldestDeletedOn *time.Time
	NewestDeletedOn *time.Time
}

// LogStats holds the aggregate log counts.
type LogStats struct {
	Total         int
	ByCategory    map[string]int
	ByActor       []GroupCount
	OmittedGroups int
	// OmittedActor feeds omitted_groups.actor in the stats document.
	OmittedActor  int
	OldestCreated *time.Time
	NewestCreated *time.Time
}

// DBStats holds the database file facts.
type DBStats struct {
	Path         string
	SizeBytes    int64
	WALSizeBytes int64
	PageCount    int
	FreePages    int
}

// StatsSnapshot is the complete raw aggregate set behind the stats document.
type StatsSnapshot struct {
	SchemaVersion int
	Tasks         TaskStats
	DeletedTasks  DeletedStats
	Logs          LogStats
	Database      DBStats
}

// StatsSnapshot reads every aggregate for `taskflow stats`. It detects the
// schema version first, so a v2 database never has its missing v3 columns
// (version, lease_until) referenced: the lease counts stay zero and the log
// section still reports because logs exist at v2. A v1 database has no log
// table, so its log section stays zero-filled.
func (db *DB) StatsSnapshot(now time.Time) (*StatsSnapshot, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	version, err := db.SchemaVersion()
	if err != nil {
		return nil, err
	}

	now = now.UTC().Truncate(time.Second)
	snapshot := &StatsSnapshot{SchemaVersion: version}

	if err := db.statsTasks(now, version, &snapshot.Tasks); err != nil {
		return nil, err
	}
	if err := db.statsDeletedTasks(&snapshot.DeletedTasks); err != nil {
		return nil, err
	}
	if err := db.statsLogs(version, &snapshot.Logs); err != nil {
		return nil, err
	}
	if err := db.statsDatabase(&snapshot.Database); err != nil {
		return nil, err
	}

	return snapshot, nil
}

// statsTasks fills the task aggregates. The lease query runs only at schema
// version 3 or newer, because lease_until does not exist at v2.
func (db *DB) statsTasks(now time.Time, version int, out *TaskStats) error {
	out.ByStatus = make(map[string]int, len(ValidStatuses))
	for _, status := range ValidStatuses {
		out.ByStatus[status] = 0
	}

	rows, err := db.conn.Query(`SELECT status, COUNT(*) FROM tasks GROUP BY status`)
	if err != nil {
		return fmt.Errorf("count tasks by status: %w", err)
	}
	total := 0
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			rows.Close()
			return fmt.Errorf("scan tasks by status: %w", err)
		}
		total += count
		out.ByStatus[status] = count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("count tasks by status: %w", err)
	}
	rows.Close()
	out.Total = total

	if out.ByMilestone, out.OmittedMilestone, err = db.statsTaskGroup("milestone"); err != nil {
		return err
	}
	if out.BySprint, out.OmittedSprint, err = db.statsTaskGroup("sprint"); err != nil {
		return err
	}
	if out.ByActor, out.OmittedActor, err = db.statsTaskGroup("actor"); err != nil {
		return err
	}
	out.OmittedGroups = out.OmittedMilestone + out.OmittedSprint + out.OmittedActor

	bucketCut1 := now.Add(-24 * time.Hour)
	bucketCut7 := now.Add(-7 * 24 * time.Hour)
	bucketCut30 := now.Add(-30 * 24 * time.Hour)

	out.AgeBuckets = map[string]int{
		"lt_1d":   0,
		"1d_7d":   0,
		"7d_30d":  0,
		"gte_30d": 0,
	}
	var lt1d, d1to7, d7to30, gte30 int
	err = db.conn.QueryRow(`
		SELECT
			COALESCE(SUM(CASE WHEN created >= ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created >= ? AND created < ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created >= ? AND created < ? THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN created < ? THEN 1 ELSE 0 END), 0)
		FROM tasks`,
		bucketCut1.Format(statsTimeLayout),
		bucketCut7.Format(statsTimeLayout), bucketCut1.Format(statsTimeLayout),
		bucketCut30.Format(statsTimeLayout), bucketCut7.Format(statsTimeLayout),
		bucketCut30.Format(statsTimeLayout),
	).Scan(&lt1d, &d1to7, &d7to30, &gte30)
	if err != nil {
		return fmt.Errorf("count task age buckets: %w", err)
	}
	out.AgeBuckets["lt_1d"] = lt1d
	out.AgeBuckets["1d_7d"] = d1to7
	out.AgeBuckets["7d_30d"] = d7to30
	out.AgeBuckets["gte_30d"] = gte30

	var oldest, newest sql.NullString
	if err := db.conn.QueryRow(`SELECT MIN(created), MAX(created) FROM tasks`).Scan(&oldest, &newest); err != nil {
		return fmt.Errorf("read task created bounds: %w", err)
	}
	if out.OldestCreated, err = nullableStatsTime(oldest); err != nil {
		return fmt.Errorf("parse oldest task created: %w", err)
	}
	if out.NewestCreated, err = nullableStatsTime(newest); err != nil {
		return fmt.Errorf("parse newest task created: %w", err)
	}

	if version >= 3 {
		var leased, expired int
		err := db.conn.QueryRow(`
			SELECT
				COALESCE(SUM(CASE WHEN status = 'in_progress' AND lease_until IS NOT NULL THEN 1 ELSE 0 END), 0),
				COALESCE(SUM(CASE WHEN lease_until IS NOT NULL AND lease_until <= ? THEN 1 ELSE 0 END), 0)
			FROM tasks`,
			now.Format(statsTimeLayout),
		).Scan(&leased, &expired)
		if err != nil {
			return fmt.Errorf("count task leases: %w", err)
		}
		out.Leased = leased
		out.ExpiredLeases = expired
	}

	return nil
}

// statsTaskGroup returns the capped, ordered group list for one task column
// and the number of distinct values omitted beyond the cap. NULL and empty
// values are excluded.
func (db *DB) statsTaskGroup(column string) ([]GroupCount, int, error) {
	query := fmt.Sprintf(
		`SELECT %s, COUNT(*) FROM tasks WHERE %s IS NOT NULL AND %s <> '' GROUP BY %s ORDER BY COUNT(*) DESC, %s ASC`,
		column, column, column, column, column,
	)
	rows, err := db.conn.Query(query)
	if err != nil {
		return nil, 0, fmt.Errorf("group tasks by %s: %w", column, err)
	}
	defer rows.Close()

	groups := make([]GroupCount, 0, statsGroupLimit)
	for rows.Next() {
		var group GroupCount
		if err := rows.Scan(&group.Value, &group.Count); err != nil {
			return nil, 0, fmt.Errorf("scan tasks by %s: %w", column, err)
		}
		groups = append(groups, group)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("group tasks by %s: %w", column, err)
	}

	return capStatsGroups(groups)
}

// statsDeletedTasks fills the deleted-task aggregates.
func (db *DB) statsDeletedTasks(out *DeletedStats) error {
	var oldest, newest sql.NullString
	err := db.conn.QueryRow(`SELECT COUNT(*), MIN(deleted_on), MAX(deleted_on) FROM deleted_tasks`).Scan(&out.Total, &oldest, &newest)
	if err != nil {
		return fmt.Errorf("count deleted tasks: %w", err)
	}
	if out.OldestDeletedOn, err = nullableStatsTime(oldest); err != nil {
		return fmt.Errorf("parse oldest deleted_on: %w", err)
	}
	if out.NewestDeletedOn, err = nullableStatsTime(newest); err != nil {
		return fmt.Errorf("parse newest deleted_on: %w", err)
	}
	return nil
}

// statsLogs fills the log aggregates. Before schema version 2 the log table
// does not exist, so the section stays zero-filled.
func (db *DB) statsLogs(version int, out *LogStats) error {
	out.ByCategory = make(map[string]int, len(ValidCategories))
	for _, category := range ValidCategories {
		out.ByCategory[category] = 0
	}
	out.ByActor = make([]GroupCount, 0)

	if version < 2 {
		return nil
	}

	rows, err := db.conn.Query(`SELECT category, COUNT(*) FROM logs GROUP BY category`)
	if err != nil {
		return fmt.Errorf("count logs by category: %w", err)
	}
	for rows.Next() {
		var category string
		var count int
		if err := rows.Scan(&category, &count); err != nil {
			rows.Close()
			return fmt.Errorf("scan logs by category: %w", err)
		}
		out.ByCategory[category] = count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("count logs by category: %w", err)
	}
	rows.Close()

	if out.ByActor, out.OmittedActor, err = db.statsLogGroup("actor"); err != nil {
		return err
	}
	out.OmittedGroups = out.OmittedActor

	var oldest, newest sql.NullString
	if err := db.conn.QueryRow(`SELECT COUNT(*), MIN(created), MAX(created) FROM logs`).Scan(&out.Total, &oldest, &newest); err != nil {
		return fmt.Errorf("count logs: %w", err)
	}
	if out.OldestCreated, err = nullableStatsTime(oldest); err != nil {
		return fmt.Errorf("parse oldest log created: %w", err)
	}
	if out.NewestCreated, err = nullableStatsTime(newest); err != nil {
		return fmt.Errorf("parse newest log created: %w", err)
	}

	return nil
}

// statsLogGroup returns the capped, ordered actor group list for logs and the
// number of distinct values omitted beyond the cap.
func (db *DB) statsLogGroup(column string) ([]GroupCount, int, error) {
	query := fmt.Sprintf(
		`SELECT %s, COUNT(*) FROM logs WHERE %s IS NOT NULL AND %s <> '' GROUP BY %s ORDER BY COUNT(*) DESC, %s ASC`,
		column, column, column, column, column,
	)
	rows, err := db.conn.Query(query)
	if err != nil {
		return nil, 0, fmt.Errorf("group logs by %s: %w", column, err)
	}
	defer rows.Close()

	groups := make([]GroupCount, 0, statsGroupLimit)
	for rows.Next() {
		var group GroupCount
		if err := rows.Scan(&group.Value, &group.Count); err != nil {
			return nil, 0, fmt.Errorf("scan logs by %s: %w", column, err)
		}
		groups = append(groups, group)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("group logs by %s: %w", column, err)
	}

	return capStatsGroups(groups)
}

// capStatsGroups truncates an ordered group list to the stats cap and reports
// how many entries were dropped.
func capStatsGroups(groups []GroupCount) ([]GroupCount, int, error) {
	if groups == nil {
		groups = make([]GroupCount, 0)
	}
	if len(groups) <= statsGroupLimit {
		return groups, 0, nil
	}
	return groups[:statsGroupLimit], len(groups) - statsGroupLimit, nil
}

// statsDatabase fills the database file facts. The pragma helpers have a
// private prefix so they cannot collide with other stats helpers.
func (db *DB) statsDatabase(out *DBStats) error {
	out.Path = db.Path()

	size, walSize, err := db.FileSizes()
	if err != nil {
		return fmt.Errorf("read database sizes: %w", err)
	}
	out.SizeBytes = size
	out.WALSizeBytes = walSize

	if out.PageCount, err = db.statsPragmaPageCount(); err != nil {
		return err
	}
	if out.FreePages, err = db.statsPragmaFreelistCount(); err != nil {
		return err
	}
	return nil
}

// statsPragmaPageCount reads PRAGMA page_count.
func (db *DB) statsPragmaPageCount() (int, error) {
	var count int
	if err := db.conn.QueryRow("PRAGMA page_count").Scan(&count); err != nil {
		return 0, fmt.Errorf("read page_count: %w", err)
	}
	return count, nil
}

// statsPragmaFreelistCount reads PRAGMA freelist_count (the free page count).
func (db *DB) statsPragmaFreelistCount() (int, error) {
	var count int
	if err := db.conn.QueryRow("PRAGMA freelist_count").Scan(&count); err != nil {
		return 0, fmt.Errorf("read freelist_count: %w", err)
	}
	return count, nil
}

// nullableStatsTime converts a nullable timestamp string to *time.Time. A NULL
// result means the table is empty, so it returns nil.
func nullableStatsTime(value sql.NullString) (*time.Time, error) {
	if !value.Valid || value.String == "" {
		return nil, nil
	}
	parsed, err := time.Parse(statsTimeLayout, value.String)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}
