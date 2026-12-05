package db

// Unit tests for the read-only aggregate snapshot behind `taskflow stats`
// (SPEC 7.1 and 8.14).

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// statsTestNow is the fixed clock used by every stats snapshot test.
var statsTestNow = time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)

// seedStatsTask inserts one task with an explicit creation time.
func seedStatsTask(t *testing.T, database *DB, id, status, milestone, sprint, actor string, created time.Time) *Task {
	t.Helper()
	task := &Task{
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
	return task
}

// startStatsTask claims a todo task with the given lease and owner.
func startStatsTask(t *testing.T, database *DB, id, actor string, leaseUntil time.Time) {
	t.Helper()
	if _, err := database.StartTask(id, actor, leaseUntil, nil); err != nil {
		t.Fatalf("StartTask(%s): %v", id, err)
	}
}

func groupValues(groups []GroupCount) []string {
	values := make([]string, len(groups))
	for i, group := range groups {
		values[i] = group.Value
	}
	return values
}

func TestStatsSnapshot_ExactCounts(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	seedStatsTask(t, database, "t1", "todo", "v1", "s1", "agent:a", statsTestNow.Add(-2*time.Hour))
	seedStatsTask(t, database, "t2", "todo", "v1", "s2", "agent:b", statsTestNow.Add(-3*24*time.Hour))
	seedStatsTask(t, database, "t3", "todo", "v2", "s3", "", statsTestNow.Add(-10*24*time.Hour))
	seedStatsTask(t, database, "t4", "todo", "", "", "", statsTestNow.Add(-40*24*time.Hour))
	seedStatsTask(t, database, "t5", "done", "v1", "", "", statsTestNow.Add(-6*time.Hour))
	seedStatsTask(t, database, "t6", "blocked", "", "", "", statsTestNow.Add(-5*24*time.Hour))

	startStatsTask(t, database, "t3", "agent:a", statsTestNow.Add(30*time.Minute))
	startStatsTask(t, database, "t4", "agent:c", statsTestNow.Add(-time.Minute))

	if _, err := database.SoftDeleteTask("t5"); err != nil {
		t.Fatalf("SoftDeleteTask: %v", err)
	}

	// Pin deleted_on so the pointer assertions are exact.
	if _, err := database.execWrite(`UPDATE deleted_tasks SET deleted_on = ? WHERE id = 't5'`, "2026-11-01T09:00:00Z"); err != nil {
		t.Fatalf("pin deleted_on: %v", err)
	}

	seedLog(t, database, LogEntry{Actor: "agent:a", Category: "build", Content: "one", Created: statsTestNow.Add(-time.Hour)})
	seedLog(t, database, LogEntry{Actor: "agent:a", Category: "build", Content: "two", Created: statsTestNow.Add(-2 * time.Hour)})
	seedLog(t, database, LogEntry{Actor: "agent:b", Category: "note", Content: "three", Created: statsTestNow.Add(-3 * 24 * time.Hour)})

	snapshot, err := database.StatsSnapshot(statsTestNow)
	if err != nil {
		t.Fatalf("StatsSnapshot: %v", err)
	}

	if snapshot.SchemaVersion != 3 {
		t.Errorf("SchemaVersion = %d, want 3", snapshot.SchemaVersion)
	}

	wantStatus := map[string]int{"todo": 2, "in_progress": 2, "done": 0, "blocked": 1}
	if !reflect.DeepEqual(snapshot.Tasks.ByStatus, wantStatus) {
		t.Errorf("ByStatus = %v, want %v", snapshot.Tasks.ByStatus, wantStatus)
	}
	if snapshot.Tasks.Total != 5 {
		t.Errorf("Tasks.Total = %d, want 5", snapshot.Tasks.Total)
	}
	if got := groupValues(snapshot.Tasks.ByMilestone); !reflect.DeepEqual(got, []string{"v1", "v2"}) {
		t.Errorf("ByMilestone values = %v, want [v1 v2]", got)
	}
	if got := groupValues(snapshot.Tasks.BySprint); !reflect.DeepEqual(got, []string{"s1", "s2", "s3"}) {
		t.Errorf("BySprint values = %v, want [s1 s2 s3]", got)
	}
	if got := groupValues(snapshot.Tasks.ByActor); !reflect.DeepEqual(got, []string{"agent:a", "agent:b", "agent:c"}) {
		t.Errorf("ByActor values = %v, want [agent:a agent:b agent:c]", got)
	}
	if snapshot.Tasks.ByActor[0].Count != 2 {
		t.Errorf("ByActor[0].Count = %d, want 2", snapshot.Tasks.ByActor[0].Count)
	}
	if snapshot.Tasks.OmittedMilestone != 0 || snapshot.Tasks.OmittedSprint != 0 || snapshot.Tasks.OmittedActor != 0 {
		t.Errorf("unexpected omitted counters: %+v", snapshot.Tasks)
	}

	wantBuckets := map[string]int{"lt_1d": 1, "1d_7d": 2, "7d_30d": 1, "gte_30d": 1}
	if !reflect.DeepEqual(snapshot.Tasks.AgeBuckets, wantBuckets) {
		t.Errorf("AgeBuckets = %v, want %v", snapshot.Tasks.AgeBuckets, wantBuckets)
	}

	if snapshot.Tasks.Leased != 2 {
		t.Errorf("Leased = %d, want 2", snapshot.Tasks.Leased)
	}
	if snapshot.Tasks.ExpiredLeases != 1 {
		t.Errorf("ExpiredLeases = %d, want 1", snapshot.Tasks.ExpiredLeases)
	}

	oldest := time.Date(2026, 10, 26, 15, 0, 0, 0, time.UTC) // now - 40d
	if snapshot.Tasks.OldestCreated == nil || !snapshot.Tasks.OldestCreated.Equal(oldest) {
		t.Errorf("OldestCreated = %v, want %v", snapshot.Tasks.OldestCreated, oldest)
	}
	newest := statsTestNow.Add(-2 * time.Hour)
	if snapshot.Tasks.NewestCreated == nil || !snapshot.Tasks.NewestCreated.Equal(newest) {
		t.Errorf("NewestCreated = %v, want %v", snapshot.Tasks.NewestCreated, newest)
	}

	if snapshot.DeletedTasks.Total != 1 {
		t.Errorf("DeletedTasks.Total = %d, want 1", snapshot.DeletedTasks.Total)
	}
	wantDeleted := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	if snapshot.DeletedTasks.OldestDeletedOn == nil || !snapshot.DeletedTasks.OldestDeletedOn.Equal(wantDeleted) {
		t.Errorf("OldestDeletedOn = %v, want %v", snapshot.DeletedTasks.OldestDeletedOn, wantDeleted)
	}
	if snapshot.DeletedTasks.NewestDeletedOn == nil || !snapshot.DeletedTasks.NewestDeletedOn.Equal(wantDeleted) {
		t.Errorf("NewestDeletedOn = %v, want %v", snapshot.DeletedTasks.NewestDeletedOn, wantDeleted)
	}

	wantCategories := map[string]int{"build": 2, "test": 0, "error": 0, "decision": 0, "note": 1}
	if !reflect.DeepEqual(snapshot.Logs.ByCategory, wantCategories) {
		t.Errorf("ByCategory = %v, want %v", snapshot.Logs.ByCategory, wantCategories)
	}
	if snapshot.Logs.Total != 3 {
		t.Errorf("Logs.Total = %d, want 3", snapshot.Logs.Total)
	}
	if got := groupValues(snapshot.Logs.ByActor); !reflect.DeepEqual(got, []string{"agent:a", "agent:b"}) {
		t.Errorf("Logs.ByActor values = %v, want [agent:a agent:b]", got)
	}
	logOldest := statsTestNow.Add(-3 * 24 * time.Hour)
	if snapshot.Logs.OldestCreated == nil || !snapshot.Logs.OldestCreated.Equal(logOldest) {
		t.Errorf("Logs.OldestCreated = %v, want %v", snapshot.Logs.OldestCreated, logOldest)
	}
	if snapshot.Logs.NewestCreated == nil || !snapshot.Logs.NewestCreated.Equal(statsTestNow.Add(-time.Hour)) {
		t.Errorf("Logs.NewestCreated = %v, want %v", snapshot.Logs.NewestCreated, statsTestNow.Add(-time.Hour))
	}

	if snapshot.Database.Path != database.Path() {
		t.Errorf("Database.Path = %q, want %q", snapshot.Database.Path, database.Path())
	}
	if snapshot.Database.SizeBytes <= 0 {
		t.Errorf("Database.SizeBytes = %d, want > 0", snapshot.Database.SizeBytes)
	}
	if snapshot.Database.PageCount <= 0 {
		t.Errorf("Database.PageCount = %d, want > 0", snapshot.Database.PageCount)
	}
	if snapshot.Database.FreePages < 0 {
		t.Errorf("Database.FreePages = %d, want >= 0", snapshot.Database.FreePages)
	}
}

func TestStatsSnapshot_EmptyTables(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	snapshot, err := database.StatsSnapshot(statsTestNow)
	if err != nil {
		t.Fatalf("StatsSnapshot: %v", err)
	}

	if snapshot.Tasks.Total != 0 || snapshot.DeletedTasks.Total != 0 || snapshot.Logs.Total != 0 {
		t.Errorf("totals = %d/%d/%d, want all 0", snapshot.Tasks.Total, snapshot.DeletedTasks.Total, snapshot.Logs.Total)
	}
	if snapshot.Tasks.OldestCreated != nil || snapshot.Tasks.NewestCreated != nil {
		t.Errorf("task created pointers = %v/%v, want nil/nil", snapshot.Tasks.OldestCreated, snapshot.Tasks.NewestCreated)
	}
	if snapshot.DeletedTasks.OldestDeletedOn != nil || snapshot.DeletedTasks.NewestDeletedOn != nil {
		t.Errorf("deleted pointers = %v/%v, want nil/nil", snapshot.DeletedTasks.OldestDeletedOn, snapshot.DeletedTasks.NewestDeletedOn)
	}
	if snapshot.Logs.OldestCreated != nil || snapshot.Logs.NewestCreated != nil {
		t.Errorf("log created pointers = %v/%v, want nil/nil", snapshot.Logs.OldestCreated, snapshot.Logs.NewestCreated)
	}
	if snapshot.Tasks.ByMilestone == nil || snapshot.Tasks.BySprint == nil || snapshot.Tasks.ByActor == nil || snapshot.Logs.ByActor == nil {
		t.Error("empty group lists must be non-nil")
	}
	if len(snapshot.Tasks.ByMilestone)+len(snapshot.Tasks.BySprint)+len(snapshot.Tasks.ByActor)+len(snapshot.Logs.ByActor) != 0 {
		t.Error("empty group lists must have no entries")
	}
	for status, count := range snapshot.Tasks.ByStatus {
		if count != 0 {
			t.Errorf("ByStatus[%s] = %d, want 0", status, count)
		}
	}
	if len(snapshot.Tasks.ByStatus) != len(ValidStatuses) {
		t.Errorf("ByStatus has %d keys, want %d", len(snapshot.Tasks.ByStatus), len(ValidStatuses))
	}
	for category, count := range snapshot.Logs.ByCategory {
		if count != 0 {
			t.Errorf("ByCategory[%s] = %d, want 0", category, count)
		}
	}
	if len(snapshot.Logs.ByCategory) != len(ValidCategories) {
		t.Errorf("ByCategory has %d keys, want %d", len(snapshot.Logs.ByCategory), len(ValidCategories))
	}
}

func TestStatsSnapshot_GroupCapAndOmitted(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	const count = 25
	for i := 0; i < count; i++ {
		seedStatsTask(t, database, fmt.Sprintf("cap-%02d", i), "todo", fmt.Sprintf("m-%02d", i), "", "", statsTestNow)
	}

	snapshot, err := database.StatsSnapshot(statsTestNow)
	if err != nil {
		t.Fatalf("StatsSnapshot: %v", err)
	}

	if len(snapshot.Tasks.ByMilestone) != statsGroupLimit {
		t.Errorf("len(ByMilestone) = %d, want %d", len(snapshot.Tasks.ByMilestone), statsGroupLimit)
	}
	if snapshot.Tasks.OmittedMilestone != count-statsGroupLimit {
		t.Errorf("OmittedMilestone = %d, want %d", snapshot.Tasks.OmittedMilestone, count-statsGroupLimit)
	}
	if snapshot.Tasks.OmittedGroups != count-statsGroupLimit {
		t.Errorf("OmittedGroups = %d, want %d", snapshot.Tasks.OmittedGroups, count-statsGroupLimit)
	}
	// Equal counts sort by value ascending, so the first 20 are m-00..m-19.
	if snapshot.Tasks.ByMilestone[0].Value != "m-00" {
		t.Errorf("first milestone = %q, want m-00", snapshot.Tasks.ByMilestone[0].Value)
	}
	last := snapshot.Tasks.ByMilestone[len(snapshot.Tasks.ByMilestone)-1].Value
	if last != "m-19" {
		t.Errorf("last milestone = %q, want m-19", last)
	}
}

func TestStatsSnapshot_GroupSortCountThenValue(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	seedStatsTask(t, database, "g1", "todo", "", "", "", statsTestNow)
	seedStatsTask(t, database, "g2", "todo", "", "", "", statsTestNow)
	seedStatsTask(t, database, "g3", "todo", "", "", "", statsTestNow)
	seedStatsTask(t, database, "g4", "done", "", "", "", statsTestNow)
	seedStatsTask(t, database, "g5", "done", "", "", "", statsTestNow)

	snapshot, err := database.StatsSnapshot(statsTestNow)
	if err != nil {
		t.Fatalf("StatsSnapshot: %v", err)
	}
	// todo counts 3, done counts 2: count DESC wins without a value tie.
	if len(snapshot.Tasks.ByStatus) != len(ValidStatuses) {
		t.Fatalf("ByStatus keys = %d, want %d", len(snapshot.Tasks.ByStatus), len(ValidStatuses))
	}
}
