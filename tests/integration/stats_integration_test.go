package integration

// Integration coverage for the stats aggregates (SPEC 14.4).

import (
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/service"
)

func TestStatsIntegration(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	now := time.Date(2026, 12, 5, 15, 0, 0, 0, time.UTC)
	seed := func(id, status, milestone, sprint, actor string, created time.Time) {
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
		if err := cfg.DB.CreateTask(task); err != nil {
			t.Fatalf("CreateTask(%s): %v", id, err)
		}
	}

	seed("i1", "todo", "v1", "s1", "agent:a", now.Add(-time.Hour))
	seed("i2", "todo", "v1", "s1", "agent:b", now.Add(-time.Hour))
	seed("i3", "todo", "v2", "s2", "agent:a", now.Add(-2*24*time.Hour))
	seed("i4", "done", "v1", "", "", now.Add(-10*24*time.Hour))
	seed("i5", "todo", "v2", "", "", now.Add(-40*24*time.Hour))
	seed("i6", "blocked", "", "", "", now.Add(-time.Hour))

	if _, err := cfg.DB.StartTask("i5", "agent:c", now.Add(30*time.Minute), nil); err != nil {
		t.Fatalf("StartTask(i5): %v", err)
	}
	if _, err := cfg.DB.SoftDeleteTask("i6"); err != nil {
		t.Fatalf("SoftDeleteTask(i6): %v", err)
	}

	for _, entry := range []db.LogEntry{
		{Actor: "agent:a", Category: "build", Content: "build one", Created: now.Add(-time.Hour)},
		{Actor: "agent:a", Category: "build", Content: "build two", Created: now.Add(-2 * time.Hour)},
		{Actor: "agent:b", Category: "note", Content: "note one", Created: now.Add(-3 * 24 * time.Hour)},
	} {
		e := entry
		if err := cfg.DB.CreateLog(&e); err != nil {
			t.Fatalf("CreateLog: %v", err)
		}
	}

	output, err := service.Stats(cfg.DB, now, false)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	if output.SchemaVersion != 3 {
		t.Errorf("SchemaVersion = %d, want 3", output.SchemaVersion)
	}
	if output.Tasks.Total != 5 {
		t.Errorf("Tasks.Total = %d, want 5", output.Tasks.Total)
	}
	wantStatus := map[string]int{"todo": 3, "in_progress": 1, "done": 1, "blocked": 0}
	for status, count := range wantStatus {
		if output.Tasks.ByStatus[status] != count {
			t.Errorf("ByStatus[%s] = %d, want %d", status, output.Tasks.ByStatus[status], count)
		}
	}
	if len(output.Tasks.ByMilestone) != 2 || output.Tasks.ByMilestone[0].Value != "v1" || output.Tasks.ByMilestone[0].Count != 3 {
		t.Errorf("ByMilestone = %+v, want v1/3 then v2/2", output.Tasks.ByMilestone)
	}
	if len(output.Tasks.ByActor) != 3 || output.Tasks.ByActor[0].Value != "agent:a" || output.Tasks.ByActor[0].Count != 2 {
		t.Errorf("ByActor = %+v, want agent:a/2 first", output.Tasks.ByActor)
	}
	wantBuckets := map[string]int{"lt_1d": 2, "1d_7d": 1, "7d_30d": 1, "gte_30d": 1}
	for bucket, count := range wantBuckets {
		if output.Tasks.AgeBuckets[bucket] != count {
			t.Errorf("AgeBuckets[%s] = %d, want %d", bucket, output.Tasks.AgeBuckets[bucket], count)
		}
	}
	if output.Tasks.Leased != 1 {
		t.Errorf("Leased = %d, want 1", output.Tasks.Leased)
	}
	if output.Tasks.ExpiredLeases != 0 {
		t.Errorf("ExpiredLeases = %d, want 0", output.Tasks.ExpiredLeases)
	}
	if output.Tasks.OldestCreated == "" || output.Tasks.NewestCreated == "" {
		t.Errorf("task created bounds omitted: oldest %q newest %q", output.Tasks.OldestCreated, output.Tasks.NewestCreated)
	}

	if output.DeletedTasks.Total != 1 {
		t.Errorf("DeletedTasks.Total = %d, want 1", output.DeletedTasks.Total)
	}
	if output.DeletedTasks.OldestDeletedOn == "" || output.DeletedTasks.NewestDeletedOn == "" {
		t.Error("deleted_on bounds omitted for a non-empty deleted table")
	}

	if output.Logs.Total != 3 {
		t.Errorf("Logs.Total = %d, want 3", output.Logs.Total)
	}
	if output.Logs.ByCategory["build"] != 2 || output.Logs.ByCategory["note"] != 1 {
		t.Errorf("ByCategory = %v, want build 2 note 1", output.Logs.ByCategory)
	}
	if len(output.Logs.ByActor) != 2 || output.Logs.ByActor[0].Value != "agent:a" || output.Logs.ByActor[0].Count != 2 {
		t.Errorf("Logs.ByActor = %+v, want agent:a/2 then agent:b/1", output.Logs.ByActor)
	}

	if output.Database.Path != cfg.DBPath {
		t.Errorf("Database.Path = %q, want %q", output.Database.Path, cfg.DBPath)
	}
	if output.Database.SizeBytes <= 0 || output.Database.PageCount <= 0 {
		t.Errorf("Database facts invalid: size %d, pages %d", output.Database.SizeBytes, output.Database.PageCount)
	}
}
