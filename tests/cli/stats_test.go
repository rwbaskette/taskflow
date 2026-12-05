//go:build integration

package cli_test

// CLI end-to-end tests for `taskflow stats` (SPEC 8.14).

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestStats_DocumentSections(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"stats-1","title":"first","description":"one","milestone":"v1","sprint":"s1","actor":"agent:a"}`)
	if r := runCLI(t, dir, "add", `{"id":"stats-2","title":"second","description":"two","milestone":"v1"}`); r.exitCode != 0 {
		t.Fatalf("add second task failed: %s", r.combined)
	}

	r := runCLI(t, dir, "stats")
	assertExitZero(t, r, "stats")

	for _, fragment := range []string{
		`"generated_at"`,
		`"schema_version": 3`,
		`"tasks"`,
		`"total": 2`,
		`"by_status"`,
		`"by_milestone"`,
		`"by_sprint"`,
		`"by_actor"`,
		`"omitted_groups"`,
		`"leased"`,
		`"expired_leases"`,
		`"age_buckets"`,
		`"deleted_tasks"`,
		`"logs"`,
		`"by_category"`,
		`"database"`,
		`"path"`,
		`"size_bytes"`,
		`"wal_size_bytes"`,
		`"page_count"`,
		`"free_pages"`,
	} {
		assertContains(t, r.stdout, fragment, "stats document fragment")
	}
	assertContains(t, r.stdout, `"usage": {`, "stats usage section")
	assertContains(t, r.stdout, `"enabled": true`, "stats usage enabled")
}

func TestStats_ZeroFilledMaps(t *testing.T) {
	dir := tempWorkdir(t)
	initProject(t, dir)

	r := runCLI(t, dir, "stats")
	assertExitZero(t, r, "stats on empty project")

	for _, fragment := range []string{
		`"todo": 0`,
		`"in_progress": 0`,
		`"done": 0`,
		`"blocked": 0`,
		`"build": 0`,
		`"test": 0`,
		`"error": 0`,
		`"decision": 0`,
		`"note": 0`,
		`"lt_1d": 0`,
		`"1d_7d": 0`,
		`"7d_30d": 0`,
		`"gte_30d": 0`,
		`"by_milestone": []`,
		`"by_actor": []`,
	} {
		assertContains(t, r.stdout, fragment, "zero-filled stats fragment")
	}
	assertNotContains(t, r.stdout, `"oldest_created"`, "empty tables omit oldest_created")
	assertNotContains(t, r.stdout, `"newest_created"`, "empty tables omit newest_created")
}

func TestStats_DoesNotModifyDatabase(t *testing.T) {
	dir := tempWorkdir(t)
	addTask(t, dir, `{"id":"stats-ro","title":"read only","description":"desc"}`)

	dbPath := filepath.Join(dir, ".taskflow", "tasks.db")
	before, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat before: %v", err)
	}

	r := runCLI(t, dir, "stats")
	assertExitZero(t, r, "stats")

	after, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat after: %v", err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("database mtime changed: before %v, after %v", before.ModTime(), after.ModTime())
	}
	if after.Mode() != before.Mode() {
		t.Errorf("database mode changed: before %v, after %v", before.Mode(), after.Mode())
	}
	if after.Size() != before.Size() {
		t.Errorf("database size changed: before %d, after %d", before.Size(), after.Size())
	}
}

// createV2Fixture writes a raw schema v1+v2 database and stamps
// user_version = 2, so the v3 columns are absent.
func createV2Fixture(t *testing.T, path string) {
	t.Helper()
	conn, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open v2 fixture: %v", err)
	}
	defer conn.Close()

	for _, statement := range []string{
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
			VALUES ('v2-task', 'legacy', 'todo', '2026-12-01T10:00:00Z', '2026-12-01T10:00:00Z')`,
		`INSERT INTO logs (id, created, actor, category, content)
			VALUES ('log-0000000000000001', '2026-12-01T11:00:00Z', 'agent:a', 'test', 'legacy log')`,
		`PRAGMA user_version = 2`,
	} {
		if _, err := conn.Exec(statement); err != nil {
			t.Fatalf("v2 fixture statement failed: %v\n%s", err, statement)
		}
	}
}

func TestStats_V2DegradationWarning(t *testing.T) {
	dir := tempWorkdir(t)
	createV2Fixture(t, filepath.Join(dir, "tasks.db"))

	r := runCLIWithEnv(t, dir, []string{"TASKFLOW_DIR=" + dir}, "stats")
	assertExitZero(t, r, "stats on v2")

	assertContains(t, r.stderr, "taskflow: schema version 2 needs an upgrade; run any write command or taskflow init", "v2 warning")
	assertContains(t, r.stdout, `"schema_version": 2`, "v2 schema version")
	assertContains(t, r.stdout, `"leased": 0`, "v2 leased count")
	assertContains(t, r.stdout, `"expired_leases": 0`, "v2 expired lease count")
	assertContains(t, r.stdout, `"total": 1`, "v2 task total")
	assertContains(t, r.stdout, `"build": 0`, "v2 log category zero fill")
	assertContains(t, r.stdout, `"test": 1`, "v2 log category count")
	assertNotContains(t, r.stdout, `"usage"`, "v2 stats omits usage")
}
