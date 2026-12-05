package service

// This file is the service layer for the append-only project log (SPEC 9.2).
// It holds input validation and response shaping only. All SQL lives in
// internal/db; this file never builds a query itself.

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

// Log input and output limits (SPEC 9.2 and sections 10.3/10.4).
const (
	// DefaultSearchLimit is the search limit applied when the caller does not
	// supply one.
	DefaultSearchLimit = 20
	// DefaultTailLimit is the tail limit applied when the caller does not
	// supply one.
	DefaultTailLimit = 10
	// MaxLogLimit is the upper bound for both search and tail limits.
	MaxLogLimit = 100
	// MaxLogContentBytes is the maximum stored content length in bytes.
	MaxLogContentBytes = 16384
	// MaxLogMetadataBytes is the maximum compact metadata JSON length in bytes.
	MaxLogMetadataBytes = 4096
	// MaxLogActorBytes is the maximum actor length in bytes.
	MaxLogActorBytes = 200
	// MaxLogTaskIDBytes is the maximum task_id length in bytes.
	MaxLogTaskIDBytes = 128
	// MaxLogQueryBytes is the maximum raw search query length in bytes.
	MaxLogQueryBytes = 512
	// SearchExcerptChars is the no-query excerpt length used by the database
	// layer (kept here so the contract is visible next to the other limits).
	SearchExcerptChars = 280
	// MaxLogOffset is the upper bound for the search offset; it guards against
	// accidental deep scans.
	MaxLogOffset = 100000
)

// AddLogInput carries the parsed `log add` document. ID exists only so the
// service can reject client-supplied IDs. It must always be empty on a valid
// request (SPEC 9.2). The cmd layer passes doc["id"] here when present.
type AddLogInput struct {
	Actor    string
	Category string
	TaskID   string
	Content  string
	Metadata string
	Created  string
	// ID is the client-supplied "id" field, if any; it is always rejected.
	ID string
}

// SearchLogsInput carries the parsed `log search` document.
type SearchLogsInput struct {
	Query    string
	Category string
	Actor    string
	TaskID   string
	Since    string
	Until    string
	Limit    int
	Offset   int
}

// TailLogsInput carries the parsed `log tail` document.
type TailLogsInput struct {
	Category string
	Actor    string
	TaskID   string
	Since    string
	Until    string
	Limit    int
}

// LogItem is one entry in search or tail output. Search items carry Excerpt
// and ContentLength; tail items carry Content and Metadata. Optional fields
// use omitempty so output stays small.
type LogItem struct {
	ID            string   `json:"id"`
	Created       string   `json:"created"`
	Actor         string   `json:"actor"`
	TaskID        string   `json:"task_id,omitempty"`
	Category      string   `json:"category"`
	Content       string   `json:"content,omitempty"`
	Excerpt       string   `json:"excerpt,omitempty"`
	ContentLength int      `json:"content_length,omitempty"`
	Score         *float64 `json:"score,omitempty"`
	Metadata      string   `json:"metadata,omitempty"`
}

// LogSearchOutput is the `log search` response: a ranked or recency-ordered
// window of excerpts plus pagination facts.
type LogSearchOutput struct {
	Entries []LogItem `json:"entries"`
	Total   int       `json:"total"`
	Limit   int       `json:"limit"`
	Offset  int       `json:"offset"`
	HasMore bool      `json:"has_more"`
	Query   string    `json:"query,omitempty"`
}

// LogTailOutput is the `log tail` response: the newest full entries for a
// scope plus pagination facts.
type LogTailOutput struct {
	Entries []LogItem `json:"entries"`
	Count   int       `json:"count"`
	Limit   int       `json:"limit"`
	HasMore bool      `json:"has_more"`
}

// parseLogTime parses an RFC3339 timestamp and normalizes it to canonical UTC
// second precision (SPEC 6.2). It reports false when the text is not a valid
// RFC3339(Nano) timestamp. All log time parsing goes through this helper.
func parseLogTime(raw string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC().Truncate(time.Second), true
}

// formatLogTime renders a timestamp in the canonical log form. All log time
// formatting goes through this helper.
func formatLogTime(t time.Time) string {
	return t.UTC().Truncate(time.Second).Format(time.RFC3339)
}

