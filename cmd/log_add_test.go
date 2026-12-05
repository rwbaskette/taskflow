package cmd

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// logCLIResult captures one subprocess run of the taskflow binary.
type logCLIResult struct {
	Stdout string
	Stderr string
	Exit   int
}

// runLogCLI runs the built taskflow binary as a subprocess with an optional
// working directory, an isolated TASKFLOW_DIR, and optional stdin. It returns
// the real exit code. Every invocation uses a temp directory so the repository
// database is never touched.
func runLogCLI(t *testing.T, binPath, workDir, taskflowDir, stdin string, args ...string) logCLIResult {
	t.Helper()

	cmd := exec.Command(binPath, args...)
	if workDir != "" {
		cmd.Dir = workDir
	}

	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "TASKFLOW_DIR=") {
			continue
		}
		env = append(env, kv)
	}
	if taskflowDir != "" {
		env = append(env, "TASKFLOW_DIR="+taskflowDir)
	}
	cmd.Env = env

	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	exit := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("running taskflow %v: %v", args, err)
		}
		exit = exitErr.ExitCode()
	}

	return logCLIResult{Stdout: stdout.String(), Stderr: stderr.String(), Exit: exit}
}

// tempTaskflowDir returns a fresh directory to use as TASKFLOW_DIR. The
// database is created there by the TASKFLOW_DIR branch only.
func tempTaskflowDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "taskflow-db")
}

// decodeErrorJSON parses the single-line JSON error document on stderr.
func decodeErrorJSON(t *testing.T, stderr string) map[string]interface{} {
	t.Helper()
	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stderr)), &doc); err != nil {
		t.Fatalf("stderr is not a single JSON document: %v\nstderr: %q", err, stderr)
	}
	return doc
}

// assertLogAddSuccess asserts the SPEC 10.2 success contract: exit 0, exactly
// one compact JSON line on stdout, and the status/id/created/category fields.
func assertLogAddSuccess(t *testing.T, res logCLIResult) map[string]interface{} {
	t.Helper()
	if res.Exit != 0 {
		t.Fatalf("exit = %d, want 0\nstdout: %s\nstderr: %s", res.Exit, res.Stdout, res.Stderr)
	}
	if res.Stderr != "" {
		t.Errorf("stderr = %q, want empty", res.Stderr)
	}

	line := strings.TrimSuffix(res.Stdout, "\n")
	if line == "" {
		t.Fatal("stdout is empty, want one JSON line")
	}
	if strings.ContainsAny(line, "\r\n") {
		t.Errorf("stdout must be exactly one line, got %q", res.Stdout)
	}
	if line != strings.TrimSpace(line) {
		t.Errorf("stdout line has surrounding whitespace: %q", res.Stdout)
	}
	if strings.Contains(line, " ") {
		t.Errorf("stdout JSON must be compact (no spaces): %q", res.Stdout)
	}

	var doc map[string]interface{}
	if err := json.Unmarshal([]byte(line), &doc); err != nil {
		t.Fatalf("stdout is not JSON: %v\nstdout: %q", err, res.Stdout)
	}
	if doc["status"] != "ok" {
		t.Errorf("status = %v, want ok", doc["status"])
	}
	id, _ := doc["id"].(string)
	if !strings.HasPrefix(id, "log-") || len(id) != len("log-")+16 {
		t.Errorf("id = %q, want log- plus 16 hex characters", id)
	} else if _, err := hex.DecodeString(id[len("log-"):]); err != nil {
		t.Errorf("id = %q, want log- plus 16 hex characters: %v", id, err)
	}
	created, _ := doc["created"].(string)
	if _, err := time.Parse(time.RFC3339, created); err != nil {
		t.Errorf("created = %q is not RFC3339 second precision: %v", created, err)
	}
	if _, ok := doc["category"].(string); !ok {
		t.Errorf("category missing or not a string: %v", doc["category"])
	}
	return doc
}

// assertLogAddError asserts the JSON error contract: exit 1, empty stdout, and
// the given error_code.
func assertLogAddError(t *testing.T, res logCLIResult, wantCode string) map[string]interface{} {
	t.Helper()
	if res.Exit != 1 {
		t.Fatalf("exit = %d, want 1\nstdout: %s\nstderr: %s", res.Exit, res.Stdout, res.Stderr)
	}
	if strings.TrimSpace(res.Stdout) != "" {
		t.Errorf("stdout = %q, want empty on error", res.Stdout)
	}
	doc := decodeErrorJSON(t, res.Stderr)
	if doc["status"] != "error" {
		t.Errorf("status = %v, want error", doc["status"])
	}
	if doc["error_code"] != wantCode {
		t.Errorf("error_code = %v, want %s", doc["error_code"], wantCode)
	}
	if msg, _ := doc["message"].(string); msg == "" {
		t.Error("message is missing or empty")
	}
	return doc
}

