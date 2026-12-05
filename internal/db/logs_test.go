package db

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// logIDPattern is the SPEC 6.2 log ID format: "log-" plus 16 lowercase hex
// characters.
var logIDPattern = regexp.MustCompile(`^log-[0-9a-f]{16}$`)

// seedLog creates one log row through CreateLog and returns the populated entry.
func seedLog(t *testing.T, database *DB, entry LogEntry) *LogEntry {
	t.Helper()
	e := entry
	if err := database.CreateLog(&e); err != nil {
		t.Fatalf("CreateLog(content=%q): %v", entry.Content, err)
	}
	return &e
}

// logHitIDs returns the reported IDs in result order.
func logHitIDs(hits []LogHit) []string {
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.Entry.ID
	}
	return ids
}

// logHitIDSet returns the reported IDs as a set for order-independent checks.
func logHitIDSet(hits []LogHit) map[string]bool {
	set := map[string]bool{}
	for _, h := range hits {
		set[h.Entry.ID] = true
	}
	return set
}

// TestCreateLog_DefaultsAndPersistence covers generated IDs, defaults, and full
// column persistence.
func TestCreateLog_DefaultsAndPersistence(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	entry := &LogEntry{
		Actor:   "agent:tester",
		Content: "build failed the first time",
	}
	if err := database.CreateLog(entry); err != nil {
		t.Fatalf("CreateLog failed: %v", err)
	}

	if !logIDPattern.MatchString(entry.ID) {
		t.Errorf("ID = %q, want match for %s", entry.ID, logIDPattern)
	}
	if entry.Category != "note" {
		t.Errorf("Category = %q, want default %q", entry.Category, "note")
	}
	if entry.Created.IsZero() {
		t.Error("Created is zero, want generated time")
	}
	if !strings.HasSuffix(entry.Created.Format(time.RFC3339), "Z") {
		t.Errorf("Created = %v, want UTC Z form", entry.Created)
	}
	if entry.Created.Nanosecond() != 0 {
		t.Errorf("Created has %d nanoseconds, want 0", entry.Created.Nanosecond())
	}

	// Verify the raw row, including metadata NULL when absent.
	var (
		createdStr string
		actor      string
		taskID     *string
		category   string
		content    string
		metadata   *string
	)
	if err := database.conn.QueryRow(
		`SELECT created, actor, task_id, category, content, metadata FROM logs WHERE id = ?`,
		entry.ID,
	).Scan(&createdStr, &actor, &taskID, &category, &content, &metadata); err != nil {
		t.Fatalf("read raw log row: %v", err)
	}
	if createdStr != entry.Created.Format(time.RFC3339) {
		t.Errorf("stored created = %q, want %q", createdStr, entry.Created.Format(time.RFC3339))
	}
	if actor != "agent:tester" {
		t.Errorf("stored actor = %q, want %q", actor, "agent:tester")
	}
	if taskID != nil {
		t.Errorf("stored task_id = %q, want SQL NULL", *taskID)
	}
	if category != "note" {
		t.Errorf("stored category = %q, want %q", category, "note")
	}
	if content != "build failed the first time" {
		t.Errorf("stored content = %q", content)
	}
	if metadata != nil {
		t.Errorf("stored metadata = %q, want SQL NULL", *metadata)
	}

	// The same row is readable through TailLogs.
	tail, err := database.TailLogs(LogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("TailLogs failed: %v", err)
	}
	if len(tail) != 1 {
		t.Fatalf("TailLogs returned %d rows, want 1", len(tail))
	}
	if tail[0].ID != entry.ID || tail[0].Content != entry.Content || tail[0].Metadata != "" {
		t.Errorf("TailLogs row = %+v", tail[0])
	}

	// Compact metadata persists as compact JSON text.
	metaEntry := seedLog(t, database, LogEntry{
		Actor:    "agent:meta",
		Content:  "metadata compact check",
		Metadata: `{ "b" : 2, "a" : 1 }`,
	})
	if metaEntry.Metadata != `{"a":1,"b":2}` {
		t.Errorf("compacted Metadata = %q, want %q", metaEntry.Metadata, `{"a":1,"b":2}`)
	}
	var storedMeta *string
	if err := database.conn.QueryRow(`SELECT metadata FROM logs WHERE id = ?`, metaEntry.ID).Scan(&storedMeta); err != nil {
		t.Fatalf("read stored metadata: %v", err)
	}
	if storedMeta == nil || *storedMeta != `{"a":1,"b":2}` {
		t.Errorf("stored metadata = %v, want %q", storedMeta, `{"a":1,"b":2}`)
	}

	// Generated IDs are unique and well formed across many inserts.
	seen := map[string]bool{entry.ID: true, metaEntry.ID: true}
	for i := 0; i < 50; i++ {
		e := seedLog(t, database, LogEntry{
			Actor:   "agent:bulk",
			Content: fmt.Sprintf("bulk insert %d", i),
		})
		if !logIDPattern.MatchString(e.ID) {
			t.Fatalf("bulk ID = %q, want match for %s", e.ID, logIDPattern)
		}
		if seen[e.ID] {
			t.Fatalf("duplicate ID %q generated", e.ID)
		}
		seen[e.ID] = true
	}
}

