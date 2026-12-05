package integration

import (
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/service"
)

// openDoctorReadOnly opens the fixture database read-only and runs the doctor
// service exactly as cmd/doctor.go does.
func openDoctorReadOnly(t *testing.T, cfg *TestConfig) *service.DoctorOutput {
	t.Helper()
	handle, err := db.OpenReadOnly(cfg.DBPath)
	if err != nil {
		t.Fatalf("OpenReadOnly(%s): %v", cfg.DBPath, err)
	}
	defer handle.Close()

	info := &service.AnchorInfo{
		Kind:       "dir",
		AnchorPath: cfg.ProjectRoot,
		DBPath:     cfg.DBPath,
		Chain:      []string{cfg.ProjectRoot},
	}
	out, err := service.Doctor(handle, info, time.Now())
	if err != nil {
		t.Fatalf("service.Doctor: %v", err)
	}
	return out
}

// doctorFindCheck returns the named check from the document.
func doctorFindCheck(t *testing.T, out *service.DoctorOutput, name string) service.DoctorCheck {
	t.Helper()
	for _, check := range out.Checks {
		if check.Name == name {
			return check
		}
	}
	t.Fatalf("check %q not present in %+v", name, out.Checks)
	return service.DoctorCheck{}
}

func TestDoctorIntegration_Healthy(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	if err := createTestTask(t, cfg, "int-1", "Integration task", "desc", "v1", "tester"); err != nil {
		t.Fatalf("createTestTask: %v", err)
	}
	if err := cfg.DB.CreateLog(&db.LogEntry{
		Actor:    "tester",
		Content:  "integration log entry",
		Category: "note",
		TaskID:   "int-1",
	}); err != nil {
		t.Fatalf("CreateLog: %v", err)
	}

	out := openDoctorReadOnly(t, cfg)
	if out.Status != "ok" {
		t.Errorf("Status = %q, want ok; checks: %+v", out.Status, out.Checks)
	}
	if out.Errors != 0 || out.Warnings != 0 {
		t.Errorf("errors=%d warnings=%d, want 0 and 0", out.Errors, out.Warnings)
	}
	if out.Database.UserVersion != 3 {
		t.Errorf("UserVersion = %d, want 3", out.Database.UserVersion)
	}
	for _, name := range []string{"anchor", "database_open", "quick_check", "schema_version", "logs_fts_integrity", "orphan_logs", "sizes", "writable"} {
		if check := doctorFindCheck(t, out, name); check.Status != "ok" {
			t.Errorf("%s status = %q (%s), want ok", name, check.Status, check.Detail)
		}
	}
}

func TestDoctorIntegration_OrphanLogs(t *testing.T) {
	cfg := setupTestDB(t)
	defer teardownTestDB(t, cfg)

	if err := cfg.DB.CreateLog(&db.LogEntry{
		Actor:    "tester",
		Content:  "orphan log entry",
		Category: "note",
		TaskID:   "does-not-exist",
	}); err != nil {
		t.Fatalf("CreateLog: %v", err)
	}

	out := openDoctorReadOnly(t, cfg)
	if out.Status != "warning" {
		t.Errorf("Status = %q, want warning", out.Status)
	}
	if out.Errors != 0 || out.Warnings != 1 {
		t.Errorf("errors=%d warnings=%d, want 0 and 1", out.Errors, out.Warnings)
	}
	orphan := doctorFindCheck(t, out, "orphan_logs")
	if orphan.Status != "warning" {
		t.Errorf("orphan_logs status = %q, want warning", orphan.Status)
	}
	if !strings.Contains(orphan.Detail, "reference missing tasks") {
		t.Errorf("orphan_logs detail = %q, want the missing-task sentence", orphan.Detail)
	}
}
