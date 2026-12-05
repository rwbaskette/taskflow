package service

// This file shapes the raw aggregate snapshot from internal/db into the stats
// document specified by SPEC 8.14. It performs no SQL and no writes. The usage
// section is deliberately absent: Milestone 9 adds it.

import (
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
)

// StatsGroupCount is one value/count pair in a stats group list.
type StatsGroupCount struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// StatsTaskOmittedGroups is the per-key omitted counter object for tasks.
type StatsTaskOmittedGroups struct {
	Milestone int `json:"milestone"`
	Sprint    int `json:"sprint"`
	Actor     int `json:"actor"`
}

// StatsTasks is the tasks section of the stats document.
type StatsTasks struct {
	Total         int                    `json:"total"`
	ByStatus      map[string]int         `json:"by_status"`
	ByMilestone   []StatsGroupCount      `json:"by_milestone"`
	BySprint      []StatsGroupCount      `json:"by_sprint"`
	ByActor       []StatsGroupCount      `json:"by_actor"`
	OmittedGroups StatsTaskOmittedGroups `json:"omitted_groups"`
	Leased        int                    `json:"leased"`
	ExpiredLeases int                    `json:"expired_leases"`
	AgeBuckets    map[string]int         `json:"age_buckets"`
	OldestCreated string                 `json:"oldest_created,omitempty"`
	NewestCreated string                 `json:"newest_created,omitempty"`
}

// StatsDeletedTasks is the deleted_tasks section of the stats document.
type StatsDeletedTasks struct {
	Total           int    `json:"total"`
	OldestDeletedOn string `json:"oldest_deleted_on,omitempty"`
	NewestDeletedOn string `json:"newest_deleted_on,omitempty"`
}

// StatsLogOmittedGroups is the per-key omitted counter object for logs.
type StatsLogOmittedGroups struct {
	Actor int `json:"actor"`
}

// StatsLogs is the logs section of the stats document.
type StatsLogs struct {
	Total         int                   `json:"total"`
	ByCategory    map[string]int        `json:"by_category"`
	ByActor       []StatsGroupCount     `json:"by_actor"`
	OmittedGroups StatsLogOmittedGroups `json:"omitted_groups"`
	OldestCreated string                `json:"oldest_created,omitempty"`
	NewestCreated string                `json:"newest_created,omitempty"`
}

// StatsDatabase is the database section of the stats document.
type StatsDatabase struct {
	Path         string `json:"path"`
	SizeBytes    int64  `json:"size_bytes"`
	WALSizeBytes int64  `json:"wal_size_bytes"`
	PageCount    int    `json:"page_count"`
	FreePages    int    `json:"free_pages"`
}

// StatsUsageCommand is one command entry in the usage section.
type StatsUsageCommand struct {
	Value string `json:"value"`
	Count int    `json:"count"`
}

// StatsUsage is the local usage section of the stats document. It is omitted
// on a schema version 2 database, which has no usage_events table.
type StatsUsage struct {
	Enabled   bool                `json:"enabled"`
	Total     int                 `json:"total"`
	Failures  int                 `json:"failures"`
	ByCommand []StatsUsageCommand `json:"by_command"`
	ByDay     []StatsGroupCount   `json:"by_day"`
	ByClient  map[string]int      `json:"by_client"`
}

// StatsOutput is the exact document in SPEC 8.14. Field order is the document
// order.
type StatsOutput struct {
	GeneratedAt   string            `json:"generated_at"`
	SchemaVersion int               `json:"schema_version"`
	Tasks         StatsTasks        `json:"tasks"`
	DeletedTasks  StatsDeletedTasks `json:"deleted_tasks"`
	Logs          StatsLogs         `json:"logs"`
	Database      StatsDatabase     `json:"database"`
	Usage         *StatsUsage       `json:"usage,omitempty"`
}

