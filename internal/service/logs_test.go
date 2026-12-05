package service

// This file holds the service unit tests for the append-only project log
// (SPEC 12.2). It exercises validation, defaults, serialization, and the search
// and tail response shapes against a real temporary database.

import (
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

var logIDPattern = regexp.MustCompile(`^log-[0-9a-f]{16}$`)

// asCLIError asserts only the error type and code, so callers can inspect the
// message before they assert the payload.
func asCLIError(t *testing.T, err error, wantCode clierr.ErrorCode) *clierr.CLIError {
	t.Helper()

	if err == nil {
		t.Fatalf("expected error with code %s, got nil", wantCode)
	}

	var cliErr *clierr.CLIError
	if !errors.As(err, &cliErr) {
		t.Fatalf("expected *clierr.CLIError, got %T: %v", err, err)
	}
	if cliErr.Code != wantCode {
		t.Fatalf("expected code %s, got %s (message %q)", wantCode, cliErr.Code, cliErr.Message)
	}
	return cliErr
}

// assertCLIError asserts that err is a *clierr.CLIError with the wanted code,
// missing parameters, and invalid parameters. A nil wantMissing and a nil
// wantInvalid mean "no such payload".
func assertCLIError(t *testing.T, err error, wantCode clierr.ErrorCode, wantMissing []string, wantInvalid map[string]interface{}) *clierr.CLIError {
	t.Helper()

	cliErr := asCLIError(t, err, wantCode)
	if !slices.Equal(cliErr.MissingParams, wantMissing) {
		t.Fatalf("expected missing_parameters %v, got %v", wantMissing, cliErr.MissingParams)
	}
	if wantInvalid == nil {
		if len(cliErr.InvalidParams) != 0 {
			t.Fatalf("expected no invalid_parameters, got %v", cliErr.InvalidParams)
		}
		return cliErr
	}
	if len(cliErr.InvalidParams) != len(wantInvalid) {
		t.Fatalf("expected invalid_parameters with %d keys, got %v", len(wantInvalid), cliErr.InvalidParams)
	}
	for key, want := range wantInvalid {
		got, ok := cliErr.InvalidParams[key]
		if !ok {
			t.Fatalf("expected invalid_parameters key %q, got %v", key, cliErr.InvalidParams)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("expected invalid_parameters[%q] = %#v, got %#v", key, want, got)
		}
	}
	return cliErr
}

// mustAddLog adds one log entry through the service layer and fails the test on
// any error.
func mustAddLog(t *testing.T, database *db.DB, input *AddLogInput) *db.LogEntry {
	t.Helper()

	entry, err := AddLog(database, input)
	if err != nil {
		t.Fatalf("AddLog(%+v) failed: %v", input, err)
	}
	return entry
}

// seedLogEntries adds five deterministic entries for shape tests. The created
// values increase by one day so ordering is stable.
func seedLogEntries(t *testing.T, database *db.DB) []*db.LogEntry {
	t.Helper()

	inputs := []*AddLogInput{
		{
			Actor:    "agent-a",
			Category: "build",
			TaskID:   "task-1",
			Content:  "build alpha needle one",
			Metadata: `{"n":1}`,
			Created:  "2026-01-01T00:00:00Z",
		},
		{
			Actor:    "agent-a",
			Category: "test",
			Content:  "test beta needle two",
			Created:  "2026-01-02T00:00:00Z",
		},
		{
			Actor:    "agent-b",
			Category: "error",
			Content:  "error gamma three",
			Created:  "2026-01-03T00:00:00Z",
		},
		{
			Actor:    "agent-b",
			Category: "decision",
			Content:  "decision delta four",
			Metadata: `{ "n": 4 }`,
			Created:  "2026-01-04T00:00:00Z",
		},
		{
			Actor:    "agent-c",
			Category: "note",
			Content:  "note epsilon five",
			Metadata: `{ "n": 5 }`,
			Created:  "2026-01-05T00:00:00Z",
		},
	}

	entries := make([]*db.LogEntry, 0, len(inputs))
	for _, input := range inputs {
		entries = append(entries, mustAddLog(t, database, input))
	}
	return entries
}

func TestEscapeLogQuery(t *testing.T) {
	termless := "?!:"
	oversized := strings.Repeat("a", MaxLogQueryBytes+1)
	atCap := strings.Repeat("b", MaxLogQueryBytes)

	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "empty", raw: "", want: ""},
		{name: "whitespace only", raw: " \t\n ", want: ""},
		{name: "colon heavy", raw: "panic: nil map", want: `"panic:" "nil" "map"`},
		// SPEC 7.3: double internal quotes, then wrap the term. The term
		// `"hi"` therefore becomes `"""hi"""`.
		{name: "user quotes", raw: `he said "hi"`, want: `"he" "said" """hi"""`},
		{name: "whitespace collapse", raw: "  alpha \t beta\n  gamma  ", want: `"alpha" "beta" "gamma"`},
		{name: "drops punctuation-only fields", raw: "-- ... foo", want: `"foo"`},
		{name: "exactly 512 bytes", raw: atCap, want: `"` + atCap + `"`},
		{name: "oversized 513 bytes", raw: oversized, wantErr: true},
		{name: "punctuation only", raw: termless, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := EscapeLogQuery(tt.raw)
			if tt.wantErr {
				assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"query": tt.raw})
				return
			}
			if err != nil {
				t.Fatalf("EscapeLogQuery(%q) returned error: %v", tt.raw, err)
			}
			if got != tt.want {
				t.Fatalf("EscapeLogQuery(%q) = %q, want %q", tt.raw, got, tt.want)
			}
		})
	}
}

