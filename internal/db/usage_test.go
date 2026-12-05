package db

import "testing"

// usageRowCount returns the total number of rows in usage_events.
func usageRowCount(t *testing.T, database *DB) int {
	t.Helper()
	var n int
	if err := database.conn.QueryRow("SELECT COUNT(*) FROM usage_events").Scan(&n); err != nil {
		t.Fatalf("count usage_events: %v", err)
	}
	return n
}

func TestRecordUsage_Upsert(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	if err := database.RecordUsage("2026-12-05", "add", true, "", "cli"); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
	if err := database.RecordUsage("2026-12-05", "add", true, "", "cli"); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	if got := usageRowCount(t, database); got != 1 {
		t.Fatalf("rows after two identical writes = %d, want 1", got)
	}

	snapshot, err := database.UsageSnapshot()
	if err != nil {
		t.Fatalf("UsageSnapshot: %v", err)
	}
	if snapshot.Total != 2 {
		t.Errorf("Total = %d, want 2", snapshot.Total)
	}
	if len(snapshot.ByCommand) != 1 || snapshot.ByCommand[0].Count != 2 {
		t.Errorf("ByCommand = %+v, want one entry with count 2", snapshot.ByCommand)
	}

	// A different day creates a second row.
	if err := database.RecordUsage("2026-12-06", "add", true, "", "cli"); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
	if got := usageRowCount(t, database); got != 2 {
		t.Fatalf("rows after a new day = %d, want 2", got)
	}

	// A different client creates a second row on the same day.
	if err := database.RecordUsage("2026-12-05", "add", true, "", "plugin"); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}
	if got := usageRowCount(t, database); got != 3 {
		t.Fatalf("rows after a new client = %d, want 3", got)
	}
}

func TestRecordUsage_SuccessAndFailureCounts(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	calls := []struct {
		command   string
		success   bool
		errorCode string
	}{
		{"add", true, ""},
		{"add", true, ""},
		{"update", false, "INVALID_ARGUMENT"},
		{"update", false, "RESOURCE_NOT_FOUND"},
		{"delete", true, ""},
	}

	for _, c := range calls {
		if err := database.RecordUsage("2026-12-05", c.command, c.success, c.errorCode, "cli"); err != nil {
			t.Fatalf("RecordUsage(%q): %v", c.command, err)
		}
	}

	snapshot, err := database.UsageSnapshot()
	if err != nil {
		t.Fatalf("UsageSnapshot: %v", err)
	}
	if snapshot.Total != 5 {
		t.Errorf("Total = %d, want 5", snapshot.Total)
	}
	if snapshot.Failures != 2 {
		t.Errorf("Failures = %d, want 2", snapshot.Failures)
	}
	if snapshot.ByClient["cli"] != 5 {
		t.Errorf("ByClient[cli] = %d, want 5", snapshot.ByClient["cli"])
	}

	byCommand := map[string]UsageCommandCount{}
	for _, c := range snapshot.ByCommand {
		byCommand[c.Value] = c
	}
	if got := byCommand["add"]; got.Count != 2 || got.Failures != 0 {
		t.Errorf("add = %+v, want count 2 failures 0", got)
	}
	if got := byCommand["update"]; got.Count != 2 || got.Failures != 2 {
		t.Errorf("update = %+v, want count 2 failures 2", got)
	}
	if got := byCommand["delete"]; got.Count != 1 || got.Failures != 0 {
		t.Errorf("delete = %+v, want count 1 failures 0", got)
	}
}

func TestUsageSnapshot_Empty(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	snapshot, err := database.UsageSnapshot()
	if err != nil {
		t.Fatalf("UsageSnapshot: %v", err)
	}
	if snapshot.Total != 0 || snapshot.Failures != 0 {
		t.Errorf("totals = (%d, %d), want zero", snapshot.Total, snapshot.Failures)
	}
	if snapshot.ByCommand == nil || len(snapshot.ByCommand) != 0 {
		t.Errorf("ByCommand = %v, want empty non-nil slice", snapshot.ByCommand)
	}
	if snapshot.ByDay == nil || len(snapshot.ByDay) != 0 {
		t.Errorf("ByDay = %v, want empty non-nil slice", snapshot.ByDay)
	}
	if snapshot.ByClient == nil || len(snapshot.ByClient) != 0 {
		t.Errorf("ByClient = %v, want empty non-nil map", snapshot.ByClient)
	}
}

func TestUsageSnapshot_ByCommandOrdering(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	// "beta" and "alpha" tie at 3, so value ASC must put alpha first. "gamma"
	// has 4 and must lead; "delta" has 1 and must trail.
	for i := 0; i < 4; i++ {
		if err := database.RecordUsage("2026-12-05", "gamma", true, "", "cli"); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
	}
	for i := 0; i < 3; i++ {
		if err := database.RecordUsage("2026-12-05", "beta", true, "", "cli"); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
		if err := database.RecordUsage("2026-12-05", "alpha", true, "", "cli"); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
	}
	if err := database.RecordUsage("2026-12-05", "delta", true, "", "cli"); err != nil {
		t.Fatalf("RecordUsage: %v", err)
	}

	snapshot, err := database.UsageSnapshot()
	if err != nil {
		t.Fatalf("UsageSnapshot: %v", err)
	}

	want := []string{"gamma", "alpha", "beta", "delta"}
	if len(snapshot.ByCommand) != len(want) {
		t.Fatalf("ByCommand length = %d, want %d", len(snapshot.ByCommand), len(want))
	}
	for i, w := range want {
		if snapshot.ByCommand[i].Value != w {
			t.Errorf("ByCommand[%d] = %q, want %q", i, snapshot.ByCommand[i].Value, w)
		}
	}

	if len(snapshot.ByDay) != 1 || snapshot.ByDay[0].Value != "2026-12-05" || snapshot.ByDay[0].Count != 11 {
		t.Errorf("ByDay = %+v, want one day with count 11", snapshot.ByDay)
	}
}
