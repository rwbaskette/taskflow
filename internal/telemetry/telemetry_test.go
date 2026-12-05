package telemetry

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/db"
)

// newTestDatabase creates an initialized database at a temporary path and
// closes it, returning the path. NewDB runs the migrations, so the telemetry
// recorder finds the usage_events table.
func newTestDatabase(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.db")
	database, err := db.NewDB(path)
	if err != nil {
		t.Fatalf("db.NewDB: %v", err)
	}
	if err := database.Close(); err != nil {
		t.Fatalf("close test database: %v", err)
	}
	return path
}

// readSnapshot opens the database read-write and returns its usage snapshot.
func readSnapshot(t *testing.T, path string) *db.UsageSnapshot {
	t.Helper()
	database, err := db.NewDB(path)
	if err != nil {
		t.Fatalf("db.NewDB: %v", err)
	}
	defer func() {
		_ = database.Close()
	}()
	snapshot, err := database.UsageSnapshot()
	if err != nil {
		t.Fatalf("UsageSnapshot: %v", err)
	}
	return snapshot
}

func TestEnabled(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"", true},
		{"0", true},
		{"false", true},
		{"no", true},
		{"1", false},
		{"true", false},
		{"TRUE", false},
		{"True", false},
	}

	for _, c := range cases {
		t.Setenv(EnvDisable, c.value)
		if got := Enabled(); got != c.want {
			t.Errorf("Enabled() with %s=%q = %v, want %v", EnvDisable, c.value, got, c.want)
		}
	}
}

func TestClient(t *testing.T) {
	cases := []struct {
		value string
		want  string
	}{
		{"", "cli"},
		{"cli", "cli"},
		{"plugin", "plugin"},
		{"Plugin", "cli"},
		{"PLUGIN", "cli"},
		{" plugin", "cli"},
	}

	for _, c := range cases {
		t.Setenv(EnvClient, c.value)
		if got := Client(); got != c.want {
			t.Errorf("Client() with %s=%q = %q, want %q", EnvClient, c.value, got, c.want)
		}
	}
}

func TestRecordWritesRow(t *testing.T) {
	path := newTestDatabase(t)
	t.Setenv(EnvDisable, "")

	Record(path, "add", true, "", "cli")
	Record(path, "add", true, "", "cli")
	Record(path, "add", true, "", "cli")

	snapshot := readSnapshot(t, path)
	if snapshot.Total != 3 {
		t.Errorf("Total = %d, want 3", snapshot.Total)
	}
	if got := snapshot.ByClient["cli"]; got != 3 {
		t.Errorf("ByClient[cli] = %d, want 3", got)
	}
}

func TestRecordNoOpWhenDisabled(t *testing.T) {
	path := newTestDatabase(t)
	t.Setenv(EnvDisable, "1")

	Record(path, "add", true, "", "cli")

	snapshot := readSnapshot(t, path)
	if snapshot.Total != 0 {
		t.Errorf("Total = %d, want 0 when telemetry is disabled", snapshot.Total)
	}
}

func TestRecordNoOpWhenPathEmpty(t *testing.T) {
	t.Setenv(EnvDisable, "")
	// Must not panic and must not touch any database.
	Record("", "add", true, "", "cli")
}

func TestRecordNoOpWhenCommandEmpty(t *testing.T) {
	path := newTestDatabase(t)
	t.Setenv(EnvDisable, "")

	Record(path, "", true, "", "cli")

	snapshot := readSnapshot(t, path)
	if snapshot.Total != 0 {
		t.Errorf("Total = %d, want 0 when the command name is empty", snapshot.Total)
	}
}

func TestRecordUnopenableDatabaseIsNoOp(t *testing.T) {
	t.Setenv(EnvDisable, "")
	// A directory where the database file should be: NewDB cannot ping it, so
	// the recorder returns without an error or a panic.
	dirPath := filepath.Join(t.TempDir(), "not-a-db")
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	Record(dirPath, "add", true, "", "cli")
}