// assertMissingParam asserts missing_parameters contains exactly the given
// single parameter.
func assertMissingParam(t *testing.T, doc map[string]interface{}, want string) {
	t.Helper()
	raw, ok := doc["missing_parameters"].([]interface{})
	if !ok {
		t.Fatalf("missing_parameters missing or not an array: %v", doc["missing_parameters"])
	}
	if len(raw) != 1 || raw[0] != want {
		t.Errorf("missing_parameters = %v, want [%q]", raw, want)
	}
}

// assertInvalidParam asserts invalid_parameters names the given field and
// returns its value.
func assertInvalidParam(t *testing.T, doc map[string]interface{}, field string) interface{} {
	t.Helper()
	params, ok := doc["invalid_parameters"].(map[string]interface{})
	if !ok {
		t.Fatalf("invalid_parameters missing or not an object: %v", doc["invalid_parameters"])
	}
	val, ok := params[field]
	if !ok {
		t.Fatalf("invalid_parameters does not name %q: %v", field, params)
	}
	return val
}

func TestLogCommandStructure(t *testing.T) {
	if logCmd.Use != "log" {
		t.Errorf("Use = %q, want %q", logCmd.Use, "log")
	}
	for _, field := range []struct{ name, value string }{
		{"Short", logCmd.Short},
		{"Long", logCmd.Long},
		{"Example", logCmd.Example},
	} {
		if strings.TrimSpace(field.value) == "" {
			t.Errorf("log command %s must not be empty", field.name)
		}
	}
	if logCmd.Run == nil {
		t.Fatal("log command needs Run to print help and exit 0")
	}
	if logCmd.RunE != nil {
		t.Error("log command must use Run, not RunE")
	}

	for _, want := range []string{
		"Categories: build, test, error, decision, note",
		"default: note",
		"append-only",
		"cannot be edited",
		"git",
		"actor and content",
		"required",
		"excerpts",
		"full entries",
	} {
		if !strings.Contains(logCmd.Long, want) {
			t.Errorf("log help must mention %q", want)
		}
	}

	registeredOnRoot := false
	for _, c := range rootCmd.Commands() {
		if c.Name() == "log" {
			registeredOnRoot = true
		}
	}
	if !registeredOnRoot {
		t.Error("log command is not registered on rootCmd")
	}

	registeredAdd := false
	for _, c := range logCmd.Commands() {
		if c.Name() == "add" {
			registeredAdd = true
		}
	}
	if !registeredAdd {
		t.Error("log add command is not registered on logCmd")
	}
}

func TestLogAddCommandStructure(t *testing.T) {
	if logAddCmd.Use != "add" {
		t.Errorf("Use = %q, want %q", logAddCmd.Use, "add")
	}
	if strings.TrimSpace(logAddCmd.Short) == "" {
		t.Error("Short must not be empty")
	}
	if strings.TrimSpace(logAddCmd.Long) == "" {
		t.Error("Long must not be empty")
	}
	if strings.TrimSpace(logAddCmd.Example) == "" {
		t.Error("Example must not be empty")
	}
	if logAddCmd.Run == nil {
		t.Fatal("log add needs Run, not RunE")
	}
	if logAddCmd.RunE != nil {
		t.Error("log add must not use RunE")
	}
	if logAddCmd.Args == nil {
		t.Fatal("log add must set Args (MaximumNArgs(1))")
	}
	if err := logAddCmd.Args(logAddCmd, nil); err != nil {
		t.Errorf("no arguments must be accepted: %v", err)
	}
	if err := logAddCmd.Args(logAddCmd, []string{"one"}); err != nil {
		t.Errorf("one argument must be accepted: %v", err)
	}
	if err := logAddCmd.Args(logAddCmd, []string{"one", "two"}); err == nil {
		t.Error("more than one argument must be rejected")
	}

	flag := logAddCmd.Flags().Lookup("json")
	if flag == nil {
		t.Fatal("json flag is not registered")
	}
	if flag.Shorthand != "j" {
		t.Errorf("json shorthand = %q, want %q", flag.Shorthand, "j")
	}
	if strings.TrimSpace(flag.Usage) == "" {
		t.Error("json flag must have a usage string")
	}
	if flag.DefValue != "" {
		t.Errorf("json default = %q, want empty", flag.DefValue)
	}

	for _, want := range []string{"actor", "content", "append-only", "diffs"} {
		if !strings.Contains(logAddCmd.Long, want) {
			t.Errorf("log add help must mention %q", want)
		}
	}
}

