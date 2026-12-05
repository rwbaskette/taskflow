package service

// Portability: the export document shape and the whole-document import
// validation. Validation and JSON shaping live here; all SQL lives in
// internal/db. Import validates the entire document before any write and then
// asks the database layer to apply it in one transaction.

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/rwbaskette/taskflow/internal/clierr"
	"github.com/rwbaskette/taskflow/internal/db"
)

// MaxExportBytes is the largest import document accepted, in bytes (64 MiB).
const MaxExportBytes = 67108864

// maxImportBytes is the effective limit. It is a variable only so tests in this
// package can lower it; the production value is MaxExportBytes.
var maxImportBytes = MaxExportBytes

// exportNow is the clock seam for the export document timestamp. Tests set it
// to a fixed instant so the exported bytes are deterministic.
var exportNow = func() time.Time { return time.Now().UTC() }

// ExportInput carries the parsed export document.
type ExportInput struct {
	Path  string
	Force bool
}

// ExportOutput carries the exact document bytes and the section counts.
type ExportOutput struct {
	Document []byte
	Tasks    int
	Deleted  int
	Logs     int
}

// ImportInput carries the parsed import document. Reader is non-nil only for
// path "-".
type ImportInput struct {
	Path       string
	Mode       db.ImportMode
	OnConflict db.ConflictPolicy
	Confirm    bool
	Reader     io.Reader
}

// ImportResultOutput is the single-line success document for import.
type ImportResultOutput struct {
	Status       string          `json:"status"`
	Operation    string          `json:"operation"`
	Mode         string          `json:"mode"`
	Tasks        db.ImportCounts `json:"tasks"`
	DeletedTasks db.ImportCounts `json:"deleted_tasks"`
	Logs         db.ImportCounts `json:"logs"`
}

// ExportLogItem is one log entry in the export document. Metadata is a JSON
// object or the four bytes null, never a string.
type ExportLogItem struct {
	ID       string          `json:"id"`
	Created  string          `json:"created"`
	Actor    string          `json:"actor"`
	TaskID   string          `json:"task_id,omitempty"`
	Category string          `json:"category"`
	Content  string          `json:"content"`
	Metadata json.RawMessage `json:"metadata"`
}

// exportDeletedTask adds deleted_on to the shared task shape. The embedded
// db.Task supplies the TaskItem-compatible keys, including the omitted
// lease_until (always nil on a deleted snapshot).
type exportDeletedTask struct {
	db.Task
	DeletedOn string `json:"deleted_on"`
}

// exportDocument is the exact export wire shape (SPEC 8.16).
type exportDocument struct {
	Format        string              `json:"format"`
	FormatVersion int                 `json:"format_version"`
	ExportedAt    string              `json:"exported_at"`
	SchemaVersion int                 `json:"schema_version"`
	Tasks         []db.Task           `json:"tasks"`
	DeletedTasks  []exportDeletedTask `json:"deleted_tasks"`
	Logs          []ExportLogItem     `json:"logs"`
}

// Export reads the database and returns the indented export document. It
// requires schema version 3; a v2 database is refused with the upgrade
// message. When Path names a file it writes the document with os.WriteFile
// after the whole document marshals successfully. Path "-" (or an empty path)
// leaves the writing to the caller.
func Export(database *db.DB, input *ExportInput) (*ExportOutput, error) {
	if input == nil {
		input = &ExportInput{}
	}

	schemaVersion, err := database.SchemaVersion()
	if err != nil {
		return nil, err
	}
	if schemaVersion != 3 {
		return nil, invalidParamError("schema_version", schemaVersion,
			fmt.Sprintf("database schema version %d must be upgraded first; run taskflow init", schemaVersion))
	}

	raw, err := database.ReadExportDocument(exportNow())
	if err != nil {
		return nil, err
	}

	doc := exportDocument{
		Format:        raw.Format,
		FormatVersion: raw.FormatVersion,
		ExportedAt:    raw.ExportedAt.UTC().Truncate(time.Second).Format(time.RFC3339),
		SchemaVersion: raw.SchemaVersion,
		Tasks:         raw.Tasks,
		DeletedTasks:  make([]exportDeletedTask, 0, len(raw.DeletedTasks)),
		Logs:          make([]ExportLogItem, 0, len(raw.Logs)),
	}

	for _, deleted := range raw.DeletedTasks {
		doc.DeletedTasks = append(doc.DeletedTasks, exportDeletedTask{
			Task:      deleted.Task,
			DeletedOn: deleted.DeletedOn.UTC().Truncate(time.Second).Format(time.RFC3339),
		})
	}

	for _, entry := range raw.Logs {
		metadata := json.RawMessage("null")
		if strings.TrimSpace(entry.Metadata) != "" {
			if !json.Valid([]byte(entry.Metadata)) {
				return nil, fmt.Errorf("stored metadata for log %q is not valid JSON", entry.ID)
			}
			metadata = json.RawMessage(entry.Metadata)
		}
		doc.Logs = append(doc.Logs, ExportLogItem{
			ID:       entry.ID,
			Created:  entry.Created.UTC().Truncate(time.Second).Format(time.RFC3339),
			Actor:    entry.Actor,
			TaskID:   entry.TaskID,
			Category: entry.Category,
			Content:  entry.Content,
			Metadata: metadata,
		})
	}

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to encode export document: %w", err)
	}
	data = append(data, '\n')

	if input.Path != "" && input.Path != "-" {
		if !input.Force {
			if _, statErr := os.Stat(input.Path); statErr == nil {
				return nil, clierr.ResourceConflictError(
					fmt.Sprintf("%s already exists; pass \"force\":true to overwrite.", input.Path),
					map[string]interface{}{"reason": "file_exists"})
			} else if !os.IsNotExist(statErr) {
				return nil, statErr
			}
		}
		if err := os.WriteFile(input.Path, data, 0o644); err != nil {
			return nil, err
		}
	}

	return &ExportOutput{
		Document: data,
		Tasks:    len(raw.Tasks),
		Deleted:  len(raw.DeletedTasks),
		Logs:     len(raw.Logs),
	}, nil
}