func TestParseMetadataField(t *testing.T) {
	atCapValue := strings.Repeat("a", MaxLogMetadataBytes-8)
	atCapCompact := `{"k":"` + atCapValue + `"}`
	if len(atCapCompact) != MaxLogMetadataBytes {
		t.Fatalf("test setup: compact length = %d, want %d", len(atCapCompact), MaxLogMetadataBytes)
	}

	overCapValue := strings.Repeat("a", MaxLogMetadataBytes-7)
	overCapCompact := `{"k":"` + overCapValue + `"}`
	if len(overCapCompact) != MaxLogMetadataBytes+1 {
		t.Fatalf("test setup: compact length = %d, want %d", len(overCapCompact), MaxLogMetadataBytes+1)
	}

	t.Run("nil doc", func(t *testing.T) {
		got, err := ParseMetadataField(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "" {
			t.Fatalf("expected empty metadata, got %q", got)
		}
	})

	t.Run("missing key", func(t *testing.T) {
		got, err := ParseMetadataField(map[string]interface{}{"actor": "agent-a"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != "" {
			t.Fatalf("expected empty metadata, got %q", got)
		}
	})

	t.Run("object is compacted", func(t *testing.T) {
		got, err := ParseMetadataField(map[string]interface{}{
			"metadata": map[string]interface{}{
				"b": float64(2),
				"a": float64(1),
			},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != `{"a":1,"b":2}` {
			t.Fatalf("expected compact object, got %q", got)
		}
	})

	t.Run("cap boundary accepted", func(t *testing.T) {
		got, err := ParseMetadataField(map[string]interface{}{
			"metadata": map[string]interface{}{"k": atCapValue},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != atCapCompact {
			t.Fatalf("expected 4096-byte compact metadata, got length %d", len(got))
		}
	})

	t.Run("cap boundary rejected", func(t *testing.T) {
		raw := map[string]interface{}{"k": overCapValue}
		_, err := ParseMetadataField(map[string]interface{}{"metadata": raw})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"metadata": raw})
	})

	rejections := []struct {
		name string
		raw  interface{}
	}{
		{name: "array", raw: []interface{}{"x"}},
		{name: "string", raw: "text"},
		{name: "number", raw: float64(42)},
		{name: "bool", raw: true},
		{name: "json null", raw: nil},
		{name: "malformed text", raw: "{bad"},
	}
	for _, tt := range rejections {
		t.Run("reject "+tt.name, func(t *testing.T) {
			_, err := ParseMetadataField(map[string]interface{}{"metadata": tt.raw})
			assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"metadata": tt.raw})
		})
	}
}

func TestAddLog_Validation(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	t.Run("nil input", func(t *testing.T) {
		_, err := AddLog(database, nil)
		assertCLIError(t, err, clierr.ErrMissingArgument, []string{"actor", "content"}, nil)
	})

	t.Run("actor missing", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Content: "body"})
		assertCLIError(t, err, clierr.ErrMissingArgument, []string{"actor"}, nil)
	})

	t.Run("actor blank", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Actor: "   ", Content: "body"})
		assertCLIError(t, err, clierr.ErrMissingArgument, []string{"actor"}, nil)
	})

	t.Run("actor over cap", func(t *testing.T) {
		actor := strings.Repeat("a", MaxLogActorBytes+1)
		_, err := AddLog(database, &AddLogInput{Actor: actor, Content: "body"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"actor": actor})
	})

	t.Run("content missing", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a"})
		assertCLIError(t, err, clierr.ErrMissingArgument, []string{"content"}, nil)
	})

	t.Run("content blank", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a", Content: " \t\n "})
		assertCLIError(t, err, clierr.ErrMissingArgument, []string{"content"}, nil)
	})

	t.Run("content over cap", func(t *testing.T) {
		content := strings.Repeat("c", MaxLogContentBytes+1)
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a", Content: content})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"content": content})
	})

	// Requirement: invalid_parameters must keep the raw supplied category.
	// Validation runs on the caller-supplied value while storage and filters
	// use the normalized value.
	t.Run("category rejected with original value", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a", Content: "body", Category: " docs "})
		cliErr := asCLIError(t, err, clierr.ErrInvalidArgument)
		for _, category := range db.ValidCategories {
			if !strings.Contains(cliErr.Message, category) {
				t.Fatalf("expected message to name %q, got %q", category, cliErr.Message)
			}
		}
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"category": " docs "})
	})

	t.Run("task_id over cap after trim", func(t *testing.T) {
		taskID := strings.Repeat("t", MaxLogTaskIDBytes+1)
		_, err := AddLog(database, &AddLogInput{
			Actor:   "agent-a",
			Content: "body",
			TaskID:  "  " + taskID + "  ",
		})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"task_id": taskID})
	})

	t.Run("created invalid text", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a", Content: "body", Created: "not-a-time"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"created": "not-a-time"})
	})

	t.Run("created over 24 hours in future", func(t *testing.T) {
		created := time.Now().UTC().Add(26 * time.Hour).Format(time.RFC3339)
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a", Content: "body", Created: created})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"created": created})
	})

	t.Run("metadata malformed", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a", Content: "body", Metadata: "{not json"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"metadata": "{not json"})
	})

	t.Run("metadata array", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a", Content: "body", Metadata: "[1,2]"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"metadata": "[1,2]"})
	})

	t.Run("metadata json null", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{Actor: "agent-a", Content: "body", Metadata: "null"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"metadata": "null"})
	})

	t.Run("metadata over cap", func(t *testing.T) {
		value := strings.Repeat("a", MaxLogMetadataBytes-7)
		decoded := map[string]interface{}{"k": value}
		_, err := AddLog(database, &AddLogInput{
			Actor:    "agent-a",
			Content:  "body",
			Metadata: `{"k":"` + value + `"}`,
		})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"metadata": decoded})
	})

	t.Run("client supplied id is rejected first", func(t *testing.T) {
		_, err := AddLog(database, &AddLogInput{ID: "log-deadbeefdeadbeef"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"id": "log-deadbeefdeadbeef"})
	})
}