// invalidLogArg builds an INVALID_ARGUMENT CLIError for the named field with
// the offending value.
func invalidLogArg(field string, value interface{}, message string) *clierr.CLIError {
	return &clierr.CLIError{
		Code:    clierr.ErrInvalidArgument,
		Message: message,
		InvalidParams: map[string]interface{}{
			field: value,
		},
	}
}

// missingLogArgs builds a MISSING_ARGUMENT CLIError naming the missing
// parameters. The message form matches the single- and multi-field cases
// used by the log commands.
func missingLogArgs(message string, params ...string) *clierr.CLIError {
	return &clierr.CLIError{
		Code:          clierr.ErrMissingArgument,
		Message:       message,
		MissingParams: params,
	}
}

// normalizeLogCategory validates the raw category and returns the trimmed,
// lowercased value. Validation uses the caller-supplied input so errors record
// the raw value; the normalized value is used for storage and filtering. An
// empty result means "no filter / use the default".
func normalizeLogCategory(category string) (string, error) {
	if err := clierr.ValidateLogCategory(category); err != nil {
		return "", err
	}
	return strings.ToLower(strings.TrimSpace(category)), nil
}

// parseLogBounds parses the optional since/until bounds and checks their
// order. Empty strings mean unset (zero time).
func parseLogBounds(sinceRaw, untilRaw string) (since, until time.Time, err error) {
	if sinceRaw != "" {
		parsed, ok := parseLogTime(sinceRaw)
		if !ok {
			return time.Time{}, time.Time{}, invalidLogArg("since", sinceRaw, "since must be a valid RFC3339 timestamp")
		}
		since = parsed
	}
	if untilRaw != "" {
		parsed, ok := parseLogTime(untilRaw)
		if !ok {
			return time.Time{}, time.Time{}, invalidLogArg("until", untilRaw, "until must be a valid RFC3339 timestamp")
		}
		until = parsed
	}
	if !since.IsZero() && !until.IsZero() && since.After(until) {
		return time.Time{}, time.Time{}, &clierr.CLIError{
			Code:    clierr.ErrInvalidArgument,
			Message: "since must not be after until",
			InvalidParams: map[string]interface{}{
				"since": sinceRaw,
				"until": untilRaw,
			},
		}
	}
	return since, until, nil
}

// validateLogLimit applies the shared limit rules: zero means "not supplied"
// and falls back to def; anything below 1 or above MaxLogLimit is rejected.
func validateLogLimit(limit, def int) (int, error) {
	if limit == 0 {
		return def, nil
	}
	if limit < 1 || limit > MaxLogLimit {
		return 0, invalidLogArg("limit", limit, fmt.Sprintf("limit must be an integer between 1 and %d", MaxLogLimit))
	}
	return limit, nil
}