// importDocument is the parsed import wire shape. The service owns these types
// so db.ExportDocument stays database-shaped.
type importDocument struct {
	Format        string              `json:"format"`
	FormatVersion int                 `json:"format_version"`
	ExportedAt    string              `json:"exported_at"`
	SchemaVersion int                 `json:"schema_version"`
	Tasks         []importTask        `json:"tasks"`
	DeletedTasks  []importDeletedTask `json:"deleted_tasks"`
	Logs          []importLog         `json:"logs"`
}

type importTask struct {
	ID           string   `json:"id"`
	Milestone    string   `json:"milestone"`
	Sprint       string   `json:"sprint"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Status       string   `json:"status"`
	Actor        string   `json:"actor"`
	BlockReasons []string `json:"block_reasons"`
	Created      string   `json:"created"`
	LastUpdated  string   `json:"last_updated"`
	Version      int64    `json:"version"`
}

type importDeletedTask struct {
	importTask
	DeletedOn string `json:"deleted_on"`
}

type importLog struct {
	ID       string          `json:"id"`
	Created  string          `json:"created"`
	Actor    string          `json:"actor"`
	TaskID   string          `json:"task_id"`
	Category string          `json:"category"`
	Content  string          `json:"content"`
	Metadata json.RawMessage `json:"metadata"`
}

// importStatusAliases mirrors the command-level status aliases so an import
// accepts the same status syntax as the single-shot commands.
var importStatusAliases = map[string]string{
	"pending":     "todo",
	"in-progress": "in_progress",
	"inprogress":  "in_progress",
	"completed":   "done",
}

// canonicalImportStatus normalizes a status value and reports whether it is
// storable. "all" is a list-only concept and is rejected here.
func canonicalImportStatus(raw string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	for _, status := range db.ValidStatuses {
		if status == value {
			return status, true
		}
	}
	canonical, ok := importStatusAliases[value]
	return canonical, ok
}

// parseImportTime parses one required timestamp and normalizes it to UTC
// second precision.
func parseImportTime(field, raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, invalidParamError(field, raw,
			fmt.Sprintf("The '%s' field must be a valid RFC3339 timestamp.", field))
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, invalidParamError(field, raw,
			fmt.Sprintf("The '%s' field must be a valid RFC3339 timestamp.", field))
	}
	return parsed.UTC().Truncate(time.Second), nil
}

// validateImportTask applies the same field rules as the single-shot task
// commands and returns the database row.
func validateImportTask(raw *importTask) (*db.Task, error) {
	id := strings.TrimSpace(raw.ID)
	if id == "" {
		return nil, invalidParamError("id", raw.ID, "The 'id' field must be a non-empty string.")
	}

	title := raw.Title
	if err := clierr.ValidateTitle(title); err != nil {
		return nil, err
	}

	status, ok := canonicalImportStatus(raw.Status)
	if !ok {
		return nil, invalidParamError("status", raw.Status,
			fmt.Sprintf("'%s' is not a valid task status.", raw.Status))
	}

	milestone := strings.TrimSpace(raw.Milestone)
	if err := clierr.ValidateMilestone(milestone); err != nil {
		return nil, err
	}
	sprint := strings.TrimSpace(raw.Sprint)
	if err := clierr.ValidateSprint(sprint); err != nil {
		return nil, err
	}
	actor := strings.TrimSpace(raw.Actor)
	if err := clierr.ValidateActor(actor); err != nil {
		return nil, err
	}

	if len(raw.BlockReasons) > MaxBlockReasons {
		return nil, invalidParamError("block_reasons", len(raw.BlockReasons),
			fmt.Sprintf("A task may have at most %d block reasons.", MaxBlockReasons))
	}
	for _, reason := range raw.BlockReasons {
		if len(reason) > MaxBlockReasonBytes {
			return nil, invalidParamError("block_reasons", reason,
				fmt.Sprintf("A block reason must be at most %d bytes.", MaxBlockReasonBytes))
		}
	}

	created, err := parseImportTime("created", raw.Created)
	if err != nil {
		return nil, err
	}
	lastUpdated, err := parseImportTime("last_updated", raw.LastUpdated)
	if err != nil {
		return nil, err
	}

	if raw.Version < 0 {
		return nil, invalidParamError("version", raw.Version,
			"The 'version' field must be an integer greater than or equal to 0.")
	}

	return &db.Task{
		ID:           id,
		Milestone:    milestone,
		Sprint:       sprint,
		Title:        title,
		Description:  raw.Description,
		Status:       status,
		Actor:        actor,
		BlockReasons: raw.BlockReasons,
		Created:      created,
		LastUpdated:  lastUpdated,
		Version:      raw.Version,
	}, nil
}

// validateImportLog applies the same field rules as `log add` and returns the
// stored row. The content is kept as supplied (already the exported value) and
// the original ID is retained.
func validateImportLog(raw *importLog) (*db.LogEntry, error) {
	id := strings.TrimSpace(raw.ID)
	if id == "" {
		return nil, invalidParamError("id", raw.ID, "The 'id' field must be a non-empty string.")
	}

	actor := strings.TrimSpace(raw.Actor)
	if actor == "" {
		return nil, invalidParamError("actor", raw.Actor, "The 'actor' field must be a non-empty string.")
	}
	if len(actor) > MaxLogActorBytes {
		return nil, invalidParamError("actor", actor,
			fmt.Sprintf("actor must be at most %d bytes", MaxLogActorBytes))
	}

	if strings.TrimSpace(raw.Content) == "" {
		return nil, invalidParamError("content", raw.Content, "The 'content' field must be a non-empty string.")
	}
	if len(raw.Content) > MaxLogContentBytes {
		return nil, invalidParamError("content", raw.Content,
			fmt.Sprintf("content must be at most %d bytes", MaxLogContentBytes))
	}

	category := strings.ToLower(strings.TrimSpace(raw.Category))
	if err := clierr.ValidateLogCategory(raw.Category); err != nil {
		return nil, err
	}
	if category == "" {
		category = "note"
	}

	taskID := strings.TrimSpace(raw.TaskID)
	if len(taskID) > MaxLogTaskIDBytes {
		return nil, invalidParamError("task_id", taskID,
			fmt.Sprintf("task_id must be at most %d bytes", MaxLogTaskIDBytes))
	}

	created, err := parseImportTime("created", raw.Created)
	if err != nil {
		return nil, err
	}

	metadata, err := importLogMetadata(raw.Metadata)
	if err != nil {
		return nil, err
	}

	return &db.LogEntry{
		ID:       id,
		Created:  created,
		Actor:    actor,
		TaskID:   taskID,
		Category: category,
		Content:  raw.Content,
		Metadata: metadata,
	}, nil
}

// importLogMetadata accepts a JSON object or null (and an absent key). An
// object is stored compactly; null becomes "". Anything else is rejected.
func importLogMetadata(raw json.RawMessage) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	var obj map[string]interface{}
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return "", invalidParamError("metadata", string(raw), "metadata must be a JSON object or null")
	}
	compact, err := json.Marshal(obj)
	if err != nil {
		return "", invalidParamError("metadata", string(raw), "metadata must be a JSON object or null")
	}
	if len(compact) > MaxLogMetadataBytes {
		return "", invalidParamError("metadata", string(raw),
			fmt.Sprintf("metadata must be at most %d bytes", MaxLogMetadataBytes))
	}
	return string(compact), nil
}

// Import validates a whole export document before any write and then applies it
// through the database layer's single transaction. Every validation failure is
// INVALID_ARGUMENT; a duplicate ID encountered during the write maps to
// RESOURCE_CONFLICT id_in_use.
func Import(database *db.DB, input *ImportInput) (*ImportResultOutput, error) {
	if input == nil {
		return nil, clierr.MissingArgumentError("input", "import requires an input document")
	}

	mode := input.Mode
	if mode == "" {
		mode = db.ImportMerge
	}
	if mode != db.ImportMerge && mode != db.ImportReplace {
		return nil, invalidParamError("mode", string(input.Mode),
			"The 'mode' parameter must be either \"merge\" or \"replace\".")
	}

	policy := input.OnConflict
	if policy == "" {
		policy = db.ConflictError
	}
	if policy != db.ConflictError && policy != db.ConflictSkip {
		return nil, invalidParamError("on_conflict", string(input.OnConflict),
			"The 'on_conflict' parameter must be either \"error\" or \"skip\".")
	}

	if mode == db.ImportReplace && !input.Confirm {
		return nil, invalidParamError("confirm", false,
			"Import mode \"replace\" requires \"confirm\":true.")
	}

	data, err := readImportDocument(input)
	if err != nil {
		return nil, err
	}

	var parsed importDocument
	if err := json.Unmarshal(data, &parsed); err != nil {
		return nil, invalidParamError("document", err.Error(), "The import document is not valid JSON.")
	}

	if parsed.Format != "taskflow-export" {
		return nil, invalidParamError("format", parsed.Format,
			"The 'format' field must be \"taskflow-export\".")
	}
	if parsed.FormatVersion != 1 {
		return nil, invalidParamError("format_version", parsed.FormatVersion,
			"The 'format_version' field must be 1.")
	}

	doc := &db.ExportDocument{
		Format:        parsed.Format,
		FormatVersion: parsed.FormatVersion,
		SchemaVersion: parsed.SchemaVersion,
		Tasks:         make([]db.Task, 0, len(parsed.Tasks)),
		DeletedTasks:  make([]db.DeletedTask, 0, len(parsed.DeletedTasks)),
		Logs:          make([]db.LogEntry, 0, len(parsed.Logs)),
	}

	seenTasks := make(map[string]struct{}, len(parsed.Tasks))
	for i := range parsed.Tasks {
		task, err := validateImportTask(&parsed.Tasks[i])
		if err != nil {
			return nil, err
		}
		if _, dup := seenTasks[task.ID]; dup {
			return nil, invalidParamError("id", task.ID,
				fmt.Sprintf("Duplicate task ID %q in the import document.", task.ID))
		}
		seenTasks[task.ID] = struct{}{}
		doc.Tasks = append(doc.Tasks, *task)
	}

	seenDeleted := make(map[string]struct{}, len(parsed.DeletedTasks))
	for i := range parsed.DeletedTasks {
		raw := &parsed.DeletedTasks[i]
		task, err := validateImportTask(&raw.importTask)
		if err != nil {
			return nil, err
		}
		deletedOn, err := parseImportTime("deleted_on", raw.DeletedOn)
		if err != nil {
			return nil, err
		}
		if _, dup := seenDeleted[task.ID]; dup {
			return nil, invalidParamError("id", task.ID,
				fmt.Sprintf("Duplicate deleted-task ID %q in the import document.", task.ID))
		}
		seenDeleted[task.ID] = struct{}{}
		doc.DeletedTasks = append(doc.DeletedTasks, db.DeletedTask{
			Task:      *task,
			DeletedOn: deletedOn,
		})
	}

	seenLogs := make(map[string]struct{}, len(parsed.Logs))
	for i := range parsed.Logs {
		entry, err := validateImportLog(&parsed.Logs[i])
		if err != nil {
			return nil, err
		}
		if _, dup := seenLogs[entry.ID]; dup {
			return nil, invalidParamError("id", entry.ID,
				fmt.Sprintf("Duplicate log ID %q in the import document.", entry.ID))
		}
		seenLogs[entry.ID] = struct{}{}
		doc.Logs = append(doc.Logs, *entry)
	}

	result, err := database.ImportExportDocument(doc, mode, policy)
	if err != nil {
		return nil, mapDBError(err)
	}

	return &ImportResultOutput{
		Status:       "ok",
		Operation:    "import",
		Mode:         string(result.Mode),
		Tasks:        result.Tasks,
		DeletedTasks: result.DeletedTasks,
		Logs:         result.Logs,
	}, nil
}

// readImportDocument reads at most the import size cap plus one byte from the
// file or the supplied reader, and rejects an oversized document.
func readImportDocument(input *ImportInput) ([]byte, error) {
	limit := int64(maxImportBytes)
	var reader io.Reader

	if input.Path == "-" {
		if input.Reader == nil {
			return nil, invalidParamError("path", "-", "Import path \"-\" requires a reader on standard input.")
		}
		reader = input.Reader
	} else {
		file, err := os.Open(input.Path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		reader = file
	}

	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, invalidParamError("size", len(data),
			fmt.Sprintf("The import document must be at most %d bytes.", limit))
	}
	return data, nil
}
