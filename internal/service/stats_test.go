package service

// Unit tests for the stats document shape (SPEC 8.14).

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
)

var serviceStatsNow = time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)

func seedServiceStatsTask(t *testing.T, database *db.DB, id, status, milestone, sprint, actor string, created time.Time) {
	t.Helper()
	task := &db.Task{
		ID:          id,
		Title:       "task " + id,
		Description: "seed",
		Status:      status,
		Milestone:   milestone,
		Sprint:      sprint,
		Actor:       actor,
		Created:     created,
		LastUpdated: created,
	}
	if err := database.CreateTask(task); err != nil {
		t.Fatalf("CreateTask(%s): %v", id, err)
	}
}

func TestStats_DocumentShapeAndKeyOrder(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	seedServiceStatsTask(t, database, "s1", "todo", "v1", "sp1", "agent:a", serviceStatsNow.Add(-time.Hour))
	seedServiceStatsTask(t, database, "s2", "done", "v1", "", "agent:b", serviceStatsNow.Add(-2*24*time.Hour))
	if err := database.CreateLog(&db.LogEntry{
		Actor:    "agent:a",
		Category: "build",
		Content:  "build ok",
		Created:  serviceStatsNow.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("CreateLog: %v", err)
	}

	output, err := Stats(database, serviceStatsNow, false)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	if output.GeneratedAt != "2026-12-05T15:00:00Z" {
		t.Errorf("GeneratedAt = %q, want 2026-12-05T15:00:00Z", output.GeneratedAt)
	}
	if output.SchemaVersion != 3 {
		t.Errorf("SchemaVersion = %d, want 3", output.SchemaVersion)
	}

	data, err := json.Marshal(output)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	doc := string(data)

	// Top-level sections, in document order.
	assertKeyOrder(t, doc, []string{
		`"generated_at"`, `"schema_version"`, `"tasks"`, `"deleted_tasks"`, `"logs"`, `"database"`, `"usage"`,
	})
	if !strings.Contains(doc, `"usage"`) {
		t.Errorf("document must contain the usage section: %s", doc)
	}

	// tasks section field order.
	assertKeyOrder(t, doc, []string{
		`"total"`, `"by_status"`, `"by_milestone"`, `"by_sprint"`, `"by_actor"`,
		`"omitted_groups"`, `"leased"`, `"expired_leases"`, `"age_buckets"`,
		`"oldest_created"`, `"newest_created"`,
	})
	// logs section field order.
	assertKeyOrderIn(t, doc, `"logs":{`, []string{
		`"total"`, `"by_category"`, `"by_actor"`, `"omitted_groups"`, `"oldest_created"`, `"newest_created"`,
	})
	// database section field order.
	assertKeyOrderIn(t, doc, `"database":{`, []string{
		`"path"`, `"size_bytes"`, `"wal_size_bytes"`, `"page_count"`, `"free_pages"`,
	})

	if !strings.Contains(doc, `"by_status":{"blocked":0,"done":1,"in_progress":0,"todo":1}`) {
		t.Errorf("unexpected by_status map: %s", doc)
	}
	if !strings.Contains(doc, `"by_milestone":[{"value":"v1","count":2}]`) {
		t.Errorf("unexpected by_milestone: %s", doc)
	}
	if !strings.Contains(doc, `"omitted_groups":{"milestone":0,"sprint":0,"actor":0}`) {
		t.Errorf("unexpected task omitted_groups: %s", doc)
	}
	if !strings.Contains(doc, `"age_buckets":{"1d_7d":1,"7d_30d":0,"gte_30d":0,"lt_1d":1}`) {
		t.Errorf("unexpected age_buckets: %s", doc)
	}
	if !strings.Contains(doc, `"by_category":{"build":1,"decision":0,"error":0,"note":0,"test":0}`) {
		t.Errorf("unexpected by_category: %s", doc)
	}
	if !strings.Contains(doc, `"omitted_groups":{"actor":0}`) {
		t.Errorf("unexpected log omitted_groups: %s", doc)
	}
}

// assertKeyOrder checks that each key appears and that the keys appear in the
// given order.
func assertKeyOrder(t *testing.T, doc string, keys []string) {
	t.Helper()
	assertKeyOrderIn(t, doc, "", keys)
}

// assertKeyOrderIn checks key order inside one section. An empty section marks
// the start of the document.
func assertKeyOrderIn(t *testing.T, doc, section string, keys []string) {
	t.Helper()
	start := 0
	if section != "" {
		index := strings.Index(doc, section)
		if index < 0 {
			t.Fatalf("expected section %s in document: %s", section, doc)
		}
		start = index
	}
	previous := start - 1
	for _, key := range keys {
		index := strings.Index(doc[start:], key)
		if index < 0 {
			t.Fatalf("expected key %s in section %s: %s", key, section, doc)
		}
		index += start
		if index <= previous {
			t.Fatalf("key %s appears out of order in section %s: %s", key, section, doc)
		}
		previous = index
	}
}

func TestStats_ZeroFilledAndEmptyPointers(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	output, err := Stats(database, serviceStatsNow, false)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	data, err := json.Marshal(output)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	doc := string(data)

	for _, fragment := range []string{
		`"by_status":{"blocked":0,"done":0,"in_progress":0,"todo":0}`,
		`"by_milestone":[]`,
		`"by_sprint":[]`,
		`"by_actor":[]`,
		`"by_category":{"build":0,"decision":0,"error":0,"note":0,"test":0}`,
		`"age_buckets":{"1d_7d":0,"7d_30d":0,"gte_30d":0,"lt_1d":0}`,
	} {
		if !strings.Contains(doc, fragment) {
			t.Errorf("expected fragment %s in document: %s", fragment, doc)
		}
	}
	for _, omitted := range []string{`"oldest_created"`, `"newest_created"`, `"oldest_deleted_on"`, `"newest_deleted_on"`} {
		if strings.Contains(doc, omitted) {
			t.Errorf("empty tables must omit %s: %s", omitted, doc)
		}
	}
}

func TestStats_OmittedGroups(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	for i := 0; i < 21; i++ {
		seedServiceStatsTask(t, database, "om-"+string(rune('a'+i)), "todo", "m"+string(rune('a'+i)), "", "", serviceStatsNow)
	}

	output, err := Stats(database, serviceStatsNow, false)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if len(output.Tasks.ByMilestone) != 20 {
		t.Errorf("len(ByMilestone) = %d, want 20", len(output.Tasks.ByMilestone))
	}
	if output.Tasks.OmittedGroups.Milestone != 1 {
		t.Errorf("omitted milestone = %d, want 1", output.Tasks.OmittedGroups.Milestone)
	}
}

// createV2Database writes a raw schema v1+v2 database at path and stamps
// user_version = 2, so the v3 columns are genuinely absent.
func createV2Database(t *testing.T, path string) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open v2 fixture: %v", err)
	}
	defer conn.Close()

	statements := []string{
		`CREATE TABLE tasks (
			id TEXT PRIMARY KEY, milestone TEXT, sprint TEXT, title TEXT NOT NULL,
			description TEXT, status TEXT NOT NULL DEFAULT 'todo', actor TEXT,
			blocked_by TEXT, created TEXT NOT NULL, last_updated TEXT NOT NULL)`,
		`CREATE TABLE deleted_tasks (
			id TEXT PRIMARY KEY, milestone TEXT, sprint TEXT, title TEXT NOT NULL,
			description TEXT, status TEXT NOT NULL, actor TEXT, blocked_by TEXT,
			created TEXT NOT NULL, last_updated TEXT NOT NULL, deleted_on TEXT NOT NULL)`,
		`CREATE TABLE logs (
			id TEXT PRIMARY KEY, created TEXT NOT NULL, actor TEXT NOT NULL,
			task_id TEXT, category TEXT NOT NULL, content TEXT NOT NULL, metadata TEXT)`,
		`INSERT INTO tasks (id, title, status, created, last_updated)
			VALUES ('v2-t1', 'legacy', 'todo', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`,
		`INSERT INTO logs (id, created, actor, category, content)
			VALUES ('log-0000000000000001', '2026-12-01T11:00:00Z', 'agent:a', 'test', 'legacy log')`,
		`PRAGMA user_version = 2`,
	}
	for _, statement := range statements {
		if _, err := conn.Exec(statement); err != nil {
			t.Fatalf("v2 fixture statement failed: %v\n%s", err, statement)
		}
	}
}