// AddLog validates the input, normalizes every field, and appends one log
// row through db.CreateLog. The returned entry reflects the stored state,
// including the generated ID and the stamped or normalized Created value.
// Validation failures return *clierr.CLIError; database errors are returned
// unchanged so cmd/ can map them.
func AddLog(database *db.DB, input *AddLogInput) (*db.LogEntry, error) {
	if input == nil {
		return nil, missingLogArgs("Missing required arguments: actor, content", "actor", "content")
	}

	// 1. Client-supplied IDs are rejected; IDs are generated by taskflow.
	if input.ID != "" {
		return nil, invalidLogArg("id", input.ID, "Log IDs are generated by taskflow and cannot be supplied")
	}

	// 2. Actor: required, trimmed, bounded.
	actor := strings.TrimSpace(input.Actor)
	if actor == "" {
		return nil, missingLogArgs("Missing required argument: actor", "actor")
	}
	if len(actor) > MaxLogActorBytes {
		return nil, invalidLogArg("actor", actor, fmt.Sprintf("actor must be at most %d bytes", MaxLogActorBytes))
	}

	// 3. Content: required, trailing whitespace removed, bounded. Leading
	// whitespace is preserved by design.
	if strings.TrimSpace(input.Content) == "" {
		return nil, missingLogArgs("Missing required argument: content", "content")
	}
	content := strings.TrimRightFunc(input.Content, unicode.IsSpace)
	if len(content) > MaxLogContentBytes {
		return nil, invalidLogArg("content", content, fmt.Sprintf("content must be at most %d bytes", MaxLogContentBytes))
	}

	// 4. Category: lowercase, trimmed, default note, checked against the
	// fixed set.
	category, err := normalizeLogCategory(input.Category)
	if err != nil {
		return nil, err
	}
	if category == "" {
		category = "note"
	}

	// 5. TaskID: optional, trimmed, bounded. No existence check by design
	// (SPEC 6.2).
	taskID := strings.TrimSpace(input.TaskID)
	if len(taskID) > MaxLogTaskIDBytes {
		return nil, invalidLogArg("task_id", taskID, fmt.Sprintf("task_id must be at most %d bytes", MaxLogTaskIDBytes))
	}

	// 6. Created: optional override, normalized to canonical UTC seconds. A
	// zero value lets db.CreateLog stamp now.
	var created time.Time
	if input.Created != "" {
		parsed, ok := parseLogTime(input.Created)
		if !ok {
			return nil, invalidLogArg("created", input.Created, "created must be a valid RFC3339 timestamp")
		}
		if parsed.After(time.Now().UTC().Add(24 * time.Hour)) {
			return nil, invalidLogArg("created", input.Created, "created must not be more than 24 hours in the future")
		}
		created = parsed
	}

	// 7. Metadata: optional JSON object, stored as compact text.
	metadata := ""
	if strings.TrimSpace(input.Metadata) != "" {
		var decoded interface{}
		if err := json.Unmarshal([]byte(input.Metadata), &decoded); err != nil {
			return nil, invalidLogArg("metadata", input.Metadata, "metadata must be a JSON object")
		}
		if _, ok := decoded.(map[string]interface{}); !ok {
			// JSON null decodes to nil and fails this assertion.
			return nil, invalidLogArg("metadata", input.Metadata, "metadata must be a JSON object")
		}
		compact, err := ParseMetadataField(map[string]interface{}{"metadata": decoded})
		if err != nil {
			return nil, err
		}
		metadata = compact
	}

	entry := &db.LogEntry{
		Actor:    actor,
		TaskID:   taskID,
		Category: category,
		Content:  content,
		Metadata: metadata,
		Created:  created,
	}

	if err := database.CreateLog(entry); err != nil {
		return nil, err
	}

	return entry, nil
}

// ParseMetadataField extracts doc["metadata"], accepts only a JSON object,
// re-marshals it compactly, and enforces the size cap. A missing key (or nil
// doc) means "no metadata" and returns "". The invalid_parameters payload
// carries the offending decoded value, not the compact text.
func ParseMetadataField(doc map[string]interface{}) (string, error) {
	if doc == nil {
		return "", nil
	}

	raw, exists := doc["metadata"]
	if !exists {
		return "", nil
	}
	if raw == nil {
		// JSON null: key present with a nil value.
		return "", invalidLogArg("metadata", nil, "metadata must be a JSON object")
	}

	obj, ok := raw.(map[string]interface{})
	if !ok {
		// Arrays, strings, numbers, and booleans are rejected.
		return "", invalidLogArg("metadata", raw, "metadata must be a JSON object")
	}

	compact, err := json.Marshal(obj)
	if err != nil {
		// A value that cannot be re-marshaled is treated as non-object.
		return "", invalidLogArg("metadata", raw, "metadata must be a JSON object")
	}

	if len(compact) > MaxLogMetadataBytes {
		return "", invalidLogArg("metadata", raw, fmt.Sprintf("metadata must be at most %d bytes", MaxLogMetadataBytes))
	}

	return string(compact), nil
}

// EscapeLogQuery turns a raw user query into a safe FTS5 expression (SPEC
// 7.3): each whitespace-separated term that contains at least one letter or
// digit is wrapped in double quotes with internal quotes doubled, and the
// terms are joined with single spaces. Adjacent quoted phrases form an
// implicit AND. An empty (or whitespace-only) query means "no full-text
// clause". A non-empty query whose terms all carry no letters or digits is
// rejected.
func EscapeLogQuery(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) > MaxLogQueryBytes {
		return "", invalidLogArg("query", raw, fmt.Sprintf("query must be at most %d bytes", MaxLogQueryBytes))
	}

	quoted := make([]string, 0, len(strings.Fields(trimmed)))
	for _, field := range strings.Fields(trimmed) {
		if !hasLetterOrDigit(field) {
			// Punctuation-only fields such as ":" or "--" carry no FTS token.
			continue
		}
		quoted = append(quoted, `"`+strings.ReplaceAll(field, `"`, `""`)+`"`)
	}

	if len(quoted) == 0 {
		return "", invalidLogArg("query", raw, "query must contain at least one searchable term")
	}

	return strings.Join(quoted, " "), nil
}

