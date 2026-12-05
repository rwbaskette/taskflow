package db

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

const harmlessUsageInsert = "INSERT INTO usage_events (day, command, success, error_code, client) VALUES ('2026-01-01','test',1,'','unit')"

// countUsageEvents returns how many usage_events rows carry the given command.
func countUsageEvents(t *testing.T, db *DB, command string) int {
	t.Helper()
	var n int
	if err := db.conn.QueryRow("SELECT COUNT(*) FROM usage_events WHERE command = ?", command).Scan(&n); err != nil {
		t.Fatalf("count usage_events: %v", err)
	}
	return n
}

func TestExecWrite_RetriesBusy(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	old := writeTestHook
	defer func() { writeTestHook = old }()

	busy := errors.New("database is locked (5) (SQLITE_BUSY)")
	attempts := 0
	writeTestHook = func(attempt int) error {
		attempts++
		if attempt <= 2 {
			return busy
		}
		return nil
	}

	if _, err := db.execWrite(harmlessUsageInsert); err != nil {
		t.Fatalf("execWrite returned error: %v", err)
	}
	if attempts != 3 {
		t.Errorf("attempts = %d, want 3", attempts)
	}
	if n := countUsageEvents(t, db, "test"); n != 1 {
		t.Errorf("usage_events rows = %d, want 1", n)
	}
}

func TestExecWrite_StopsAfterFiveAttempts(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	old := writeTestHook
	defer func() { writeTestHook = old }()

	var injected []error
	writeTestHook = func(attempt int) error {
		err := errors.New("database is locked (5) (SQLITE_BUSY)")
		injected = append(injected, err)
		return err
	}

	start := time.Now()
	_, err := db.execWrite(harmlessUsageInsert)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("execWrite returned nil error, want failure")
	}
	if len(injected) != writeRetryAttempts {
		t.Errorf("injected errors = %d, want %d", len(injected), writeRetryAttempts)
	}
	if len(injected) > 0 && !errors.Is(err, injected[len(injected)-1]) {
		t.Errorf("returned error %v does not wrap the last injected error %v", err, injected[len(injected)-1])
	}
	if elapsed > 2*time.Second {
		t.Errorf("elapsed = %v, want <= 2s", elapsed)
	}
	if n := countUsageEvents(t, db, "test"); n != 0 {
		t.Errorf("usage_events rows = %d, want 0", n)
	}
}

func TestWithWriteTx_RetriesWholeTransaction(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()

	old := writeTestHook
	defer func() { writeTestHook = old }()
	writeTestHook = nil

	busy := errors.New("database is locked (5) (SQLITE_BUSY)")
	calls := 0
	err := db.withWriteTx(func(tx *sql.Tx) error {
		calls++
		if calls == 1 {
			if _, e := tx.Exec("INSERT INTO usage_events (day, command, success, error_code, client) VALUES ('2026-01-01','rollback-probe',1,'','unit')"); e != nil {
				return e
			}
			return busy
		}
		_, e := tx.Exec("INSERT INTO usage_events (day, command, success, error_code, client) VALUES ('2026-01-02','retry-ok',1,'','unit')")
		return e
	})
	if err != nil {
		t.Fatalf("withWriteTx returned error: %v", err)
	}
	if calls != 2 {
		t.Errorf("calls = %d, want 2", calls)
	}
	if n := countUsageEvents(t, db, "rollback-probe"); n != 0 {
		t.Errorf("rollback-probe rows = %d, want 0", n)
	}
	if n := countUsageEvents(t, db, "retry-ok"); n != 1 {
		t.Errorf("retry-ok rows = %d, want 1", n)
	}
}

func TestNoDirectExecOutsideWriteFiles(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package directory: %v", err)
	}

	needle := "conn.Exec"
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if name == "write.go" || name == "migrate.go" {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if strings.Contains(string(data), needle) {
			t.Errorf("%s: direct conn.Exec outside the write path; use db.execWrite or db.withWriteTx", name)
		}
	}
}