func TestStats_V2Degradation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v2.db")
	createV2Database(t, path)

	database, err := db.OpenReadOnly(path)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer database.Close()

	output, err := Stats(database, serviceStatsNow, false)
	if err != nil {
		t.Fatalf("Stats on v2: %v", err)
	}

	// This is the condition cmd/stats.go turns into the one-line warning.
	if output.SchemaVersion != 2 {
		t.Errorf("SchemaVersion = %d, want 2", output.SchemaVersion)
	}
	if output.Tasks.Total != 1 {
		t.Errorf("Tasks.Total = %d, want 1", output.Tasks.Total)
	}
	if output.Tasks.Leased != 0 || output.Tasks.ExpiredLeases != 0 {
		t.Errorf("leased/expired = %d/%d, want 0/0", output.Tasks.Leased, output.Tasks.ExpiredLeases)
	}
	if output.Logs.Total != 1 {
		t.Errorf("Logs.Total = %d, want 1", output.Logs.Total)
	}
	if output.Logs.ByCategory["test"] != 1 {
		t.Errorf("Logs.ByCategory[test] = %d, want 1", output.Logs.ByCategory["test"])
	}

	data, err := json.Marshal(output)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(data), `"usage"`) {
		t.Errorf("v2 document must not contain usage: %s", data)
	}
	if !strings.Contains(string(data), `"schema_version":2`) {
		t.Errorf("v2 document must report schema_version 2: %s", data)
	}
}