// hasLetterOrDigit reports whether s contains at least one Unicode letter or
// digit.
func hasLetterOrDigit(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// SearchLogs validates the input, escapes the query, runs the search, and
// shapes the response: excerpts and content lengths only (never full content
// or metadata), a score only when a query is present, and pagination facts
// from CountLogs.
func SearchLogs(database *db.DB, input *SearchLogsInput) (*LogSearchOutput, error) {
	if input == nil {
		input = &SearchLogsInput{}
	}

	limit, err := validateLogLimit(input.Limit, DefaultSearchLimit)
	if err != nil {
		return nil, err
	}

	offset := input.Offset
	if offset < 0 || offset > MaxLogOffset {
		return nil, invalidLogArg("offset", offset, fmt.Sprintf("offset must be an integer between 0 and %d", MaxLogOffset))
	}

	category, err := normalizeLogCategory(input.Category)
	if err != nil {
		return nil, err
	}

	escaped, err := EscapeLogQuery(input.Query)
	if err != nil {
		return nil, err
	}
	rawQuery := strings.TrimSpace(input.Query)

	since, until, err := parseLogBounds(input.Since, input.Until)
	if err != nil {
		return nil, err
	}

	actor := strings.TrimSpace(input.Actor)
	taskID := strings.TrimSpace(input.TaskID)

	filter := db.LogFilter{
		Query:    escaped,
		Category: category,
		Actor:    actor,
		TaskID:   taskID,
		Since:    since,
		Until:    until,
		Limit:    limit,
		Offset:   offset,
	}

	hits, err := database.SearchLogs(filter)
	if err != nil {
		return nil, err
	}

	total, err := database.CountLogs(filter)
	if err != nil {
		return nil, err
	}

	// make with capacity len(hits) keeps an empty result as [], never null.
	entries := make([]LogItem, 0, len(hits))
	for _, hit := range hits {
		item := LogItem{
			ID:            hit.Entry.ID,
			Created:       formatLogTime(hit.Entry.Created),
			Actor:         hit.Entry.Actor,
			TaskID:        hit.Entry.TaskID,
			Category:      hit.Entry.Category,
			Excerpt:       hit.Excerpt,
			ContentLength: hit.ContentLength,
		}
		if escaped != "" {
			score := hit.Score
			item.Score = &score
		}
		entries = append(entries, item)
	}

	output := &LogSearchOutput{
		Entries: entries,
		Total:   total,
		Limit:   limit,
		Offset:  offset,
		HasMore: offset+len(entries) < total,
	}
	if rawQuery != "" {
		output.Query = rawQuery
	}

	return output, nil
}

// TailLogs validates the input, runs the tail, and shapes the response: the
// newest full entries with metadata as a string, never excerpts or scores.
// db.TailLogs already drops the limit+1 probe row, so HasMore is computed
// from CountLogs over the same non-query filters.
func TailLogs(database *db.DB, input *TailLogsInput) (*LogTailOutput, error) {
	if input == nil {
		input = &TailLogsInput{}
	}

	limit, err := validateLogLimit(input.Limit, DefaultTailLimit)
	if err != nil {
		return nil, err
	}

	category, err := normalizeLogCategory(input.Category)
	if err != nil {
		return nil, err
	}

	since, until, err := parseLogBounds(input.Since, input.Until)
	if err != nil {
		return nil, err
	}

	actor := strings.TrimSpace(input.Actor)
	taskID := strings.TrimSpace(input.TaskID)

	filter := db.LogFilter{
		Category: category,
		Actor:    actor,
		TaskID:   taskID,
		Since:    since,
		Until:    until,
		Limit:    limit,
	}

	logEntries, err := database.TailLogs(filter)
	if err != nil {
		return nil, err
	}

	total, err := database.CountLogs(filter)
	if err != nil {
		return nil, err
	}

	items := make([]LogItem, 0, len(logEntries))
	for _, entry := range logEntries {
		items = append(items, LogItem{
			ID:       entry.ID,
			Created:  formatLogTime(entry.Created),
			Actor:    entry.Actor,
			TaskID:   entry.TaskID,
			Category: entry.Category,
			Content:  entry.Content,
			Metadata: entry.Metadata,
		})
	}

	return &LogTailOutput{
		Entries: items,
		Count:   len(items),
		Limit:   limit,
		HasMore: total > len(items),
	}, nil
}