func TestAddLog_Success(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	t.Run("exact caps accepted", func(t *testing.T) {
		actor := strings.Repeat("a", MaxLogActorBytes)
		content := strings.Repeat("c", MaxLogContentBytes)
		entry := mustAddLog(t, database, &AddLogInput{
			Actor:   actor,
			Content: content,
			Created: "2026-01-03T00:00:00Z",
		})
		if len(entry.Actor) != MaxLogActorBytes {
			t.Fatalf("expected actor length %d, got %d", MaxLogActorBytes, len(entry.Actor))
		}
		if len(entry.Content) != MaxLogContentBytes {
			t.Fatalf("expected content length %d, got %d", MaxLogContentBytes, len(entry.Content))
		}
	})

	t.Run("normalizes fields and generates id", func(t *testing.T) {
		entry := mustAddLog(t, database, &AddLogInput{
			Actor:    "  agent-a  ",
			Category: " BUILD ",
			TaskID:   "  task-1  ",
			Content:  "  hello world   ",
			Metadata: `{ "b": 2, "a": 1 }`,
			Created:  "2026-01-01T05:30:45.987654321+02:00",
		})

		if !logIDPattern.MatchString(entry.ID) {
			t.Fatalf("expected generated log ID, got %q", entry.ID)
		}
		if entry.Actor != "agent-a" {
			t.Fatalf("expected trimmed actor, got %q", entry.Actor)
		}
		if entry.Category != "build" {
			t.Fatalf("expected lowercase category, got %q", entry.Category)
		}
		if entry.TaskID != "task-1" {
			t.Fatalf("expected trimmed task_id, got %q", entry.TaskID)
		}
		if entry.Content != "  hello world" {
			t.Fatalf("expected trailing-trimmed content with leading spaces, got %q", entry.Content)
		}
		if entry.Metadata != `{"a":1,"b":2}` {
			t.Fatalf("expected compact metadata, got %q", entry.Metadata)
		}
		if got := entry.Created.Format(time.RFC3339); got != "2026-01-01T03:30:45Z" {
			t.Fatalf("expected canonical UTC seconds, got %q", got)
		}
	})

	t.Run("default category and absent metadata", func(t *testing.T) {
		entry := mustAddLog(t, database, &AddLogInput{
			Actor:   "agent-b",
			Content: "plain note",
			Created: "2026-01-02T00:00:00Z",
		})
		if entry.Category != "note" {
			t.Fatalf("expected default category note, got %q", entry.Category)
		}
		if entry.Metadata != "" {
			t.Fatalf("expected empty metadata, got %q", entry.Metadata)
		}
		if entry.TaskID != "" {
			t.Fatalf("expected empty task_id, got %q", entry.TaskID)
		}
	})

	t.Run("near future accepted", func(t *testing.T) {
		nearFuture := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
		entry := mustAddLog(t, database, &AddLogInput{
			Actor:   "agent-c",
			Content: "near future entry",
			Created: nearFuture.Format(time.RFC3339),
		})
		if got := entry.Created.Format(time.RFC3339); got != nearFuture.Format(time.RFC3339) {
			t.Fatalf("expected created %q, got %q", nearFuture.Format(time.RFC3339), got)
		}
	})
}