func TestLogCLIHelp(t *testing.T) {
	binPath, cleanup := buildTaskflowBinary(t)
	defer cleanup()
	dbDir := tempTaskflowDir(t)

	noSub := runLogCLI(t, binPath, "", dbDir, "", "log")
	if noSub.Exit != 0 {
		t.Fatalf("`log` exit = %d, want 0\nstdout: %s\nstderr: %s", noSub.Exit, noSub.Stdout, noSub.Stderr)
	}
	if !strings.Contains(noSub.Stdout, "Categories: build, test, error, decision, note") {
		t.Errorf("`log` help must list the five categories:\n%s", noSub.Stdout)
	}

	helpFlag := runLogCLI(t, binPath, "", dbDir, "", "log", "--help")
	if helpFlag.Exit != 0 {
		t.Fatalf("`log --help` exit = %d, want 0\nstdout: %s\nstderr: %s", helpFlag.Exit, helpFlag.Stdout, helpFlag.Stderr)
	}
	for _, want := range []string{
		"append-only",
		"default: note",
		"excerpts",
		"full entries",
		"actor and content",
	} {
		if !strings.Contains(helpFlag.Stdout, want) {
			t.Errorf("`log --help` must mention %q:\n%s", want, helpFlag.Stdout)
		}
	}

	addHelp := runLogCLI(t, binPath, "", dbDir, "", "log", "add", "--help")
	if addHelp.Exit != 0 {
		t.Fatalf("`log add --help` exit = %d, want 0\nstdout: %s\nstderr: %s", addHelp.Exit, addHelp.Stdout, addHelp.Stderr)
	}
	for _, want := range []string{"actor", "content", "append-only", "diffs"} {
		if !strings.Contains(addHelp.Stdout, want) {
			t.Errorf("`log add --help` must mention %q:\n%s", want, addHelp.Stdout)
		}
	}
}

