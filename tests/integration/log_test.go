package integration

// Integration tests for the append-only project log (SPEC 12.4). They drive the
// service layer against a real file database, so the FTS index, the triggers,
// and the on-disk persistence path are all exercised. All data is synthetic.

import (
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/service"

	_ "modernc.org/sqlite"
)

// addTestLog appends one entry through the service layer and fails the test on
// error. It returns the stored entry so callers can compare generated IDs and
// normalized timestamps.
func addTestLog(t *testing.T, cfg *TestConfig, input *service.AddLogInput) *db.LogEntry {
	t.Helper()

	entry, err := service.AddLog(cfg.DB, input)
	if err != nil {
		t.Fatalf("failed to add log: %v", err)
	}
	return entry
}

// searchLogs runs a service-level search and fails the test on error.
func searchLogs(t *testing.T, cfg *TestConfig, input *service.SearchLogsInput) *service.LogSearchOutput {
	t.Helper()

	output, err := service.SearchLogs(cfg.DB, input)
	if err != nil {
		t.Fatalf("failed to search logs: %v", err)
	}
	return output
}

// tailLogs runs a service-level tail and fails the test on error.
func tailLogs(t *testing.T, cfg *TestConfig, input *service.TailLogsInput) *service.LogTailOutput {
	t.Helper()

	output, err := service.TailLogs(cfg.DB, input)
	if err != nil {
		t.Fatalf("failed to tail logs: %v", err)
	}
	return output
}

// logItemIDs projects the entry IDs of a result window in returned order.
func logItemIDs(entries []service.LogItem) []string {
	ids := make([]string, 0, len(entries))
	for _, item := range entries {
		ids = append(ids, item.ID)
	}
	return ids
}

// assertLogItemIDs fails the test unless the returned IDs match exactly.
func assertLogItemIDs(t *testing.T, entries []service.LogItem, want []string) {
	t.Helper()

	if got := logItemIDs(entries); !slices.Equal(got, want) {
		t.Errorf("entry IDs = %v, want %v", got, want)
	}
}