func TestLogDefaults(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	t.Run("search nil input", func(t *testing.T) {
		out, err := SearchLogs(database, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Limit != DefaultSearchLimit {
			t.Fatalf("expected limit %d, got %d", DefaultSearchLimit, out.Limit)
		}
		if out.Offset != 0 {
			t.Fatalf("expected offset 0, got %d", out.Offset)
		}
		if out.Entries == nil {
			t.Fatal("expected non-nil entries slice")
		}
		if out.Total != 0 || out.HasMore {
			t.Fatalf("expected empty result, got total=%d has_more=%v", out.Total, out.HasMore)
		}
		if out.Query != "" {
			t.Fatalf("expected empty query echo, got %q", out.Query)
		}
	})

	t.Run("search empty input", func(t *testing.T) {
		out, err := SearchLogs(database, &SearchLogsInput{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Limit != DefaultSearchLimit {
			t.Fatalf("expected limit %d, got %d", DefaultSearchLimit, out.Limit)
		}
		if out.Offset != 0 {
			t.Fatalf("expected offset 0, got %d", out.Offset)
		}
	})

	t.Run("tail nil input", func(t *testing.T) {
		out, err := TailLogs(database, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Limit != DefaultTailLimit {
			t.Fatalf("expected limit %d, got %d", DefaultTailLimit, out.Limit)
		}
		if out.Entries == nil {
			t.Fatal("expected non-nil entries slice")
		}
		if out.Count != 0 || out.HasMore {
			t.Fatalf("expected empty result, got count=%d has_more=%v", out.Count, out.HasMore)
		}
	})

	t.Run("add default category note", func(t *testing.T) {
		entry := mustAddLog(t, database, &AddLogInput{
			Actor:   "agent-a",
			Content: "default category",
			Created: "2026-01-01T00:00:00Z",
		})
		if entry.Category != "note" {
			t.Fatalf("expected category note, got %q", entry.Category)
		}
	})
}

func TestLogLimitValidation(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	for _, limit := range []int{1, 100} {
		t.Run("search accepts "+strconv.Itoa(limit), func(t *testing.T) {
			out, err := SearchLogs(database, &SearchLogsInput{Limit: limit})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if out.Limit != limit {
				t.Fatalf("expected limit %d, got %d", limit, out.Limit)
			}
		})
	}
	for _, limit := range []int{-1, 101, 1000} {
		t.Run("search rejects "+strconv.Itoa(limit), func(t *testing.T) {
			_, err := SearchLogs(database, &SearchLogsInput{Limit: limit})
			assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"limit": limit})
		})
	}

	for _, limit := range []int{1, 100} {
		t.Run("tail accepts "+strconv.Itoa(limit), func(t *testing.T) {
			out, err := TailLogs(database, &TailLogsInput{Limit: limit})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if out.Limit != limit {
				t.Fatalf("expected limit %d, got %d", limit, out.Limit)
			}
		})
	}
	for _, limit := range []int{-1, 101, 1000} {
		t.Run("tail rejects "+strconv.Itoa(limit), func(t *testing.T) {
			_, err := TailLogs(database, &TailLogsInput{Limit: limit})
			assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"limit": limit})
		})
	}
}