// Stats builds the stats document from a read-only database handle. now is
// passed in so the output is testable. telemetryEnabled is accepted now and
// used by the usage section in Milestone 9.
func Stats(database *db.DB, now time.Time, telemetryEnabled bool) (*StatsOutput, error) {
	// Read the version explicitly for the document; StatsSnapshot reads it
	// again to pick a version-safe query path (no v3 column on a v2 file).
	version, err := database.SchemaVersion()
	if err != nil {
		return nil, err
	}

	snapshot, err := database.StatsSnapshot(now)
	if err != nil {
		return nil, err
	}

	output := &StatsOutput{
		GeneratedAt:   FormatTime(now),
		SchemaVersion: version,
		Tasks: StatsTasks{
			Total:       snapshot.Tasks.Total,
			ByStatus:    snapshot.Tasks.ByStatus,
			ByMilestone: statsGroupCounts(snapshot.Tasks.ByMilestone),
			BySprint:    statsGroupCounts(snapshot.Tasks.BySprint),
			ByActor:     statsGroupCounts(snapshot.Tasks.ByActor),
			OmittedGroups: StatsTaskOmittedGroups{
				Milestone: snapshot.Tasks.OmittedMilestone,
				Sprint:    snapshot.Tasks.OmittedSprint,
				Actor:     snapshot.Tasks.OmittedActor,
			},
			Leased:        snapshot.Tasks.Leased,
			ExpiredLeases: snapshot.Tasks.ExpiredLeases,
			AgeBuckets:    snapshot.Tasks.AgeBuckets,
		},
		DeletedTasks: StatsDeletedTasks{
			Total: snapshot.DeletedTasks.Total,
		},
		Logs: StatsLogs{
			Total:      snapshot.Logs.Total,
			ByCategory: snapshot.Logs.ByCategory,
			ByActor:    statsGroupCounts(snapshot.Logs.ByActor),
			OmittedGroups: StatsLogOmittedGroups{
				Actor: snapshot.Logs.OmittedActor,
			},
		},
		Database: StatsDatabase{
			Path:         snapshot.Database.Path,
			SizeBytes:    snapshot.Database.SizeBytes,
			WALSizeBytes: snapshot.Database.WALSizeBytes,
			PageCount:    snapshot.Database.PageCount,
			FreePages:    snapshot.Database.FreePages,
		},
	}

	// The maps come zero-filled from the database layer; guard against a nil
	// map anyway so the document never emits null.
	if output.Tasks.ByStatus == nil {
		output.Tasks.ByStatus = map[string]int{}
	}
	if output.Tasks.AgeBuckets == nil {
		output.Tasks.AgeBuckets = map[string]int{}
	}
	if output.Logs.ByCategory == nil {
		output.Logs.ByCategory = map[string]int{}
	}

	if snapshot.Tasks.OldestCreated != nil {
		output.Tasks.OldestCreated = FormatTime(*snapshot.Tasks.OldestCreated)
	}
	if snapshot.Tasks.NewestCreated != nil {
		output.Tasks.NewestCreated = FormatTime(*snapshot.Tasks.NewestCreated)
	}
	if snapshot.DeletedTasks.OldestDeletedOn != nil {
		output.DeletedTasks.OldestDeletedOn = FormatTime(*snapshot.DeletedTasks.OldestDeletedOn)
	}
	if snapshot.DeletedTasks.NewestDeletedOn != nil {
		output.DeletedTasks.NewestDeletedOn = FormatTime(*snapshot.DeletedTasks.NewestDeletedOn)
	}
	if snapshot.Logs.OldestCreated != nil {
		output.Logs.OldestCreated = FormatTime(*snapshot.Logs.OldestCreated)
	}
	if snapshot.Logs.NewestCreated != nil {
		output.Logs.NewestCreated = FormatTime(*snapshot.Logs.NewestCreated)
	}

	// The usage section exists only at schema version 3.
	if version >= 3 {
		usageSnapshot, err := database.UsageSnapshot()
		if err != nil {
			return nil, err
		}
		usage := &StatsUsage{
			Enabled:   telemetryEnabled,
			Total:     usageSnapshot.Total,
			Failures:  usageSnapshot.Failures,
			ByCommand: make([]StatsUsageCommand, 0, len(usageSnapshot.ByCommand)),
			ByDay:     statsGroupCounts(usageSnapshot.ByDay),
			ByClient:  usageSnapshot.ByClient,
		}
		if usage.ByClient == nil {
			usage.ByClient = map[string]int{}
		}
		for _, command := range usageSnapshot.ByCommand {
			usage.ByCommand = append(usage.ByCommand, StatsUsageCommand{Value: command.Value, Count: command.Count})
		}
		output.Usage = usage
	}

	return output, nil
}

// statsGroupCounts maps database group counts to the document shape. It always
// returns a non-nil slice so an empty list marshals as [].
func statsGroupCounts(groups []db.GroupCount) []StatsGroupCount {
	out := make([]StatsGroupCount, 0, len(groups))
	for _, group := range groups {
		out = append(out, StatsGroupCount{Value: group.Value, Count: group.Count})
	}
	return out
}