func TestLogAddCommand(t *testing.T) {
	binPath, cleanup := buildTaskflowBinary(t)
	defer cleanup()

	t.Run("positional json", func(t *testing.T) {
		doc := assertLogAddSuccess(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","content":"positional entry"}`))
		if doc["category"] != "note" {
			t.Errorf("category = %v, want note", doc["category"])
		}
		if _, ok := doc["task_id"]; ok {
			t.Errorf("task_id must be omitted when absent: %v", doc)
		}
	})

	t.Run("json flag", func(t *testing.T) {
		doc := assertLogAddSuccess(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", "-j", `{"actor":"tester","category":"build","task_id":"12","content":"via flag"}`))
		if doc["category"] != "build" {
			t.Errorf("category = %v, want build", doc["category"])
		}
		if doc["task_id"] != "12" {
			t.Errorf("task_id = %v, want 12", doc["task_id"])
		}
	})

	t.Run("stdin dash", func(t *testing.T) {
		assertLogAddSuccess(t, runLogCLI(t, binPath, "", tempTaskflowDir(t),
			`{"actor":"tester","content":"from stdin"}`, "log", "add", "-"))
	})

	t.Run("category normalized", func(t *testing.T) {
		doc := assertLogAddSuccess(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","category":" BUILD ","content":"normalized"}`))
		if doc["category"] != "build" {
			t.Errorf("category = %v, want build", doc["category"])
		}
	})

	t.Run("created override normalized to UTC", func(t *testing.T) {
		doc := assertLogAddSuccess(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","content":"stamped","created":"2026-01-02T03:04:05+02:00"}`))
		if doc["created"] != "2026-01-02T01:04:05Z" {
			t.Errorf("created = %v, want 2026-01-02T01:04:05Z", doc["created"])
		}
	})

	t.Run("missing json", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "", "log", "add"), "MISSING_ARGUMENT")
		assertMissingParam(t, doc, "json")
	})

	t.Run("empty json argument", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "", "log", "add", ""), "MISSING_ARGUMENT")
		assertMissingParam(t, doc, "json")
	})

	t.Run("missing actor", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"content":"no actor"}`), "MISSING_ARGUMENT")
		assertMissingParam(t, doc, "actor")
	})

	t.Run("missing content", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester"}`), "MISSING_ARGUMENT")
		assertMissingParam(t, doc, "content")
	})

	t.Run("invalid json text", func(t *testing.T) {
		assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":`), "UNEXPECTED_ERROR")
	})

	t.Run("bad category keeps raw value", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","content":"x","category":"docs"}`), "INVALID_ARGUMENT")
		if got := assertInvalidParam(t, doc, "category"); got != "docs" {
			t.Errorf("invalid_parameters.category = %v, want docs", got)
		}
	})

	t.Run("client supplied id", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","content":"x","id":"log-supplied"}`), "INVALID_ARGUMENT")
		if got := assertInvalidParam(t, doc, "id"); got != "log-supplied" {
			t.Errorf("invalid_parameters.id = %v, want log-supplied", got)
		}
	})

	t.Run("client supplied empty id", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","content":"x","id":""}`), "INVALID_ARGUMENT")
		if got := assertInvalidParam(t, doc, "id"); got != "" {
			t.Errorf("invalid_parameters.id = %v, want empty string", got)
		}
	})

	t.Run("bad created", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","content":"x","created":"not-a-timestamp"}`), "INVALID_ARGUMENT")
		assertInvalidParam(t, doc, "created")
	})

	t.Run("metadata not an object", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","content":"x","metadata":[1,2]}`), "INVALID_ARGUMENT")
		assertInvalidParam(t, doc, "metadata")
	})

	t.Run("metadata null", func(t *testing.T) {
		doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
			"log", "add", `{"actor":"tester","content":"x","metadata":null}`), "INVALID_ARGUMENT")
		assertInvalidParam(t, doc, "metadata")
	})

	oversized := []struct {
		name    string
		field   string
		payload string
	}{
		{"content", "content", fmt.Sprintf(`{"actor":"tester","content":%q}`, strings.Repeat("x", 16385))},
		{"actor", "actor", fmt.Sprintf(`{"actor":%q,"content":"ok"}`, strings.Repeat("a", 201))},
		{"task_id", "task_id", fmt.Sprintf(`{"actor":"tester","content":"ok","task_id":%q}`, strings.Repeat("t", 129))},
		{"metadata", "metadata", fmt.Sprintf(`{"actor":"tester","content":"ok","metadata":{"k":%q}}`, strings.Repeat("m", 4100))},
	}
	for _, tc := range oversized {
		t.Run("oversized "+tc.name, func(t *testing.T) {
			doc := assertLogAddError(t, runLogCLI(t, binPath, "", tempTaskflowDir(t), "",
				"log", "add", tc.payload), "INVALID_ARGUMENT")
			assertInvalidParam(t, doc, tc.field)
		})
	}

	t.Run("anchor absent exits 2 with plain text", func(t *testing.T) {
		res := runLogCLI(t, binPath, t.TempDir(), "", "",
			"log", "add", `{"actor":"tester","content":"x"}`)
		if res.Exit != 2 {
			t.Fatalf("exit = %d, want 2\nstdout: %s\nstderr: %s", res.Exit, res.Stdout, res.Stderr)
		}
		if !strings.Contains(res.Stderr, "taskflow: no .taskflow anchor found") {
			t.Errorf("stderr must carry the plain-text anchor prefix:\n%s", res.Stderr)
		}
		if strings.Contains(res.Stderr, `"status"`) {
			t.Errorf("anchor error must be plain text, not JSON:\n%s", res.Stderr)
		}
	})

	t.Run("newer schema exits 2 with upgrade instruction", func(t *testing.T) {
		dbDir := tempTaskflowDir(t)
		if err := os.MkdirAll(dbDir, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		conn, err := sql.Open("sqlite", "file:"+filepath.Join(dbDir, "tasks.db"))
		if err != nil {
			t.Fatalf("open raw db: %v", err)
		}
		if _, err := conn.Exec("PRAGMA user_version = 99"); err != nil {
			conn.Close()
			t.Fatalf("set user_version: %v", err)
		}
		if err := conn.Close(); err != nil {
			t.Fatalf("close raw db: %v", err)
		}

		res := runLogCLI(t, binPath, "", dbDir, "",
			"log", "add", `{"actor":"tester","content":"x"}`)
		if res.Exit != 2 {
			t.Fatalf("exit = %d, want 2\nstdout: %s\nstderr: %s", res.Exit, res.Stdout, res.Stderr)
		}
		if !strings.Contains(res.Stderr, "newer than the supported version") {
			t.Errorf("stderr must report the newer schema:\n%s", res.Stderr)
		}
		if !strings.Contains(res.Stderr, "upgrade the taskflow binary") {
			t.Errorf("stderr must carry the upgrade instruction:\n%s", res.Stderr)
		}
	})

	t.Run("database failure exits 1 with UNEXPECTED_ERROR", func(t *testing.T) {
		root := t.TempDir()
		blocker := filepath.Join(root, "blocker")
		if err := os.WriteFile(blocker, []byte("not a directory"), 0o644); err != nil {
			t.Fatalf("write blocker file: %v", err)
		}
		dbDir := filepath.Join(blocker, "taskflow-db")

		res := runLogCLI(t, binPath, "", dbDir, "",
			"log", "add", `{"actor":"tester","content":"x"}`)
		assertLogAddError(t, res, "UNEXPECTED_ERROR")
	})
}