func TestLogOffsetValidation(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	for _, offset := range []int{0, 100000} {
		t.Run("search accepts "+strconv.Itoa(offset), func(t *testing.T) {
			out, err := SearchLogs(database, &SearchLogsInput{Offset: offset})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if out.Offset != offset {
				t.Fatalf("expected offset %d, got %d", offset, out.Offset)
			}
			if out.Entries == nil {
				t.Fatal("expected non-nil entries slice")
			}
		})
	}
	for _, offset := range []int{-1, 100001} {
		t.Run("search rejects "+strconv.Itoa(offset), func(t *testing.T) {
			_, err := SearchLogs(database, &SearchLogsInput{Offset: offset})
			assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"offset": offset})
		})
	}
}

func TestLogTimeBounds(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	t.Run("search accepts valid bounds", func(t *testing.T) {
		_, err := SearchLogs(database, &SearchLogsInput{
			Since: "2026-01-02T00:00:00Z",
			Until: "2026-01-04T00:00:00+00:00",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("tail accepts valid bounds", func(t *testing.T) {
		_, err := TailLogs(database, &TailLogsInput{
			Since: "2026-01-02T00:00:00Z",
			Until: "2026-01-04T00:00:00Z",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("search rejects bad since", func(t *testing.T) {
		_, err := SearchLogs(database, &SearchLogsInput{Since: "yesterday"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"since": "yesterday"})
	})

	t.Run("search rejects bad until", func(t *testing.T) {
		_, err := SearchLogs(database, &SearchLogsInput{Until: "tomorrow"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"until": "tomorrow"})
	})

	t.Run("search rejects reversed bounds", func(t *testing.T) {
		since := "2026-01-04T00:00:00Z"
		until := "2026-01-02T00:00:00Z"
		_, err := SearchLogs(database, &SearchLogsInput{Since: since, Until: until})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{
			"since": since,
			"until": until,
		})
	})

	t.Run("tail rejects bad since", func(t *testing.T) {
		_, err := TailLogs(database, &TailLogsInput{Since: "yesterday"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"since": "yesterday"})
	})

	t.Run("tail rejects bad until", func(t *testing.T) {
		_, err := TailLogs(database, &TailLogsInput{Until: "tomorrow"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"until": "tomorrow"})
	})

	t.Run("tail rejects reversed bounds", func(t *testing.T) {
		since := "2026-01-04T00:00:00Z"
		until := "2026-01-02T00:00:00Z"
		_, err := TailLogs(database, &TailLogsInput{Since: since, Until: until})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{
			"since": since,
			"until": until,
		})
	})
}

func TestLogQueryValidation(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)

	t.Run("search rejects oversized query", func(t *testing.T) {
		query := strings.Repeat("a", MaxLogQueryBytes+1)
		_, err := SearchLogs(database, &SearchLogsInput{Query: query})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"query": query})
	})

	t.Run("search rejects punctuation-only query", func(t *testing.T) {
		_, err := SearchLogs(database, &SearchLogsInput{Query: "?!:"})
		assertCLIError(t, err, clierr.ErrInvalidArgument, nil, map[string]interface{}{"query": "?!:"})
	})

	t.Run("search accepts query at cap", func(t *testing.T) {
		query := strings.Repeat("b", MaxLogQueryBytes)
		out, err := SearchLogs(database, &SearchLogsInput{Query: query})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Query != query {
			t.Fatalf("expected echoed query, got %q", out.Query)
		}
	})
}

func mustMarshalObject(t *testing.T, value interface{}) map[string]interface{} {
	t.Helper()

	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	return doc
}

func TestLogItemSerialization(t *testing.T) {
	t.Run("search item omits content and metadata", func(t *testing.T) {
		item := LogItem{
			ID:            "log-0123456789abcdef",
			Created:       "2026-01-01T00:00:00Z",
			Actor:         "agent-a",
			Category:      "note",
			Excerpt:       "short excerpt",
			ContentLength: 12,
		}
		doc := mustMarshalObject(t, item)

		for _, key := range []string{"content", "metadata", "task_id", "score"} {
			if _, ok := doc[key]; ok {
				t.Fatalf("expected %q to be absent from search item, got %v", key, doc)
			}
		}
		if doc["excerpt"] != "short excerpt" {
			t.Fatalf("expected excerpt, got %v", doc["excerpt"])
		}
	})

	t.Run("tail item omits excerpt score and content_length", func(t *testing.T) {
		item := LogItem{
			ID:       "log-0123456789abcdef",
			Created:  "2026-01-01T00:00:00Z",
			Actor:    "agent-a",
			Category: "note",
			Content:  "full content",
			Metadata: `{"a":1}`,
		}
		doc := mustMarshalObject(t, item)

		for _, key := range []string{"excerpt", "score", "content_length", "task_id"} {
			if _, ok := doc[key]; ok {
				t.Fatalf("expected %q to be absent from tail item, got %v", key, doc)
			}
		}
		if doc["content"] != "full content" {
			t.Fatalf("expected full content, got %v", doc["content"])
		}
		if doc["metadata"] != `{"a":1}` {
			t.Fatalf("expected metadata string, got %v", doc["metadata"])
		}
	})

	t.Run("task_id present when set", func(t *testing.T) {
		item := LogItem{
			ID:       "log-0123456789abcdef",
			Created:  "2026-01-01T00:00:00Z",
			Actor:    "agent-a",
			TaskID:   "task-1",
			Category: "note",
			Content:  "body",
		}
		doc := mustMarshalObject(t, item)
		if doc["task_id"] != "task-1" {
			t.Fatalf("expected task_id task-1, got %v", doc["task_id"])
		}
	})

	t.Run("empty search output uses empty array", func(t *testing.T) {
		out := LogSearchOutput{Entries: []LogItem{}}
		data, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("marshal failed: %v", err)
		}
		text := string(data)
		if !strings.Contains(text, `"entries":[]`) {
			t.Fatalf("expected empty entries array, got %s", text)
		}
		if strings.Contains(text, `"entries":null`) {
			t.Fatalf("expected no null entries, got %s", text)
		}
	})
}

func TestSearchLogs_Shapes(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)
	seedLogEntries(t, database)

	t.Run("total is unpaged and first page has more", func(t *testing.T) {
		out, err := SearchLogs(database, &SearchLogsInput{Limit: 2, Offset: 0})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Total != 5 {
			t.Fatalf("expected total 5, got %d", out.Total)
		}
		if len(out.Entries) != 2 {
			t.Fatalf("expected 2 entries, got %d", len(out.Entries))
		}
		if !out.HasMore {
			t.Fatal("expected has_more true")
		}
		if out.Entries[0].Created != "2026-01-05T00:00:00Z" || out.Entries[1].Created != "2026-01-04T00:00:00Z" {
			t.Fatalf("expected newest-first order, got %q, %q", out.Entries[0].Created, out.Entries[1].Created)
		}
		if out.Entries[0].Excerpt == "" {
			t.Fatal("expected non-empty excerpt")
		}
		if out.Entries[0].Content != "" || out.Entries[0].Metadata != "" {
			t.Fatalf("expected search item without content or metadata, got %+v", out.Entries[0])
		}
		if out.Entries[0].Score != nil {
			t.Fatalf("expected nil score without query, got %v", *out.Entries[0].Score)
		}
	})

	t.Run("last page has no more", func(t *testing.T) {
		out, err := SearchLogs(database, &SearchLogsInput{Limit: 2, Offset: 4})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Total != 5 {
			t.Fatalf("expected total 5, got %d", out.Total)
		}
		if len(out.Entries) != 1 {
			t.Fatalf("expected 1 entry, got %d", len(out.Entries))
		}
		if out.HasMore {
			t.Fatal("expected has_more false")
		}
		if out.Entries[0].Created != "2026-01-01T00:00:00Z" {
			t.Fatalf("expected oldest entry, got %q", out.Entries[0].Created)
		}
	})

	t.Run("offset past end returns empty non-nil slice", func(t *testing.T) {
		out, err := SearchLogs(database, &SearchLogsInput{Limit: 2, Offset: 6})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Entries == nil {
			t.Fatal("expected non-nil entries slice")
		}
		if len(out.Entries) != 0 {
			t.Fatalf("expected 0 entries, got %d", len(out.Entries))
		}
		if out.Total != 5 {
			t.Fatalf("expected total 5, got %d", out.Total)
		}
		if out.HasMore {
			t.Fatal("expected has_more false")
		}

		data, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("marshal failed: %v", err)
		}
		if !strings.Contains(string(data), `"entries":[]`) {
			t.Fatalf("expected empty entries array, got %s", data)
		}
	})

	t.Run("query results carry score but no content", func(t *testing.T) {
		out, err := SearchLogs(database, &SearchLogsInput{Query: "needle"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if out.Total != 2 {
			t.Fatalf("expected total 2, got %d", out.Total)
		}
		if len(out.Entries) != 2 {
			t.Fatalf("expected 2 entries, got %d", len(out.Entries))
		}
		if out.Query != "needle" {
			t.Fatalf("expected query echo needle, got %q", out.Query)
		}
		for _, item := range out.Entries {
			if item.Score == nil {
				t.Fatalf("expected non-nil score for query result, got %+v", item)
			}
			if item.Content != "" || item.Metadata != "" {
				t.Fatalf("expected no content or metadata in search result, got %+v", item)
			}
			if item.Excerpt == "" {
				t.Fatalf("expected excerpt in search result, got %+v", item)
			}
		}
	})

	t.Run("query echo is trimmed and absent without query", func(t *testing.T) {
		withQuery, err := SearchLogs(database, &SearchLogsInput{Query: "  needle  "})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if withQuery.Query != "needle" {
			t.Fatalf("expected trimmed query echo, got %q", withQuery.Query)
		}

		withoutQuery, err := SearchLogs(database, &SearchLogsInput{})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if withoutQuery.Query != "" {
			t.Fatalf("expected empty query echo, got %q", withoutQuery.Query)
		}
	})
}

func TestTailLogs_Shapes(t *testing.T) {
	database := setupTestDB(t)
	defer teardownTestDB(t, database)
	seedLogEntries(t, database)

	t.Run("newest first with full content and more rows", func(t *testing.T) {
		out, err := TailLogs(database, &TailLogsInput{Limit: 3})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Entries) != 3 {
			t.Fatalf("expected 3 entries, got %d", len(out.Entries))
		}
		if out.Count != len(out.Entries) {
			t.Fatalf("expected count %d, got %d", len(out.Entries), out.Count)
		}
		if !out.HasMore {
			t.Fatal("expected has_more true")
		}

		wantCreated := []string{
			"2026-01-05T00:00:00Z",
			"2026-01-04T00:00:00Z",
			"2026-01-03T00:00:00Z",
		}
		for i, want := range wantCreated {
			if out.Entries[i].Created != want {
				t.Fatalf("entry %d: expected created %q, got %q", i, want, out.Entries[i].Created)
			}
		}

		newest := out.Entries[0]
		if newest.Content != "note epsilon five" {
			t.Fatalf("expected full content, got %q", newest.Content)
		}
		if newest.Metadata != `{"n":5}` {
			t.Fatalf("expected compact metadata string, got %q", newest.Metadata)
		}
		if newest.Excerpt != "" || newest.ContentLength != 0 || newest.Score != nil {
			t.Fatalf("expected no excerpt, content_length, or score, got %+v", newest)
		}
	})

	t.Run("limit above total has no more", func(t *testing.T) {
		out, err := TailLogs(database, &TailLogsInput{Limit: 10})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(out.Entries) != 5 {
			t.Fatalf("expected 5 entries, got %d", len(out.Entries))
		}
		if out.Count != 5 {
			t.Fatalf("expected count 5, got %d", out.Count)
		}
		if out.HasMore {
			t.Fatal("expected has_more false")
		}
	})
}