// TestCreateLog_CollisionRetry covers the generated-ID collision retry and the
// hard failure after 3 attempts.
func TestCreateLog_CollisionRetry(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	const first = "log-00000000000000aa"
	const second = "log-00000000000000bb"

	if _, err := database.conn.Exec(
		`INSERT INTO logs (id, created, actor, category, content) VALUES (?, ?, ?, ?, ?)`,
		first, "2026-01-01T00:00:00Z", "agent:tester", "note", "seed collision row",
	); err != nil {
		t.Fatalf("seed raw colliding row: %v", err)
	}

	original := logIDFunc
	defer func() { logIDFunc = original }()

	ids := []string{first, second}
	index := 0
	logIDFunc = func() (string, error) {
		id := ids[index]
		if index < len(ids)-1 {
			index++
		}
		return id, nil
	}

	entry := &LogEntry{Actor: "agent:tester", Content: "retries on collision"}
	if err := database.CreateLog(entry); err != nil {
		t.Fatalf("CreateLog with collision retry failed: %v", err)
	}
	if entry.ID != second {
		t.Errorf("entry.ID = %q, want %q after retry", entry.ID, second)
	}

	for _, id := range []string{first, second} {
		var count int
		if err := database.conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE id = ?`, id).Scan(&count); err != nil {
			t.Fatalf("count rows for %q: %v", id, err)
		}
		if count != 1 {
			t.Errorf("row count for %q = %d, want 1", id, count)
		}
	}

	// A generator that always returns an existing ID must give up after 3
	// attempts with a wrapped error and must not duplicate or panic.
	attempts := 0
	logIDFunc = func() (string, error) {
		attempts++
		return first, nil
	}
	entry2 := &LogEntry{Actor: "agent:tester", Content: "always collides"}
	err := database.CreateLog(entry2)
	if err == nil {
		t.Fatal("CreateLog with always-colliding generator returned nil error")
	}
	if attempts != 3 {
		t.Errorf("generator called %d times, want 3", attempts)
	}
	if !strings.Contains(err.Error(), "failed to create log") {
		t.Errorf("error = %v, want wrapped 'failed to create log'", err)
	}
	var count int
	if err := database.conn.QueryRow(`SELECT COUNT(*) FROM logs WHERE id = ?`, first).Scan(&count); err != nil {
		t.Fatalf("count rows for %q: %v", first, err)
	}
	if count != 1 {
		t.Errorf("row count for %q after failures = %d, want 1", first, count)
	}
}

// TestCreateLog_TimestampNormalization covers UTC second-precision storage and
// inclusive range filters given in other offsets/fractions.
func TestCreateLog_TimestampNormalization(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	loc := time.FixedZone("UTC+3", 3*3600)
	entry := &LogEntry{
		Created: time.Date(2026, 3, 4, 5, 6, 7, 900000000, loc),
		Actor:   "agent:clock",
		Content: "timestamp normalization check",
	}
	if err := database.CreateLog(entry); err != nil {
		t.Fatalf("CreateLog failed: %v", err)
	}

	want := time.Date(2026, 3, 4, 2, 6, 7, 0, time.UTC)
	if !entry.Created.Equal(want) {
		t.Errorf("Created = %v, want %v", entry.Created, want)
	}
	if entry.Created.Nanosecond() != 0 {
		t.Errorf("Created nanoseconds = %d, want 0", entry.Created.Nanosecond())
	}
	var stored string
	if err := database.conn.QueryRow(`SELECT created FROM logs WHERE id = ?`, entry.ID).Scan(&stored); err != nil {
		t.Fatalf("read stored created: %v", err)
	}
	if stored != "2026-03-04T02:06:07Z" {
		t.Errorf("stored created = %q, want %q", stored, "2026-03-04T02:06:07Z")
	}

	// Window seeds at 10:00, 11:00, 12:00 UTC, isolated by actor.
	base := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		seedLog(t, database, LogEntry{
			Created: base.Add(time.Duration(i) * time.Hour),
			Actor:   "agent:window",
			Content: fmt.Sprintf("window entry %d", i),
		})
	}

	// 13:00+02:00 with a fraction truncates to 11:00 UTC.
	since := time.Date(2026, 5, 1, 13, 0, 0, 800000000, time.FixedZone("UTC+2", 2*3600))
	// 06:00-05:00 with a fraction truncates to 11:00 UTC.
	until := time.Date(2026, 5, 1, 6, 0, 0, 500000000, time.FixedZone("UTC-5", -5*3600))

	sinceHits, err := database.SearchLogs(LogFilter{Actor: "agent:window", Since: since, Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs(since) failed: %v", err)
	}
	if len(sinceHits) != 2 {
		t.Errorf("since filter returned %d rows, want 2", len(sinceHits))
	}

	untilHits, err := database.SearchLogs(LogFilter{Actor: "agent:window", Until: until, Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs(until) failed: %v", err)
	}
	if len(untilHits) != 2 {
		t.Errorf("until filter returned %d rows, want 2", len(untilHits))
	}

	bothHits, err := database.SearchLogs(LogFilter{Actor: "agent:window", Since: since, Until: until, Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs(since+until) failed: %v", err)
	}
	if len(bothHits) != 1 {
		t.Errorf("since+until filter returned %d rows, want 1", len(bothHits))
	}
}

// TestCreateLog_FTSRoundTrip proves a CreateLog row is indexed by the trigger.
func TestCreateLog_FTSRoundTrip(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	entry := seedLog(t, database, LogEntry{
		Actor:   "agent:fts",
		Content: "the zorptastic linker failure",
	})

	hits, err := database.SearchLogs(LogFilter{Query: "zorptastic", Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs failed: %v", err)
	}
	if len(hits) != 1 || hits[0].Entry.ID != entry.ID {
		t.Fatalf("SearchLogs by query = %v, want the seeded row", logHitIDs(hits))
	}
	if hits[0].Entry.Content != "" {
		t.Errorf("Entry.Content = %q, want empty in the search projection", hits[0].Entry.Content)
	}

	var count int
	if err := database.conn.QueryRow(`SELECT COUNT(*) FROM logs_fts WHERE logs_fts MATCH ?`, "zorptastic").Scan(&count); err != nil {
		t.Fatalf("raw FTS MATCH failed: %v", err)
	}
	if count != 1 {
		t.Errorf("raw logs_fts MATCH count = %d, want 1", count)
	}
}

// TestLogFTS_TriggerSync covers out-of-band UPDATE and DELETE synchronization.
func TestLogFTS_TriggerSync(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	entry := seedLog(t, database, LogEntry{
		Actor:   "agent:trigger",
		Content: "frobnicated alphaone marker",
	})

	hits, err := database.SearchLogs(LogFilter{Query: "alphaone", Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs(alphaone) failed: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("alphaone matches = %d, want 1", len(hits))
	}

	if _, err := database.conn.Exec(`UPDATE logs SET content = ? WHERE id = ?`, "frobnicated betawo marker", entry.ID); err != nil {
		t.Fatalf("out-of-band UPDATE failed: %v", err)
	}

	oldHits, err := database.SearchLogs(LogFilter{Query: "alphaone", Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs(alphaone after update) failed: %v", err)
	}
	if len(oldHits) != 0 {
		t.Errorf("alphaone matches after update = %d, want 0", len(oldHits))
	}
	newHits, err := database.SearchLogs(LogFilter{Query: "betawo", Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs(betawo after update) failed: %v", err)
	}
	if len(newHits) != 1 {
		t.Errorf("betawo matches after update = %d, want 1", len(newHits))
	}

	if _, err := database.conn.Exec(`DELETE FROM logs WHERE id = ?`, entry.ID); err != nil {
		t.Fatalf("out-of-band DELETE failed: %v", err)
	}
	deletedHits, err := database.SearchLogs(LogFilter{Query: "betawo", Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs(betawo after delete) failed: %v", err)
	}
	if len(deletedHits) != 0 {
		t.Errorf("betawo matches after delete = %d, want 0", len(deletedHits))
	}
}

// TestLogFTS_IntegrityCheckAfterMixed covers FTS integrity after mixed writes.
func TestLogFTS_IntegrityCheckAfterMixed(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	a := seedLog(t, database, LogEntry{Actor: "agent:integrity", Content: "integrity alpha"})
	seedLog(t, database, LogEntry{Actor: "agent:integrity", Content: "integrity beta"})
	c := seedLog(t, database, LogEntry{Actor: "agent:integrity", Content: "integrity gamma"})

	if _, err := database.conn.Exec(`UPDATE logs SET content = ? WHERE id = ?`, "integrity delta", a.ID); err != nil {
		t.Fatalf("out-of-band UPDATE failed: %v", err)
	}
	if _, err := database.conn.Exec(`DELETE FROM logs WHERE id = ?`, c.ID); err != nil {
		t.Fatalf("out-of-band DELETE failed: %v", err)
	}

	if _, err := database.conn.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("integrity-check failed: %v", err)
	}
}

// TestSearchLogs_Filters covers each filter singly, in combination, and with a
// query, plus excerpt and projection rules.
func TestSearchLogs_Filters(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	e1 := seedLog(t, database, LogEntry{
		Created: base.Add(1 * time.Hour), Actor: "agent:alpha", Category: "build",
		TaskID: "task-1", Content: "first build failure linker",
	})
	e2 := seedLog(t, database, LogEntry{
		Created: base.Add(2 * time.Hour), Actor: "agent:beta", Category: "test",
		TaskID: "task-2", Content: "second test failure",
	})
	e3 := seedLog(t, database, LogEntry{
		Created: base.Add(3 * time.Hour), Actor: "agent:alpha", Category: "test",
		TaskID: "task-1", Content: "third test passed",
	})
	e4 := seedLog(t, database, LogEntry{
		Created: base.Add(4 * time.Hour), Actor: "agent:gamma", Category: "note",
		Content: "fourth note arbitrary",
	})

	t.Run("category", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Category: "test", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		set := logHitIDSet(hits)
		if len(hits) != 2 || !set[e2.ID] || !set[e3.ID] {
			t.Errorf("category filter IDs = %v, want %v,%v", logHitIDs(hits), e2.ID, e3.ID)
		}
	})

	t.Run("actor", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Actor: "agent:alpha", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		set := logHitIDSet(hits)
		if len(hits) != 2 || !set[e1.ID] || !set[e3.ID] {
			t.Errorf("actor filter IDs = %v, want %v,%v", logHitIDs(hits), e1.ID, e3.ID)
		}
	})

	t.Run("task_id", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{TaskID: "task-1", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		set := logHitIDSet(hits)
		if len(hits) != 2 || !set[e1.ID] || !set[e3.ID] {
			t.Errorf("task_id filter IDs = %v, want %v,%v", logHitIDs(hits), e1.ID, e3.ID)
		}
	})

	t.Run("since", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Since: base.Add(2 * time.Hour), Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		set := logHitIDSet(hits)
		if len(hits) != 3 || !set[e2.ID] || !set[e3.ID] || !set[e4.ID] {
			t.Errorf("since filter IDs = %v, want three newest", logHitIDs(hits))
		}
	})

	t.Run("until", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Until: base.Add(2 * time.Hour), Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		set := logHitIDSet(hits)
		if len(hits) != 2 || !set[e1.ID] || !set[e2.ID] {
			t.Errorf("until filter IDs = %v, want %v,%v", logHitIDs(hits), e1.ID, e2.ID)
		}
	})

	t.Run("combination", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Category: "test", Actor: "agent:alpha", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		if len(hits) != 1 || hits[0].Entry.ID != e3.ID {
			t.Errorf("combination IDs = %v, want %v", logHitIDs(hits), e3.ID)
		}
	})

	t.Run("query_with_filters", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Query: "failure", Category: "build", TaskID: "task-1", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		if len(hits) != 1 || hits[0].Entry.ID != e1.ID {
			t.Errorf("query+filter IDs = %v, want %v", logHitIDs(hits), e1.ID)
		}
	})

	t.Run("no_result_is_non_nil", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Query: "zzzunfindable", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		if hits == nil {
			t.Fatal("SearchLogs returned nil, want non-nil empty slice")
		}
		if len(hits) != 0 {
			t.Errorf("unfindable query returned %d hits, want 0", len(hits))
		}
	})

	t.Run("excerpt_markers", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Query: "linker", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		if len(hits) != 1 {
			t.Fatalf("linker hits = %d, want 1", len(hits))
		}
		if !strings.Contains(hits[0].Excerpt, "«") || !strings.Contains(hits[0].Excerpt, "»") {
			t.Errorf("excerpt %q does not contain snippet markers", hits[0].Excerpt)
		}
		if hits[0].Entry.Content != "" {
			t.Errorf("Entry.Content = %q, want empty in search projection", hits[0].Entry.Content)
		}
		if hits[0].Excerpt == "" {
			t.Error("excerpt is empty, want snippet text")
		}
		wantLen := utf8.RuneCountInString(e1.Content)
		if hits[0].ContentLength != wantLen {
			t.Errorf("ContentLength = %d, want %d", hits[0].ContentLength, wantLen)
		}
	})

	t.Run("no_query_excerpt_and_score", func(t *testing.T) {
		longContent := strings.Repeat("y", 300) + " tailmarker"
		seedLog(t, database, LogEntry{Actor: "agent:long", Content: longContent})
		hits, err := database.SearchLogs(LogFilter{Actor: "agent:long", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		if len(hits) != 1 {
			t.Fatalf("long-content hits = %d, want 1", len(hits))
		}
		if got := utf8.RuneCountInString(hits[0].Excerpt); got != logExcerptChars {
			t.Errorf("excerpt length = %d, want %d", got, logExcerptChars)
		}
		if hits[0].Score != 0 {
			t.Errorf("Score = %v, want 0 without a query", hits[0].Score)
		}
	})
}

// TestSearchLogs_Ordering covers deterministic ordering with and without a query.
func TestSearchLogs_Ordering(t *testing.T) {
	t.Run("no_query_equal_created_rowid_desc", func(t *testing.T) {
		database := setupTestDB(t)
		defer teardownTestDB(t, database)

		created := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
		first := seedLog(t, database, LogEntry{Created: created, Actor: "agent:order", Content: "order equal created first"})
		second := seedLog(t, database, LogEntry{Created: created, Actor: "agent:order", Content: "order equal created second"})

		hits, err := database.SearchLogs(LogFilter{Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		if len(hits) != 2 {
			t.Fatalf("hits = %d, want 2", len(hits))
		}
		if hits[0].Entry.ID != second.ID || hits[1].Entry.ID != first.ID {
			t.Errorf("order = %v, want later row first (%v, %v)", logHitIDs(hits), second.ID, first.ID)
		}
	})

	t.Run("query_higher_term_frequency_first", func(t *testing.T) {
		database := setupTestDB(t)
		defer teardownTestDB(t, database)

		seedLog(t, database, LogEntry{Actor: "agent:rank", Content: "needle haystack single"})
		high := seedLog(t, database, LogEntry{Actor: "agent:rank", Content: "needle needle needle repeated"})

		hits, err := database.SearchLogs(LogFilter{Query: "needle", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		if len(hits) != 2 {
			t.Fatalf("hits = %d, want 2", len(hits))
		}
		if hits[0].Entry.ID != high.ID {
			t.Errorf("first hit = %q, want higher-frequency doc %q", hits[0].Entry.ID, high.ID)
		}
	})

	t.Run("query_tie_rowid_desc", func(t *testing.T) {
		database := setupTestDB(t)
		defer teardownTestDB(t, database)

		created := time.Date(2026, 7, 2, 0, 0, 0, 0, time.UTC)
		first := seedLog(t, database, LogEntry{Created: created, Actor: "agent:tie", Content: "needle tie breaker"})
		second := seedLog(t, database, LogEntry{Created: created, Actor: "agent:tie", Content: "needle tie breaker"})

		hits, err := database.SearchLogs(LogFilter{Query: "needle", Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs failed: %v", err)
		}
		if len(hits) != 2 {
			t.Fatalf("hits = %d, want 2", len(hits))
		}
		if hits[0].Entry.ID != second.ID || hits[1].Entry.ID != first.ID {
			t.Errorf("tie order = %v, want later row first (%v, %v)", logHitIDs(hits), second.ID, first.ID)
		}
	})
}

// TestSearchLogs_Pagination covers limit/offset with and without a query.
func TestSearchLogs_Pagination(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	base := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	ids := make([]string, 5)
	for i := 0; i < 5; i++ {
		e := seedLog(t, database, LogEntry{
			Created: base.Add(time.Duration(i) * time.Hour),
			Actor:   "agent:page",
			Content: fmt.Sprintf("paged needle item %d", i),
		})
		ids[i] = e.ID
	}

	total, err := database.CountLogs(LogFilter{})
	if err != nil {
		t.Fatalf("CountLogs failed: %v", err)
	}
	if total != 5 {
		t.Errorf("CountLogs = %d, want 5", total)
	}

	firstPage, err := database.SearchLogs(LogFilter{Limit: 2, Offset: 0})
	if err != nil {
		t.Fatalf("SearchLogs page 0 failed: %v", err)
	}
	if len(firstPage) != 2 || firstPage[0].Entry.ID != ids[4] || firstPage[1].Entry.ID != ids[3] {
		t.Errorf("page 0 IDs = %v, want [%v %v]", logHitIDs(firstPage), ids[4], ids[3])
	}

	lastPage, err := database.SearchLogs(LogFilter{Limit: 2, Offset: 4})
	if err != nil {
		t.Fatalf("SearchLogs last page failed: %v", err)
	}
	if len(lastPage) != 1 || lastPage[0].Entry.ID != ids[0] {
		t.Errorf("last page IDs = %v, want [%v]", logHitIDs(lastPage), ids[0])
	}

	past, err := database.SearchLogs(LogFilter{Limit: 2, Offset: 10})
	if err != nil {
		t.Fatalf("SearchLogs past end failed: %v", err)
	}
	if past == nil {
		t.Fatal("offset past end returned nil, want non-nil empty slice")
	}
	if len(past) != 0 {
		t.Errorf("offset past end returned %d rows, want 0", len(past))
	}

	queryTotal, err := database.CountLogs(LogFilter{Query: "needle"})
	if err != nil {
		t.Fatalf("CountLogs(query) failed: %v", err)
	}
	if queryTotal != 5 {
		t.Errorf("CountLogs(query) = %d, want 5", queryTotal)
	}
	queryPage, err := database.SearchLogs(LogFilter{Query: "needle", Limit: 2, Offset: 1})
	if err != nil {
		t.Fatalf("SearchLogs(query page) failed: %v", err)
	}
	if len(queryPage) != 2 {
		t.Errorf("query page length = %d, want 2", len(queryPage))
	}
	queryPast, err := database.SearchLogs(LogFilter{Query: "needle", Limit: 2, Offset: 10})
	if err != nil {
		t.Fatalf("SearchLogs(query past end) failed: %v", err)
	}
	if queryPast == nil || len(queryPast) != 0 {
		t.Errorf("query offset past end = %v, want non-nil empty slice", logHitIDs(queryPast))
	}
}

// TestCountLogs_MatchesSearchLength checks CountLogs equals the unpaged search
// length with and without a query.
func TestCountLogs_MatchesSearchLength(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	base := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 6; i++ {
		category := "note"
		content := fmt.Sprintf("count filler %d", i)
		if i%2 == 0 {
			category = "build"
			content = fmt.Sprintf("count halcyon %d", i)
		}
		seedLog(t, database, LogEntry{
			Created:  base.Add(time.Duration(i) * time.Hour),
			Actor:    "agent:count",
			Category: category,
			Content:  content,
		})
	}

	for _, filter := range []LogFilter{
		{Limit: 1000},
		{Query: "halcyon", Limit: 1000},
	} {
		count, err := database.CountLogs(filter)
		if err != nil {
			t.Fatalf("CountLogs(%+v) failed: %v", filter, err)
		}
		hits, err := database.SearchLogs(filter)
		if err != nil {
			t.Fatalf("SearchLogs(%+v) failed: %v", filter, err)
		}
		if count != len(hits) {
			t.Errorf("CountLogs(%+v) = %d, len(SearchLogs) = %d", filter, count, len(hits))
		}
	}
}

// TestTailLogs covers newest-first ordering, filters, the probe row, and full
// content/metadata.
func TestTailLogs(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	ids := make([]string, 5)
	for i := 0; i < 5; i++ {
		category := "note"
		if i == 0 {
			category = "error"
		}
		metadata := ""
		if i == 4 {
			metadata = `{"k":4}`
		}
		e := seedLog(t, database, LogEntry{
			Created:  base.Add(time.Duration(i) * time.Hour),
			Actor:    "agent:tail",
			Category: category,
			Content:  fmt.Sprintf("tail item %d", i),
			Metadata: metadata,
		})
		ids[i] = e.ID
	}

	// Limit N-1: the probe row is fetched but dropped, and the oldest is absent.
	page, err := database.TailLogs(LogFilter{Limit: 4})
	if err != nil {
		t.Fatalf("TailLogs limit 4 failed: %v", err)
	}
	if len(page) != 4 {
		t.Fatalf("TailLogs limit 4 returned %d rows, want 4", len(page))
	}
	if page[0].ID != ids[4] {
		t.Errorf("newest row = %q, want %q", page[0].ID, ids[4])
	}
	for _, entry := range page {
		if entry.ID == ids[0] {
			t.Error("oldest row returned; probe row was not dropped")
		}
	}

	// Limit >= N: every row is returned.
	all, err := database.TailLogs(LogFilter{Limit: 10})
	if err != nil {
		t.Fatalf("TailLogs limit 10 failed: %v", err)
	}
	if len(all) != 5 {
		t.Errorf("TailLogs limit 10 returned %d rows, want 5", len(all))
	}

	// Full content and metadata are present.
	newest, err := database.TailLogs(LogFilter{Limit: 1})
	if err != nil {
		t.Fatalf("TailLogs limit 1 failed: %v", err)
	}
	if len(newest) != 1 {
		t.Fatalf("TailLogs limit 1 returned %d rows, want 1", len(newest))
	}
	if newest[0].Content != "tail item 4" {
		t.Errorf("Content = %q, want full content", newest[0].Content)
	}
	if newest[0].Metadata != `{"k":4}` {
		t.Errorf("Metadata = %q, want %q", newest[0].Metadata, `{"k":4}`)
	}

	// Non-query filters apply.
	errorsOnly, err := database.TailLogs(LogFilter{Category: "error", Limit: 10})
	if err != nil {
		t.Fatalf("TailLogs category failed: %v", err)
	}
	if len(errorsOnly) != 1 || errorsOnly[0].ID != ids[0] {
		t.Errorf("category tail IDs = %v, want [%v]", logHitIDsFromEntries(errorsOnly), ids[0])
	}
}

// logHitIDsFromEntries returns entry IDs for error messages.
func logHitIDsFromEntries(entries []LogEntry) []string {
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.ID
	}
	return ids
}

// TestRebuildLogIndex covers restoring matches after simulated index loss.
func TestRebuildLogIndex(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	seedLog(t, database, LogEntry{Actor: "agent:rebuild", Content: "rebuildterm one"})
	seedLog(t, database, LogEntry{Actor: "agent:rebuild", Content: "rebuildterm two"})

	before, err := database.SearchLogs(LogFilter{Query: "rebuildterm", Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs before loss failed: %v", err)
	}
	if len(before) != 2 {
		t.Fatalf("before loss matches = %d, want 2", len(before))
	}

	// Simulate index loss. Do not DELETE FROM logs_fts directly; use the
	// documented external-content command.
	if _, err := database.conn.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('delete-all')`); err != nil {
		t.Fatalf("simulate index loss: %v", err)
	}
	lost, err := database.SearchLogs(LogFilter{Query: "rebuildterm", Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs after loss failed: %v", err)
	}
	if len(lost) != 0 {
		t.Errorf("after loss matches = %d, want 0", len(lost))
	}

	if err := database.RebuildLogIndex(); err != nil {
		t.Fatalf("RebuildLogIndex failed: %v", err)
	}
	restored, err := database.SearchLogs(LogFilter{Query: "rebuildterm", Limit: 10})
	if err != nil {
		t.Fatalf("SearchLogs after rebuild failed: %v", err)
	}
	if len(restored) != 2 {
		t.Errorf("after rebuild matches = %d, want 2", len(restored))
	}

	if _, err := database.conn.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('integrity-check')`); err != nil {
		t.Fatalf("integrity-check after rebuild failed: %v", err)
	}
}

// TestLogErrors covers nil guards and InvalidLogError fields.
func TestLogErrors(t *testing.T) {
	var nilDB *DB
	if err := nilDB.CreateLog(&LogEntry{}); !errors.Is(err, ErrNilDB) {
		t.Errorf("nil CreateLog error = %v, want ErrNilDB", err)
	}
	if _, err := nilDB.SearchLogs(LogFilter{}); !errors.Is(err, ErrNilDB) {
		t.Errorf("nil SearchLogs error = %v, want ErrNilDB", err)
	}
	if _, err := nilDB.CountLogs(LogFilter{}); !errors.Is(err, ErrNilDB) {
		t.Errorf("nil CountLogs error = %v, want ErrNilDB", err)
	}
	if _, err := nilDB.TailLogs(LogFilter{}); !errors.Is(err, ErrNilDB) {
		t.Errorf("nil TailLogs error = %v, want ErrNilDB", err)
	}
	if err := nilDB.RebuildLogIndex(); !errors.Is(err, ErrNilDB) {
		t.Errorf("nil RebuildLogIndex error = %v, want ErrNilDB", err)
	}

	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.CreateLog(nil); !errors.Is(err, ErrNilLog) {
		t.Errorf("CreateLog(nil) error = %v, want ErrNilLog", err)
	}

	cases := []struct {
		name  string
		entry LogEntry
		field string
	}{
		{"empty actor", LogEntry{Actor: "", Content: "x"}, "actor"},
		{"long actor", LogEntry{Actor: strings.Repeat("a", 201), Content: "x"}, "actor"},
		{"whitespace content", LogEntry{Actor: "agent:x", Content: "   \n\t"}, "content"},
		{"long content", LogEntry{Actor: "agent:x", Content: strings.Repeat("c", 16385)}, "content"},
		{"bad category", LogEntry{Actor: "agent:x", Category: "docs", Content: "x"}, "category"},
		{"long task_id", LogEntry{Actor: "agent:x", TaskID: strings.Repeat("t", 129), Content: "x"}, "task_id"},
		{"metadata array", LogEntry{Actor: "agent:x", Content: "x", Metadata: "[]"}, "metadata"},
		{"metadata null", LogEntry{Actor: "agent:x", Content: "x", Metadata: "null"}, "metadata"},
		{"metadata number", LogEntry{Actor: "agent:x", Content: "x", Metadata: "42"}, "metadata"},
		{"metadata malformed", LogEntry{Actor: "agent:x", Content: "x", Metadata: "{bad"}, "metadata"},
		{"metadata oversized", LogEntry{Actor: "agent:x", Content: "x", Metadata: `{"k":"` + strings.Repeat("v", 5000) + `"}`}, "metadata"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := tc.entry
			err := database.CreateLog(&entry)
			var invalid *InvalidLogError
			if !errors.As(err, &invalid) {
				t.Fatalf("CreateLog error = %v, want *InvalidLogError", err)
			}
			if invalid.Field != tc.field {
				t.Errorf("InvalidLogError.Field = %q, want %q", invalid.Field, tc.field)
			}
		})
	}
}

// TestCreateLog_DefenseInDepth covers trimming and normalization.
func TestCreateLog_DefenseInDepth(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	entry := &LogEntry{
		Actor:    "  agent:trim  ",
		Category: "BUILD",
		TaskID:   "  task-9  ",
		Content:  "  leading kept, trailing removed   \n\t ",
	}
	if err := database.CreateLog(entry); err != nil {
		t.Fatalf("CreateLog failed: %v", err)
	}

	if entry.Actor != "agent:trim" {
		t.Errorf("Actor = %q, want trimmed", entry.Actor)
	}
	if entry.Category != "build" {
		t.Errorf("Category = %q, want %q", entry.Category, "build")
	}
	if entry.TaskID != "task-9" {
		t.Errorf("TaskID = %q, want trimmed", entry.TaskID)
	}
	if entry.Content != "  leading kept, trailing removed" {
		t.Errorf("Content = %q, want leading preserved and trailing removed", entry.Content)
	}

	// Whitespace-only task_id is stored as SQL NULL; category is defaulted.
	entry2 := &LogEntry{
		Actor:    "agent:null",
		Category: "   ",
		TaskID:   "   ",
		Content:  "task id null check",
	}
	if err := database.CreateLog(entry2); err != nil {
		t.Fatalf("CreateLog failed: %v", err)
	}
	if entry2.TaskID != "" {
		t.Errorf("TaskID = %q, want empty", entry2.TaskID)
	}
	if entry2.Category != "note" {
		t.Errorf("Category = %q, want %q", entry2.Category, "note")
	}

	var taskID *string
	if err := database.conn.QueryRow(`SELECT task_id FROM logs WHERE id = ?`, entry2.ID).Scan(&taskID); err != nil {
		t.Fatalf("read task_id: %v", err)
	}
	if taskID != nil {
		t.Errorf("stored task_id = %q, want SQL NULL", *taskID)
	}
}

// TestCreateLog_ExactMaximums proves each SPEC 6.2 ceiling accepts a value of
// exactly the maximum size. It guards against a future ">" to ">=" change in
// the bounds checks.
func TestCreateLog_ExactMaximums(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	const (
		wantActorBytes    = 200
		wantContentBytes  = 16384
		wantTaskIDBytes   = 128
		wantMetadataBytes = 4096
	)

	// The compact form of {"k":"<pad>"} is 8 bytes of JSON punctuation plus the
	// padding, so subtract that fixed overhead to hit the cap exactly.
	metadata := `{"k":"` + strings.Repeat("v", wantMetadataBytes-len(`{"k":""}`)) + `"}`
	if len(metadata) != wantMetadataBytes {
		t.Fatalf("built metadata length = %d, want %d", len(metadata), wantMetadataBytes)
	}

	entry := &LogEntry{
		Actor:    strings.Repeat("a", wantActorBytes),
		TaskID:   strings.Repeat("t", wantTaskIDBytes),
		Content:  strings.Repeat("c", wantContentBytes),
		Metadata: metadata,
	}
	if err := database.CreateLog(entry); err != nil {
		t.Fatalf("CreateLog at exact maximums failed: %v", err)
	}

	if len(entry.Actor) != wantActorBytes {
		t.Errorf("Actor length = %d, want %d", len(entry.Actor), wantActorBytes)
	}
	if len(entry.Content) != wantContentBytes {
		t.Errorf("Content length = %d, want %d", len(entry.Content), wantContentBytes)
	}
	if len(entry.TaskID) != wantTaskIDBytes {
		t.Errorf("TaskID length = %d, want %d", len(entry.TaskID), wantTaskIDBytes)
	}
	if len(entry.Metadata) != wantMetadataBytes {
		t.Errorf("Metadata length = %d, want %d after compaction", len(entry.Metadata), wantMetadataBytes)
	}

	// The row must persist with all maximum-size values intact.
	var (
		actor    string
		taskID   string
		content  string
		storedMD string
	)
	if err := database.conn.QueryRow(
		`SELECT actor, task_id, content, metadata FROM logs WHERE id = ?`,
		entry.ID,
	).Scan(&actor, &taskID, &content, &storedMD); err != nil {
		t.Fatalf("read raw maximum-size row: %v", err)
	}
	if actor != entry.Actor {
		t.Errorf("stored actor length = %d, want %d", len(actor), wantActorBytes)
	}
	if taskID != entry.TaskID {
		t.Errorf("stored task_id length = %d, want %d", len(taskID), wantTaskIDBytes)
	}
	if content != entry.Content {
		t.Errorf("stored content length = %d, want %d", len(content), wantContentBytes)
	}
	if storedMD != entry.Metadata {
		t.Errorf("stored metadata length = %d, want %d", len(storedMD), wantMetadataBytes)
	}
}

// TestLogs_SQLInjectionRegression proves filter values and quoted MATCH phrases
// stay data, not SQL or raw FTS syntax. Every value is bound as a parameter.
func TestLogs_SQLInjectionRegression(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	const injectionActor = `x' OR 1=1 --`
	const badCategory = `x' OR '1'='1`

	seedLog(t, database, LogEntry{Actor: "agent:one", Content: "first ordinary entry"})
	seedLog(t, database, LogEntry{Actor: "agent:two", Content: "second ordinary entry"})
	injected := seedLog(t, database, LogEntry{Actor: injectionActor, Content: "third entry with a literal actor"})
	phrase := seedLog(t, database, LogEntry{Actor: "agent:phrase", Content: "alpha quoted needle omega"})
	// This decoy has both terms but not adjacent, so only a true phrase match
	// returns the phrase row.
	seedLog(t, database, LogEntry{Actor: "agent:decoy", Content: "alpha quoted separator needle omega"})

	t.Run("actor_literal_search", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Actor: injectionActor, Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs(actor literal) failed: %v", err)
		}
		if len(hits) != 1 || hits[0].Entry.ID != injected.ID {
			t.Errorf("actor literal hits = %v, want only %v", logHitIDs(hits), injected.ID)
		}
	})

	t.Run("actor_literal_tail", func(t *testing.T) {
		tail, err := database.TailLogs(LogFilter{Actor: injectionActor, Limit: 10})
		if err != nil {
			t.Fatalf("TailLogs(actor literal) failed: %v", err)
		}
		if len(tail) != 1 || tail[0].ID != injected.ID {
			t.Errorf("actor literal tail IDs = %v, want only %v", logHitIDsFromEntries(tail), injected.ID)
		}
	})

	t.Run("actor_literal_count", func(t *testing.T) {
		count, err := database.CountLogs(LogFilter{Actor: injectionActor})
		if err != nil {
			t.Fatalf("CountLogs(actor literal) failed: %v", err)
		}
		if count != 1 {
			t.Errorf("actor literal count = %d, want 1", count)
		}
	})

	t.Run("category_literal_no_match", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Category: badCategory, Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs(category literal) failed: %v", err)
		}
		if len(hits) != 0 {
			t.Errorf("category literal hits = %v, want none", logHitIDs(hits))
		}
	})

	t.Run("quoted_phrase_is_a_phrase", func(t *testing.T) {
		hits, err := database.SearchLogs(LogFilter{Query: `"quoted needle"`, Limit: 10})
		if err != nil {
			t.Fatalf("SearchLogs(quoted phrase) failed: %v", err)
		}
		if len(hits) != 1 || hits[0].Entry.ID != phrase.ID {
			t.Errorf("quoted phrase hits = %v, want only %v", logHitIDs(hits), phrase.ID)
		}
	})
}