// TestLogAddSearchTailWorkflow covers add, search, and tail end to end,
// including the excerpt-only search projection and the full-content tail
// projection.
func TestLogAddSearchTailWorkflow(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	// The tail marker sits well beyond the 32-token snippet window, so it must
	// appear only in tail output, never in search output.
	marker := "zq7xtailmarker"
	linkerContent := "linker error: undefined symbol sqlite3_fts5 " +
		strings.Repeat("diagnostic ", 60) + marker

	added := []*db.LogEntry{
		addTestLog(t, cfg, &service.AddLogInput{
			Actor:    "agent:builder",
			Category: "error",
			Content:  linkerContent,
			Metadata: `{"exit_code":1}`,
			Created:  "2026-01-02T03:04:05Z",
		}),
		addTestLog(t, cfg, &service.AddLogInput{
			Actor:    "agent:builder",
			Category: "build",
			Content:  "build succeeded after clearing the cache",
			Created:  "2026-01-02T03:05:00Z",
		}),
		addTestLog(t, cfg, &service.AddLogInput{
			Actor:    "agent:reviewer",
			Category: "decision",
			Content:  "switched to query plan inspection",
			Created:  "2026-01-02T03:06:00Z",
		}),
	}

	// Search returns the single matching entry as an excerpt only.
	search := searchLogs(t, cfg, &service.SearchLogsInput{Query: "linker"})
	if search.Total != 1 {
		t.Fatalf("search total = %d, want 1", search.Total)
	}
	if len(search.Entries) != 1 {
		t.Fatalf("search returned %d entries, want 1", len(search.Entries))
	}

	hit := search.Entries[0]
	if hit.ID != added[0].ID {
		t.Errorf("search entry ID = %q, want %q", hit.ID, added[0].ID)
	}
	if hit.Excerpt == "" {
		t.Error("search excerpt must not be empty")
	}
	if !strings.Contains(hit.Excerpt, "linker") {
		t.Errorf("search excerpt %q must contain the matched term", hit.Excerpt)
	}
	if hit.Content != "" {
		t.Errorf("search entry content = %q, want empty", hit.Content)
	}
	if hit.Metadata != "" {
		t.Errorf("search entry metadata = %q, want empty", hit.Metadata)
	}
	if hit.ContentLength != len(linkerContent) {
		t.Errorf("search entry content_length = %d, want %d", hit.ContentLength, len(linkerContent))
	}
	if hit.Created != "2026-01-02T03:04:05Z" {
		t.Errorf("search entry created = %q, want canonical UTC seconds", hit.Created)
	}

	// Every search item, not just the match, must omit content and metadata.
	for i, item := range search.Entries {
		if item.Content != "" {
			t.Errorf("search entry %d content = %q, want empty", i, item.Content)
		}
		if item.Metadata != "" {
			t.Errorf("search entry %d metadata = %q, want empty", i, item.Metadata)
		}
	}

	rawSearch, err := json.Marshal(search)
	if err != nil {
		t.Fatalf("failed to marshal search output: %v", err)
	}
	if strings.Contains(string(rawSearch), marker) {
		t.Errorf("search JSON must not contain the full content tail marker %q", marker)
	}
	if !strings.Contains(string(rawSearch), "linker") {
		t.Error("search JSON must contain the excerpt fragment")
	}

	// Tail returns every entry, newest first, with full content and metadata.
	tail := tailLogs(t, cfg, &service.TailLogsInput{Limit: 10})
	if tail.Count != 3 {
		t.Fatalf("tail count = %d, want 3", tail.Count)
	}
	if len(tail.Entries) != 3 {
		t.Fatalf("tail returned %d entries, want 3", len(tail.Entries))
	}
	if tail.HasMore {
		t.Error("tail has_more = true, want false")
	}

	wantOrder := []*db.LogEntry{added[2], added[1], added[0]}
	wantCreated := []string{
		"2026-01-02T03:06:00Z",
		"2026-01-02T03:05:00Z",
		"2026-01-02T03:04:05Z",
	}
	for i, want := range wantOrder {
		item := tail.Entries[i]
		if item.ID != want.ID {
			t.Errorf("tail entry %d ID = %q, want %q", i, item.ID, want.ID)
		}
		if item.Content != want.Content {
			t.Errorf("tail entry %d content = %q, want %q", i, item.Content, want.Content)
		}
		if item.Created != wantCreated[i] {
			t.Errorf("tail entry %d created = %q, want %q", i, item.Created, wantCreated[i])
		}
	}
	if tail.Entries[0].Metadata != "" {
		t.Errorf("tail entry 0 metadata = %q, want empty", tail.Entries[0].Metadata)
	}
	if tail.Entries[1].Metadata != "" {
		t.Errorf("tail entry 1 metadata = %q, want empty", tail.Entries[1].Metadata)
	}
	if tail.Entries[2].Metadata != `{"exit_code":1}` {
		t.Errorf("tail entry 2 metadata = %q, want the compact JSON string", tail.Entries[2].Metadata)
	}

	rawTail, err := json.Marshal(tail)
	if err != nil {
		t.Fatalf("failed to marshal tail output: %v", err)
	}
	if !strings.Contains(string(rawTail), marker) {
		t.Error("tail JSON must contain the full content")
	}
	if !strings.Contains(string(rawTail), "exit_code") {
		t.Error("tail JSON must contain the metadata string")
	}
}

// TestLogSearchSurvivesRestart proves the FTS index lives on disk: the entries
// are added, the connection is closed, a new connection is opened on the same
// file, and the same query still finds both entries.
func TestLogSearchSurvivesRestart(t *testing.T) {
	cfg := setupTestDB(t)

	first := addTestLog(t, cfg, &service.AddLogInput{
		Actor:    "agent:builder",
		Category: "build",
		Content:  "ftsrestart alpha entry one",
		Created:  "2026-01-03T00:00:00Z",
	})
	second := addTestLog(t, cfg, &service.AddLogInput{
		Actor:    "agent:tester",
		Category: "test",
		Content:  "ftsrestart beta entry two",
		Created:  "2026-01-03T00:01:00Z",
	})

	// Close the first handle exactly once, then reopen the same file.
	if err := cfg.DB.Close(); err != nil {
		t.Fatalf("failed to close database: %v", err)
	}
	cfg.DB = nil

	reopened, err := db.NewDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("failed to reopen database: %v", err)
	}
	cfg.DB = reopened
	// The defer is registered against cfg, so teardown closes the live handle.
	defer teardownTestDB(t, cfg)

	search := searchLogs(t, cfg, &service.SearchLogsInput{Query: "ftsrestart"})
	if search.Total != 2 {
		t.Fatalf("search total after restart = %d, want 2", search.Total)
	}

	wantIDs := []string{second.ID, first.ID}
	gotIDs := logItemIDs(search.Entries)
	slices.Sort(gotIDs)
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("search entry IDs after restart = %v, want %v", gotIDs, wantIDs)
	}
}