func TestSnapshotDocument(t *testing.T) {
	path := newTestDatabase(t)
	database, err := db.NewDB(path)
	if err != nil {
		t.Fatalf("db.NewDB: %v", err)
	}
	defer func() {
		_ = database.Close()
	}()

	calls := []struct {
		command   string
		success   bool
		errorCode string
		client    string
	}{
		{"add", true, "", "cli"},
		{"add", true, "", "cli"},
		{"update", false, "INVALID_ARGUMENT", "cli"},
		{"delete", true, "", "plugin"},
	}
	for _, c := range calls {
		if err := database.RecordUsage("2026-12-05", c.command, c.success, c.errorCode, c.client); err != nil {
			t.Fatalf("RecordUsage: %v", err)
		}
	}

	out, err := Snapshot(database)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	if out.Format != "taskflow-telemetry" {
		t.Errorf("Format = %q, want %q", out.Format, "taskflow-telemetry")
	}
	if out.FormatVersion != 1 {
		t.Errorf("FormatVersion = %d, want 1", out.FormatVersion)
	}
	if _, err := time.Parse(time.RFC3339, out.ExportedAt); err != nil {
		t.Errorf("ExportedAt = %q is not RFC3339: %v", out.ExportedAt, err)
	} else if !strings.HasSuffix(out.ExportedAt, "Z") {
		t.Errorf("ExportedAt = %q, want UTC Z form", out.ExportedAt)
	}
	if out.Totals.Invocations != 4 || out.Totals.Failures != 1 {
		t.Errorf("Totals = %+v, want invocations 4 failures 1", out.Totals)
	}
	if len(out.ByCommand) != 3 {
		t.Fatalf("ByCommand length = %d, want 3", len(out.ByCommand))
	}
	if out.ByCommand[0].Value != "add" || out.ByCommand[0].Count != 2 || out.ByCommand[0].Failures != 0 {
		t.Errorf("ByCommand[0] = %+v, want add/2/0", out.ByCommand[0])
	}
	if len(out.ByDay) != 1 || out.ByDay[0].Value != "2026-12-05" || out.ByDay[0].Count != 4 {
		t.Errorf("ByDay = %+v, want one day with count 4", out.ByDay)
	}
	if out.ByClient["cli"] != 3 || out.ByClient["plugin"] != 1 {
		t.Errorf("ByClient = %v, want cli 3 and plugin 1", out.ByClient)
	}
}

func TestSnapshotEmptyDocument(t *testing.T) {
	path := newTestDatabase(t)
	database, err := db.NewDB(path)
	if err != nil {
		t.Fatalf("db.NewDB: %v", err)
	}
	defer func() {
		_ = database.Close()
	}()

	out, err := Snapshot(database)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if out.ByCommand == nil || len(out.ByCommand) != 0 {
		t.Errorf("ByCommand = %v, want empty non-nil slice", out.ByCommand)
	}
	if out.ByDay == nil || len(out.ByDay) != 0 {
		t.Errorf("ByDay = %v, want empty non-nil slice", out.ByDay)
	}
	if out.ByClient == nil || len(out.ByClient) != 0 {
		t.Errorf("ByClient = %v, want empty non-nil map", out.ByClient)
	}
	if out.Totals.Invocations != 0 || out.Totals.Failures != 0 {
		t.Errorf("Totals = %+v, want zero", out.Totals)
	}
}

// TestNoNetworkImports scans every .go file under the module root and fails if
// any imports net, net/http, net/url, or another network package. The tmp/ and
// vendor/ trees are excluded.
func TestNoNetworkImports(t *testing.T) {
	root := filepath.Join("..", "..")
	root, err := filepath.Abs(root)
	if err != nil {
		t.Fatalf("abs module root: %v", err)
	}

	forbidden := map[string]bool{
		"net":      true,
		"net/http": true,
		"net/url":  true,
	}

	skipDirs := map[string]bool{
		"tmp":          true,
		"vendor":       true,
		"node_modules": true,
		".git":         true,
	}

	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}

		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		for _, imp := range file.Imports {
			spec, unquoteErr := strconv.Unquote(imp.Path.Value)
			if unquoteErr != nil {
				return unquoteErr
			}
			if forbidden[spec] {
				rel, relErr := filepath.Rel(root, path)
				if relErr != nil {
					rel = path
				}
				t.Errorf("%s imports %q: no file in the module may import a network package", filepath.ToSlash(rel), spec)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module root: %v", err)
	}
}

// TestModuleRootSanity guards the network scan: the module root must contain
// go.mod, otherwise the scan silently passes over the wrong tree.
func TestModuleRootSanity(t *testing.T) {
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("go.mod not found at module root %q: %v", root, err)
	}
}