// TestCountLogs_Filters checks CountLogs against every filter shape and against
// the unpaged search length.
func TestCountLogs_Filters(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	seedLog(t, database, LogEntry{
		Created: base.Add(1 * time.Hour), Actor: "agent:alpha", Category: "build",
		TaskID: "task-1", Content: "first build failure linker",
	})
	seedLog(t, database, LogEntry{
		Created: base.Add(2 * time.Hour), Actor: "agent:beta", Category: "test",
		TaskID: "task-2", Content: "second test failure",
	})
	seedLog(t, database, LogEntry{
		Created: base.Add(3 * time.Hour), Actor: "agent:alpha", Category: "test",
		TaskID: "task-1", Content: "third test passed",
	})
	seedLog(t, database, LogEntry{
		Created: base.Add(4 * time.Hour), Actor: "agent:gamma", Category: "note",
		Content: "fourth note arbitrary",
	})

	cases := []struct {
		name   string
		filter LogFilter
		want   int
	}{
		{"category", LogFilter{Category: "test"}, 2},
		{"actor", LogFilter{Actor: "agent:alpha"}, 2},
		{"task_id", LogFilter{TaskID: "task-1"}, 2},
		{"since", LogFilter{Since: base.Add(2 * time.Hour)}, 3},
		{"until", LogFilter{Until: base.Add(2 * time.Hour)}, 2},
		{"since_until", LogFilter{Since: base.Add(2 * time.Hour), Until: base.Add(3 * time.Hour)}, 2},
		{"combined", LogFilter{Category: "test", Actor: "agent:alpha", TaskID: "task-1"}, 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			count, err := database.CountLogs(tc.filter)
			if err != nil {
				t.Fatalf("CountLogs(%+v) failed: %v", tc.filter, err)
			}
			if count != tc.want {
				t.Errorf("CountLogs(%+v) = %d, want %d", tc.filter, count, tc.want)
			}

			searchFilter := tc.filter
			searchFilter.Limit = 100
			hits, err := database.SearchLogs(searchFilter)
			if err != nil {
				t.Fatalf("SearchLogs(%+v) failed: %v", searchFilter, err)
			}
			if len(hits) != count {
				t.Errorf("len(SearchLogs(%+v)) = %d, CountLogs = %d", searchFilter, len(hits), count)
			}
		})
	}
}