// TestLogsCoexistWithTasksAndSoftDelete checks that tasks and logs share the
// database without interference and that soft-deleting a referenced task does
// not remove or hide its logs.
func TestLogsCoexistWithTasksAndSoftDelete(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	taskID := "task-coexist-1"
	if err := createTestTask(t, cfg, taskID, "Coexisting task", "Synthetic task description", "v0", "agent:tester"); err != nil {
		t.Fatalf("failed to create task %s: %v", taskID, err)
	}

	entry := addTestLog(t, cfg, &service.AddLogInput{
		Actor:    "agent:builder",
		Category: "build",
		TaskID:   taskID,
		Content:  "built the coexisting task cleanly",
		Created:  "2026-01-04T00:00:00Z",
	})

	if got := countTasks(t, cfg); got != 1 {
		t.Fatalf("task count = %d, want 1", got)
	}
	task, err := getTask(t, cfg, taskID)
	if err != nil {
		t.Fatalf("failed to read task %s: %v", taskID, err)
	}
	if task.ID != taskID {
		t.Errorf("task ID = %q, want %q", task.ID, taskID)
	}

	search := searchLogs(t, cfg, &service.SearchLogsInput{TaskID: taskID})
	if search.Total != 1 {
		t.Fatalf("search total by task_id = %d, want 1", search.Total)
	}
	if search.Entries[0].ID != entry.ID {
		t.Errorf("search entry ID = %q, want %q", search.Entries[0].ID, entry.ID)
	}

	// Soft-delete the task: the task disappears, the log does not.
	if err := deleteTestTask(t, cfg, taskID); err != nil {
		t.Fatalf("failed to soft-delete task %s: %v", taskID, err)
	}
	if tasks := listAllTasks(t, cfg); len(tasks) != 0 {
		t.Errorf("listAllTasks after soft delete returned %d tasks, want 0", len(tasks))
	}
	if _, err := getTask(t, cfg, taskID); err == nil {
		t.Error("expected an error reading the soft-deleted task")
	}

	searchAfter := searchLogs(t, cfg, &service.SearchLogsInput{TaskID: taskID})
	if searchAfter.Total != 1 {
		t.Fatalf("search total after soft delete = %d, want 1", searchAfter.Total)
	}
	if len(searchAfter.Entries) != 1 || searchAfter.Entries[0].ID != entry.ID {
		t.Errorf("search entries after soft delete = %v, want the original log %q",
			logItemIDs(searchAfter.Entries), entry.ID)
	}

	tail := tailLogs(t, cfg, &service.TailLogsInput{TaskID: taskID})
	if tail.Count != 1 {
		t.Fatalf("tail count after soft delete = %d, want 1", tail.Count)
	}
	if tail.Entries[0].ID != entry.ID {
		t.Errorf("tail entry ID after soft delete = %q, want %q", tail.Entries[0].ID, entry.ID)
	}
	if tail.Entries[0].TaskID != taskID {
		t.Errorf("tail entry task_id after soft delete = %q, want %q", tail.Entries[0].TaskID, taskID)
	}
	if tail.Entries[0].Content != entry.Content {
		t.Errorf("tail entry content after soft delete = %q, want %q", tail.Entries[0].Content, entry.Content)
	}
}

// TestLogFiltersEndToEnd seeds a fixed matrix of entries and checks every
// search and tail filter, singly and in combination, including the inclusive
// time bounds and the empty result shape.
func TestLogFiltersEndToEnd(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	seeds := []struct {
		created  string
		category string
		actor    string
		taskID   string
		content  string
	}{
		{"2026-01-01T00:00:00Z", "build", "agent:builder", "10", "filter build alpha one"},
		{"2026-01-02T00:00:00Z", "test", "agent:tester", "11", "filter test beta two"},
		{"2026-01-03T00:00:00Z", "error", "agent:builder", "10", "filter error gamma three"},
		{"2026-01-04T00:00:00Z", "decision", "agent:reviewer", "", "filter decision delta four"},
		{"2026-01-05T00:00:00Z", "note", "agent:tester", "11", "filter note epsilon five"},
		{"2026-01-06T00:00:00Z", "build", "agent:reviewer", "10", "filter build zeta six"},
	}

	ids := make([]string, 0, len(seeds))
	for _, seed := range seeds {
		entry := addTestLog(t, cfg, &service.AddLogInput{
			Actor:    seed.actor,
			Category: seed.category,
			TaskID:   seed.taskID,
			Content:  seed.content,
			Created:  seed.created,
		})
		ids = append(ids, entry.ID)
	}

	searchCases := []struct {
		name    string
		input   service.SearchLogsInput
		want    int
		wantIDs []string
	}{
		{
			name:    "category build",
			input:   service.SearchLogsInput{Category: "build"},
			want:    2,
			wantIDs: []string{ids[5], ids[0]},
		},
		{
			name:    "actor agent:builder",
			input:   service.SearchLogsInput{Actor: "agent:builder"},
			want:    2,
			wantIDs: []string{ids[2], ids[0]},
		},
		{
			name:    "task_id 10",
			input:   service.SearchLogsInput{TaskID: "10"},
			want:    3,
			wantIDs: []string{ids[5], ids[2], ids[0]},
		},
		{
			name:    "since inclusive",
			input:   service.SearchLogsInput{Since: "2026-01-04T00:00:00Z"},
			want:    3,
			wantIDs: []string{ids[5], ids[4], ids[3]},
		},
		{
			name:    "until inclusive",
			input:   service.SearchLogsInput{Until: "2026-01-03T00:00:00Z"},
			want:    3,
			wantIDs: []string{ids[2], ids[1], ids[0]},
		},
		{
			name: "category build with since and until",
			input: service.SearchLogsInput{
				Category: "build",
				Since:    "2026-01-01T00:00:00Z",
				Until:    "2026-01-05T00:00:00Z",
			},
			want:    1,
			wantIDs: []string{ids[0]},
		},
	}

	for _, tc := range searchCases {
		t.Run("search "+tc.name, func(t *testing.T) {
			output := searchLogs(t, cfg, &tc.input)
			if output.Total != tc.want {
				t.Errorf("total = %d, want %d", output.Total, tc.want)
			}
			assertLogItemIDs(t, output.Entries, tc.wantIDs)
		})
	}

	// No matches: total 0, entries present but empty, has_more false.
	t.Run("search no matches", func(t *testing.T) {
		output := searchLogs(t, cfg, &service.SearchLogsInput{Category: "test", TaskID: "10"})
		if output.Total != 0 {
			t.Errorf("total = %d, want 0", output.Total)
		}
		if output.Entries == nil {
			t.Error("entries must be an empty slice, not nil")
		}
		if len(output.Entries) != 0 {
			t.Errorf("entries length = %d, want 0", len(output.Entries))
		}
		if output.HasMore {
			t.Error("has_more = true, want false")
		}
	})

	tailCases := []struct {
		name        string
		input       service.TailLogsInput
		wantIDs     []string
		wantHasMore bool
	}{
		{
			name:        "category build",
			input:       service.TailLogsInput{Category: "build", Limit: 10},
			wantIDs:     []string{ids[5], ids[0]},
			wantHasMore: false,
		},
		{
			name:        "task_id 11",
			input:       service.TailLogsInput{TaskID: "11", Limit: 10},
			wantIDs:     []string{ids[4], ids[1]},
			wantHasMore: false,
		},
		{
			name: "since and until",
			input: service.TailLogsInput{
				Since: "2026-01-02T00:00:00Z",
				Until: "2026-01-05T00:00:00Z",
				Limit: 10,
			},
			wantIDs:     []string{ids[4], ids[3], ids[2], ids[1]},
			wantHasMore: false,
		},
		{
			name:        "limit 2",
			input:       service.TailLogsInput{Limit: 2},
			wantIDs:     []string{ids[5], ids[4]},
			wantHasMore: true,
		},
	}

	for _, tc := range tailCases {
		t.Run("tail "+tc.name, func(t *testing.T) {
			output := tailLogs(t, cfg, &tc.input)
			if output.Count != len(tc.wantIDs) {
				t.Errorf("count = %d, want %d", output.Count, len(tc.wantIDs))
			}
			if output.HasMore != tc.wantHasMore {
				t.Errorf("has_more = %v, want %v", output.HasMore, tc.wantHasMore)
			}
			assertLogItemIDs(t, output.Entries, tc.wantIDs)
		})
	}
}