// TestTailLogs_Boundary documents the limit+1 probe boundary that the service
// layer turns into has_more with CountLogs.
func TestTailLogs_Boundary(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	const n = 4
	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		e := seedLog(t, database, LogEntry{
			Created: base.Add(time.Duration(i) * time.Minute),
			Actor:   "agent:boundary",
			Content: fmt.Sprintf("boundary item %d", i),
		})
		ids[i] = e.ID
	}

	// Limit == N returns all N rows, newest first, and no error.
	full, err := database.TailLogs(LogFilter{Limit: n})
	if err != nil {
		t.Fatalf("TailLogs(limit %d) failed: %v", n, err)
	}
	if len(full) != n {
		t.Fatalf("TailLogs(limit %d) returned %d rows, want %d", n, len(full), n)
	}
	for i := 0; i < n; i++ {
		if full[i].ID != ids[n-1-i] {
			t.Errorf("row %d ID = %q, want %q", i, full[i].ID, ids[n-1-i])
		}
	}

	// CountLogs supplies the total the service layer needs for has_more.
	if count, err := database.CountLogs(LogFilter{Actor: "agent:boundary"}); err != nil {
		t.Fatalf("CountLogs failed: %v", err)
	} else if count != n {
		t.Errorf("CountLogs = %d, want %d", count, n)
	}

	// Limit == N-1 drops the probe row, so the oldest row is absent.
	page, err := database.TailLogs(LogFilter{Limit: n - 1})
	if err != nil {
		t.Fatalf("TailLogs(limit %d) failed: %v", n-1, err)
	}
	if len(page) != n-1 {
		t.Fatalf("TailLogs(limit %d) returned %d rows, want %d", n-1, len(page), n-1)
	}
	for i := 0; i < n-1; i++ {
		if page[i].ID != ids[n-1-i] {
			t.Errorf("page row %d ID = %q, want %q", i, page[i].ID, ids[n-1-i])
		}
	}
	for _, entry := range page {
		if entry.ID == ids[0] {
			t.Error("oldest row returned; probe row was not dropped")
		}
	}
}