// TestLogIntegrityCheckAfterMixedWorkload runs a mixed task and log workload,
// then verifies the on-disk FTS index with FTS5 integrity-check and
// PRAGMA integrity_check from a raw database/sql handle.
func TestLogIntegrityCheckAfterMixedWorkload(t *testing.T) {
	cfg := setupTestDB(t)
	defer func() { teardownTestDB(t, cfg) }()

	if err := createTestTask(t, cfg, "task-mixed-1", "Mixed workload task one", "Synthetic description one", "v0", "agent:tester"); err != nil {
		t.Fatalf("failed to create task task-mixed-1: %v", err)
	}
	if err := createTestTask(t, cfg, "task-mixed-2", "Mixed workload task two", "Synthetic description two", "v0", "agent:tester"); err != nil {
		t.Fatalf("failed to create task task-mixed-2: %v", err)
	}
	if err := deleteTestTask(t, cfg, "task-mixed-2"); err != nil {
		t.Fatalf("failed to soft-delete task task-mixed-2: %v", err)
	}

	addTestLog(t, cfg, &service.AddLogInput{
		Actor:    "agent:builder",
		Category: "build",
		TaskID:   "task-mixed-1",
		Content:  "mixedworkload build entry one",
		Metadata: `{"duration_ms":42}`,
		Created:  "2026-01-07T00:00:00Z",
	})
	addTestLog(t, cfg, &service.AddLogInput{
		Actor:    "agent:tester",
		Category: "error",
		TaskID:   "task-mixed-2",
		Content:  "mixedworkload error entry two",
		Created:  "2026-01-07T00:01:00Z",
	})
	addTestLog(t, cfg, &service.AddLogInput{
		Actor:    "agent:reviewer",
		Category: "decision",
		Content:  "mixedworkload decision entry three",
		Created:  "2026-01-07T00:02:00Z",
	})

	if got := countTasks(t, cfg); got != 1 {
		t.Errorf("task count after soft delete = %d, want 1", got)
	}

	search := searchLogs(t, cfg, &service.SearchLogsInput{Query: "mixedworkload"})
	if search.Total != 3 {
		t.Fatalf("search total = %d, want 3", search.Total)
	}
	tail := tailLogs(t, cfg, &service.TailLogsInput{Limit: 10})
	if tail.Count != 3 {
		t.Fatalf("tail count = %d, want 3", tail.Count)
	}

	// Close the service handle and inspect the file with a raw connection.
	if err := cfg.DB.Close(); err != nil {
		t.Fatalf("failed to close database: %v", err)
	}
	cfg.DB = nil

	raw, err := sql.Open("sqlite", cfg.DBPath)
	if err != nil {
		t.Fatalf("failed to open raw database: %v", err)
	}

	if _, err := raw.Exec(`INSERT INTO logs_fts(logs_fts) VALUES('integrity-check')`); err != nil {
		raw.Close()
		t.Fatalf("FTS5 integrity-check failed: %v", err)
	}

	var result string
	if err := raw.QueryRow(`PRAGMA integrity_check`).Scan(&result); err != nil {
		raw.Close()
		t.Fatalf("PRAGMA integrity_check failed: %v", err)
	}
	if result != "ok" {
		raw.Close()
		t.Fatalf("PRAGMA integrity_check = %q, want \"ok\"", result)
	}

	if err := raw.Close(); err != nil {
		t.Fatalf("failed to close raw database: %v", err)
	}

	// Reopen through db.NewDB so teardown has a live handle, then prove the
	// data survived the round trip.
	reopened, err := db.NewDB(cfg.DBPath)
	if err != nil {
		t.Fatalf("failed to reopen database: %v", err)
	}
	cfg.DB = reopened

	after := searchLogs(t, cfg, &service.SearchLogsInput{Query: "mixedworkload"})
	if after.Total != 3 {
		t.Errorf("search total after reopen = %d, want 3", after.Total)
	}
}
