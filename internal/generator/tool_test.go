package generator

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/rwbaskette/taskflow/internal/db"
	"github.com/rwbaskette/taskflow/internal/version"
)

// generateToolWrapper is a helper that fails the test on a generation error
// and returns the generated plugin source.
func generateToolWrapper(t *testing.T, opts *ToolWrapperOptions) string {
	t.Helper()
	result, err := GenerateToolWrapper(opts)
	if err != nil {
		t.Fatalf("GenerateToolWrapper() unexpected error: %v", err)
	}
	return result
}

// wantToolNames is the 0.4.0 tool set (SPEC 12.1): the 0.3.0 set minus the five
// list variants, plus the merged list, update, touch, restore, stats, and
// doctor, with start repointed at the start command. The full tool name is the
// "taskflow" namespace plus ToolCommand.Name.
var wantToolNames = []string{
	"taskflow_add",
	"taskflow_update",
	"taskflow_start",
	"taskflow_touch",
	"taskflow_complete",
	"taskflow_block",
	"taskflow_unblock",
	"taskflow_delete",
	"taskflow_restore",
	"taskflow_list",
	"taskflow_reset_timedout",
	"taskflow_stats",
	"taskflow_doctor",
	"taskflow_log_add",
	"taskflow_log_search",
	"taskflow_log_tail",
}

// removedListTools are the five list registrations that the merged list tool
// replaces. No string form of them may remain in the generated plugin.
var removedListTools = []string{
	"list_all",
	"list_blocked",
	"list_done",
	"list_status_in_progress",
	"list_status_todo",
}

func TestGenerateToolWrapper(t *testing.T) {
	tests := []struct {
		name         string
		opts         *ToolWrapperOptions
		wantContains string
		wantErr      bool
	}{
		{
			name: "default options",
			opts: &ToolWrapperOptions{
				BinaryPath: "taskflow",
			},
			wantContains: "export default Plugin.define({",
			wantErr:      false,
		},
		{
			name: "custom binary path",
			opts: &ToolWrapperOptions{
				BinaryPath: "myapp",
			},
			wantContains: `const DEFAULT_BINARY = "myapp";`,
			wantErr:      false,
		},
		{
			name:         "nil options uses defaults",
			opts:         nil,
			wantContains: `const DEFAULT_BINARY = "taskflow";`,
			wantErr:      false,
		},
		{
			name: "empty binary path uses default",
			opts: &ToolWrapperOptions{
				BinaryPath: "",
			},
			wantContains: `const DEFAULT_BINARY = "taskflow";`,
			wantErr:      false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := GenerateToolWrapper(tt.opts)
			if (err != nil) != tt.wantErr {
				t.Errorf("GenerateToolWrapper() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !tt.wantErr && tt.wantContains != "" && !strings.Contains(result, tt.wantContains) {
				t.Errorf("GenerateToolWrapper() result does not contain %q", tt.wantContains)
			}
		})
	}
}

func TestGenerateToolWrapperPluginEntrypoints(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	// The output must be an OpenCode 2.0 plugin: a default-exported
	// Plugin.define whose setup registers tools through ctx.tool.transform.
	wantContains := []string{
		`import { Plugin } from "@opencode/plugin";`,
		`import { execFile } from "node:child_process";`,
		`export default Plugin.define({`,
		`id: "taskflow"`,
		`await ctx.tool.transform((editor) =>`,
		`editor.namespace({ name: NAMESPACE`,
		`const NAMESPACE = "taskflow";`,
	}
	for _, want := range wantContains {
		if !strings.Contains(result, want) {
			t.Errorf("GenerateToolWrapper() output missing: %s", want)
		}
	}

	// The V1 wrapper format must not come back in any form.
	mustNotContain := []string{
		"@opencode-ai/plugin",
		"tool({",
		"tool.schema.",
		"execFileSync",
	}
	for _, bad := range mustNotContain {
		if strings.Contains(result, bad) {
			t.Errorf("GenerateToolWrapper() output must not contain: %s", bad)
		}
	}
}

func TestGenerateToolWrapperToolBlockCounts(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())
	wantTools := len(getToolCommands())

	// Every registered tool emits exactly one of each structural element.
	patterns := []string{
		"editor.add({",
		`options: { namespace: NAMESPACE }`,
		"async execute(args, context)",
		"await checkVersion(binary);",
		"signal: context.signal",
		"cwd: await directoryFor(context.sessionID)",
		"input: {",
		"additionalProperties: false",
		`"type": "object"`,
		"JSON.stringify(payload)",
		"{ content: result }",
		"return { content: result };",
	}
	for _, pattern := range patterns {
		if count := strings.Count(result, pattern); count != wantTools {
			t.Errorf("GenerateToolWrapper() %q count = %d, want %d", pattern, count, wantTools)
		}
	}
}

func TestGenerateToolWrapperToolSet(t *testing.T) {
	commands := getToolCommands()
	if len(commands) != 16 {
		t.Fatalf("getToolCommands() returned %d tools, want 16", len(commands))
	}

	// The declared tool set, in the documented order.
	got := make([]string, len(commands))
	for i, cmd := range commands {
		got[i] = "taskflow_" + cmd.Name
	}
	if !reflect.DeepEqual(got, wantToolNames) {
		t.Fatalf("getToolCommands() names = %v, want %v", got, wantToolNames)
	}

	// The same names must appear in the rendered plugin, in the same order.
	result := generateToolWrapper(t, DefaultToolWrapperOptions())
	previous := -1
	for _, name := range wantToolNames {
		short := strings.TrimPrefix(name, "taskflow_")
		marker := `name: "` + short + `",`
		at := strings.Index(result, marker)
		if at < 0 {
			t.Fatalf("GenerateToolWrapper() output missing tool %q", name)
		}
		if at < previous {
			t.Errorf("GenerateToolWrapper() tool %q is out of order", name)
		}
		previous = at
	}
	if count := strings.Count(result, `name: "`); count != len(wantToolNames) {
		t.Errorf("GenerateToolWrapper() name field count = %d, want %d", count, len(wantToolNames))
	}

	// The five removed list variants must not survive in any form.
	for _, removed := range removedListTools {
		for _, bad := range []string{removed, "taskflow_" + removed} {
			if strings.Contains(result, bad) {
				t.Errorf("GenerateToolWrapper() output must not contain %q", bad)
			}
		}
		for _, cmd := range commands {
			if cmd.Name == removed {
				t.Errorf("getToolCommands() must not register %q", removed)
			}
		}
	}
	// "list" must not be one of the removed variants: it is the merged tool.
	if count := strings.Count(result, `name: "list",`); count != 1 {
		t.Errorf(`GenerateToolWrapper() name: "list" count = %d, want 1`, count)
	}
}

func TestGenerateToolWrapperRequiredArrays(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	// Ten tools carry a required array: add, update, start, touch, complete,
	// block, unblock, delete, restore, and log_add. list, reset_timedout,
	// stats, doctor, log_search, and log_tail carry none.
	if count := strings.Count(result, "required: ["); count != 10 {
		t.Errorf("GenerateToolWrapper() required array count = %d, want 10", count)
	}
	wantArrays := []struct {
		pattern string
		want    int
	}{
		{`required: ["id", "title", "description", "milestone"],`, 1}, // add
		{`required: ["id"],`, 5},               // update, complete, unblock, delete, restore
		{`required: ["id", "actor"],`, 2},      // start, touch
		{`required: ["id", "reason"],`, 1},     // block
		{`required: ["actor", "content"],`, 1}, // log_add
	}
	for _, want := range wantArrays {
		if count := strings.Count(result, want.pattern); count != want.want {
			t.Errorf("GenerateToolWrapper() %q count = %d, want %d", want.pattern, count, want.want)
		}
	}

	// Tools with no required argument must not carry a required line.
	for _, name := range []string{"list", "reset_timedout", "stats", "doctor"} {
		block := toolBlock(t, result, name)
		if strings.Contains(block, "required: [") {
			t.Errorf("%s block must not carry a required array", name)
		}
	}
}

func TestGenerateToolWrapperJSONSchemaTyping(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	// Property objects are plain JSON Schema, not zod.
	if !strings.Contains(result, `{ type: "string"`) {
		t.Error(`GenerateToolWrapper() output missing: { type: "string"`)
	}
	if !strings.Contains(result, `{ type: "number"`) {
		t.Error(`GenerateToolWrapper() output missing: { type: "number"`)
	}
	if !strings.Contains(result, `{ type: "array"`) {
		t.Error(`GenerateToolWrapper() output missing: { type: "array"`)
	}

	// sort_by carries the db.ValidSortKeys enum, sprint included, on the one
	// merged list tool.
	wantEnum := `enum: ["status", "milestone", "sprint", "created", "updated", "id", "title", "description", "actor"]`
	if count := strings.Count(result, wantEnum); count != 1 {
		t.Errorf("GenerateToolWrapper() sort_by enum count = %d, want 1", count)
	}

	// minimum 0: list offset, log_search offset, and expected_version on
	// update, start, and touch.
	if count := strings.Count(result, "minimum: 0"); count != 5 {
		t.Errorf("GenerateToolWrapper() minimum: 0 count = %d, want 5", count)
	}
	// minimum 1: list limit, start and touch lease_minutes, reset_timedout's
	// minutes, log_search's limit, and log_tail's limit.
	if count := strings.Count(result, "minimum: 1"); count != 6 {
		t.Errorf("GenerateToolWrapper() minimum: 1 count = %d, want 6", count)
	}

	// The category enum is advertised on all three log tools and mirrors
	// db.ValidCategories exactly.
	wantCategoryEnum := `enum: ["build", "test", "error", "decision", "note"]`
	if count := strings.Count(result, wantCategoryEnum); count != 3 {
		t.Errorf("GenerateToolWrapper() category enum count = %d, want 3", count)
	}
}

func TestGenerateToolWrapperSortKeys(t *testing.T) {
	want := []string{
		"status",
		"milestone",
		"sprint",
		"created",
		"updated",
		"id",
		"title",
		"description",
		"actor",
	}
	if !reflect.DeepEqual(validSortKeys, want) {
		t.Errorf("validSortKeys = %v, want %v", validSortKeys, want)
	}
}

func TestGenerateToolWrapperListTool(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())
	list := toolRegistration(t, result, "list")

	// The merged list tool replaces the five list variants, with the exact
	// documented description.
	wantDescription := `description: "List tasks with optional filters. status is an array; omit it for all statuses, and use \"all\" only alone. limit defaults to 20 and is capped at 100.",`
	if !strings.Contains(list, wantDescription) {
		t.Errorf("list description missing %q", wantDescription)
	}

	// status is a JSON array of string enums (ToolArg.ArrayOf), the only
	// array argument the template supports.
	wantStatus := `status: { type: "array", items: { type: "string", enum: ["todo", "in_progress", "done", "blocked", "all"] },`
	if !strings.Contains(list, wantStatus) {
		t.Errorf("list status schema missing %q", wantStatus)
	}
	for _, value := range []string{"todo", "in_progress", "done", "blocked", "all"} {
		if !strings.Contains(list, strconv.Quote(value)) {
			t.Errorf("list status enum missing %q", value)
		}
	}

	// Every list argument is optional, and each one reaches the payload.
	wantArgs := []string{"status", "milestone", "sprint", "actor", "block_reason", "query", "sort_by", "limit", "offset"}
	if count := strings.Count(list, "            "); count == 0 {
		t.Error("list block has no properties")
	}
	for _, arg := range wantArgs {
		if !strings.Contains(list, "            "+arg+": ") {
			t.Errorf("list block missing property %q", arg)
		}
		if !strings.Contains(list, "            "+arg+": args."+arg+",") {
			t.Errorf("list block missing payload field %q", arg)
		}
	}

	// deleted is not a tool argument: the template supports only string,
	// number, enum, and array arguments.
	if strings.Contains(list, "deleted") {
		t.Error("list must not advertise a deleted argument")
	}
}

func TestGenerateToolWrapperUpdateTool(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())
	update := toolRegistration(t, result, "update")

	if !strings.Contains(update, `required: ["id"],`) {
		t.Error(`update block missing exact required list: required: ["id"],`)
	}
	// The status argument advertises only the four canonical statuses.
	wantStatusEnum := `status: { type: "string", enum: ["todo", "in_progress", "done", "blocked"],`
	if !strings.Contains(update, wantStatusEnum) {
		t.Errorf("update status enum missing %q", wantStatusEnum)
	}
	// expected_version is an optional number.
	if !strings.Contains(update, `expected_version: { type: "number", minimum: 0,`) {
		t.Error("update block missing the optional expected_version number argument")
	}
	// The description states the at-least-one-field rule and the error code.
	for _, phrase := range []string{
		"At least one of title, description, status, milestone, sprint, actor, or expected_version",
		"MISSING_ARGUMENT",
		"id-only call fails",
	} {
		if !strings.Contains(update, phrase) {
			t.Errorf("update description missing %q", phrase)
		}
	}
	// update maps to the update command, not to start.
	if !strings.Contains(update, `["update", JSON.stringify(payload)]`) {
		t.Error("update block must call the update command")
	}
}

func TestGenerateToolWrapperNewTaskTools(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	tests := []struct {
		name        string
		description string
		required    string
		cliPath     string
		args        []string
	}{
		{
			name:        "start",
			description: "Claim a todo task atomically and set a lease. Requires actor; fails if another agent already started the task.",
			required:    `required: ["id", "actor"],`,
			cliPath:     `["start", JSON.stringify(payload)]`,
			args:        []string{"id", "actor", "lease_minutes", "expected_version"},
		},
		{
			name:        "touch",
			description: "Extend the lease on an in-progress task. Only the current owner can touch it.",
			required:    `required: ["id", "actor"],`,
			cliPath:     `["touch", JSON.stringify(payload)]`,
			args:        []string{"id", "actor", "lease_minutes", "expected_version"},
		},
		{
			name:        "restore",
			description: "Restore a soft-deleted task. Fails if the ID is already in use.",
			required:    `required: ["id"],`,
			cliPath:     `["restore", JSON.stringify(payload)]`,
			args:        []string{"id"},
		},
		{
			name:        "stats",
			description: "Show task, log, database, and usage counts. Read-only.",
			required:    "",
			cliPath:     `["stats", JSON.stringify(payload)]`,
			args:        nil,
		},
		{
			name:        "doctor",
			description: "Check anchor, database integrity, schema version, and index health. Read-only.",
			required:    "",
			cliPath:     `["doctor", JSON.stringify(payload)]`,
			args:        nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			block := toolRegistration(t, result, tt.name)
			if !strings.Contains(block, `description: `+strconv.Quote(tt.description)+`,`) {
				t.Errorf("%s description missing %q", tt.name, tt.description)
			}
			if tt.required == "" {
				if strings.Contains(block, "required: [") {
					t.Errorf("%s block must not carry a required array", tt.name)
				}
			} else if !strings.Contains(block, tt.required) {
				t.Errorf("%s block missing %q", tt.name, tt.required)
			}
			if !strings.Contains(block, tt.cliPath) {
				t.Errorf("%s block missing CLI path %q", tt.name, tt.cliPath)
			}
			for _, arg := range tt.args {
				if !strings.Contains(block, "            "+arg+": args."+arg+",") {
					t.Errorf("%s block missing payload field %q", tt.name, arg)
				}
			}
			if len(tt.args) == 0 {
				// Empty properties, no required line, additionalProperties
				// stays.
				if !strings.Contains(block, "properties: {\n          },") {
					t.Errorf("%s block must have empty properties", tt.name)
				}
			}
		})
	}

	// start maps to the start command, never to update with a fixed status.
	start := toolRegistration(t, result, "start")
	if strings.Contains(start, `["update", JSON.stringify(payload)]`) {
		t.Error("start must not map to the update command")
	}
}

func TestGenerateToolWrapperEnvBlock(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	want := `env: { ...process.env, TASKFLOW_CLIENT: "plugin", TASKFLOW_FORMAT: "json" },`
	if count := strings.Count(result, want); count != 1 {
		t.Errorf("GenerateToolWrapper() env block count = %d, want 1", count)
	}
	// The block belongs to the execFile options, next to the spawn settings.
	options := "      cwd: options.cwd,\n      signal: options.signal,\n      " + want + "\n    }, (err, stdout, stderr) => {"
	if !strings.Contains(result, options) {
		t.Error("the env block must sit in the execFile options of runBinary")
	}
}

func TestGenerateToolWrapperVersionEmbed(t *testing.T) {
	t.Run("embedded version", func(t *testing.T) {
		result := generateToolWrapper(t, &ToolWrapperOptions{BinaryPath: "taskflow", Version: "0.1.0"})
		if !strings.Contains(result, `const TASKFLOW_PLUGIN_VERSION = "0.1.0";`) {
			t.Error(`GenerateToolWrapper() output missing: const TASKFLOW_PLUGIN_VERSION = "0.1.0";`)
		}
	})

	t.Run("nil options default to 0.0.0", func(t *testing.T) {
		result := generateToolWrapper(t, nil)
		if !strings.Contains(result, `const TASKFLOW_PLUGIN_VERSION = "0.0.0";`) {
			t.Error(`GenerateToolWrapper() output missing: const TASKFLOW_PLUGIN_VERSION = "0.0.0";`)
		}
	})

	t.Run("empty version defaults to 0.0.0", func(t *testing.T) {
		result := generateToolWrapper(t, &ToolWrapperOptions{BinaryPath: "taskflow"})
		if !strings.Contains(result, `const TASKFLOW_PLUGIN_VERSION = "0.0.0";`) {
			t.Error(`GenerateToolWrapper() output missing: const TASKFLOW_PLUGIN_VERSION = "0.0.0";`)
		}
	})

	t.Run("helper block", func(t *testing.T) {
		result := generateToolWrapper(t, DefaultToolWrapperOptions())
		for _, want := range []string{
			"function parseSemver(",
			"function compatible(",
			"async function checkVersion(",
			// Semver rule lines, pinned verbatim: 0.0.0 disables the rule;
			// majors must match; a 0-major also pins the minor.
			"const runtimeVersions = new Map();",
			"if (runtimeVersions.has(bin)) return;",
			"if (want.major === 0 && want.minor === 0 && want.patch === 0) return true;",
			"if (want.major !== got.major) return false;",
			"if (want.major === 0 && want.minor !== got.minor) return false;",
			// Cache only on success, keyed by binary path.
			"runtimeVersions.set(bin, got);",
		} {
			if !strings.Contains(result, want) {
				t.Errorf("GenerateToolWrapper() output missing: %s", want)
			}
		}
	})

	t.Run("version errors name the regeneration command", func(t *testing.T) {
		result := generateToolWrapper(t, DefaultToolWrapperOptions())
		// All three version-gate errors (missing binary, unparseable output,
		// incompatible version) end with the regeneration instruction.
		want := "regenerate the plugin: taskflow tool-wrapper --output .opencode/plugins/taskflow.ts"
		if count := strings.Count(result, want); count != 3 {
			t.Errorf("GenerateToolWrapper() regeneration instruction count = %d, want 3", count)
		}
	})
}

func TestGenerateToolWrapperPluginOptions(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	// The plugin reads the taskflow binary from plugin options, falling back
	// to the embedded default.
	wantContains := []string{
		"ctx.options ? ctx.options.binaryPath : undefined",
		"optionBinary.trim() : DEFAULT_BINARY",
	}
	for _, want := range wantContains {
		if !strings.Contains(result, want) {
			t.Errorf("GenerateToolWrapper() output missing: %s", want)
		}
	}
}

func TestGenerateToolWrapperDirectoryResolution(t *testing.T) {
	opts := DefaultToolWrapperOptions()
	result := generateToolWrapper(t, opts)

	// The spawn cwd is resolved per session from the session's worktree-aware
	// working directory, falling back to the plugin load location.
	wantContains := []string{
		"function makeDirectoryResolver(ctx, fallback)",
		"ctx.session.get({ sessionID })",
		"session.location.directory",
		"const pluginDirectory",
	}
	for _, want := range wantContains {
		if !strings.Contains(result, want) {
			t.Errorf("GenerateToolWrapper() output missing: %s", want)
		}
	}

	// The V1 directory plumbing must be gone.
	mustNotContain := []string{
		"cwd: context.directory",
		"context.worktree",
		"import path",
		"path.dirname",
	}
	for _, bad := range mustNotContain {
		if strings.Contains(result, bad) {
			t.Errorf("GenerateToolWrapper() output must not contain: %s", bad)
		}
	}
}

func TestGenerateToolWrapperCustomBinaryVersionCheck(t *testing.T) {
	result := generateToolWrapper(t, &ToolWrapperOptions{BinaryPath: "mybin", Version: "0.1.0"})

	if !strings.Contains(result, `const DEFAULT_BINARY = "mybin";`) {
		t.Error(`GenerateToolWrapper() should embed the custom binary: const DEFAULT_BINARY = "mybin";`)
	}

	// The default stays "taskflow".
	defaultResult := generateToolWrapper(t, DefaultToolWrapperOptions())
	if !strings.Contains(defaultResult, `const DEFAULT_BINARY = "taskflow";`) {
		t.Error(`GenerateToolWrapper() should default to: const DEFAULT_BINARY = "taskflow";`)
	}
}

func TestGenerateToolWrapperSubcommands(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	// One merged list tool maps to the "list" subcommand; every other tool
	// maps to its own CLI subcommand.
	if count := strings.Count(result, `["list", JSON.stringify(payload)]`); count != 1 {
		t.Errorf(`GenerateToolWrapper() ["list", ...] count = %d, want 1`, count)
	}
	singles := []string{
		`["add", JSON.stringify(payload)]`,
		`["update", JSON.stringify(payload)]`,
		`["start", JSON.stringify(payload)]`,
		`["touch", JSON.stringify(payload)]`,
		`["complete", JSON.stringify(payload)]`,
		`["block", JSON.stringify(payload)]`,
		`["unblock", JSON.stringify(payload)]`,
		`["delete", JSON.stringify(payload)]`,
		`["restore", JSON.stringify(payload)]`,
		`["reset-timedout", JSON.stringify(payload)]`,
		`["stats", JSON.stringify(payload)]`,
		`["doctor", JSON.stringify(payload)]`,
	}
	for _, want := range singles {
		if count := strings.Count(result, want); count != 1 {
			t.Errorf("GenerateToolWrapper() %q count = %d, want 1", want, count)
		}
	}

	// The log tools use two-token CLI paths; the legacy single-token "log"
	// path must never appear.
	logPaths := []string{
		`["log", "add", JSON.stringify(payload)]`,
		`["log", "search", JSON.stringify(payload)]`,
		`["log", "tail", JSON.stringify(payload)]`,
	}
	for _, want := range logPaths {
		if count := strings.Count(result, want); count != 1 {
			t.Errorf("GenerateToolWrapper() %q count = %d, want 1", want, count)
		}
	}
	if count := strings.Count(result, `["log", JSON.stringify(payload)]`); count != 0 {
		t.Errorf(`GenerateToolWrapper() ["log", ...] count = %d, want 0`, count)
	}
}

func TestGenerateToolWrapperNoFixedStatuses(t *testing.T) {
	// The filtered list_* tools are gone, and start now uses the start
	// command, so no tool needs FixedStatus any more.
	for _, cmd := range getToolCommands() {
		if cmd.FixedStatus != "" {
			t.Errorf("tool %q must not set FixedStatus, got %q", cmd.Name, cmd.FixedStatus)
		}
	}

	result := generateToolWrapper(t, DefaultToolWrapperOptions())
	if count := strings.Count(result, `status: "`); count != 0 {
		t.Errorf("GenerateToolWrapper() fixed status payload count = %d, want 0", count)
	}
}

func TestGenerateToolWrapperToolNames(t *testing.T) {
	// Names keep their underscores (reset_timedout, block_reason), and every
	// documented tool appears exactly once as a name field.
	result := generateToolWrapper(t, DefaultToolWrapperOptions())
	for _, name := range wantToolNames {
		pattern := `name: "` + strings.TrimPrefix(name, "taskflow_") + `"`
		if count := strings.Count(result, pattern); count != 1 {
			t.Errorf("GenerateToolWrapper() %q count = %d, want 1", pattern, count)
		}
	}
}

func TestGenerateToolWrapperContainsDescription(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	descriptions := []string{
		"Add a task to the project",
		"Update a task. At least one of title, description, status, milestone, sprint, actor, or expected_version",
		"Claim a todo task atomically and set a lease",
		"Extend the lease on an in-progress task",
		"Mark a task as done",
		"Block a task with a reason",
		"Unblock a task, moving it from blocked back to todo",
		"Soft delete a task",
		"Restore a soft-deleted task. Fails if the ID is already in use",
		"List tasks with optional filters",
		"Reset timed out tasks to todo status",
		"Show task, log, database, and usage counts. Read-only",
		"Check anchor, database integrity, schema version, and index health. Read-only",
		"Append one process fact",
		"Search the append-only project log",
		"Read the newest full entries",
	}

	for _, desc := range descriptions {
		if !strings.Contains(result, desc) {
			t.Errorf("GenerateToolWrapper() output missing description: %s", desc)
		}
	}
}

// toolBlock returns the generated source for one tool registration, from its
// name line through the end of its editor.add call. It fails the test when the
// name is missing.
func toolBlock(t *testing.T, source, name string) string {
	t.Helper()
	marker := `name: "` + name + `",`
	start := strings.Index(source, marker)
	if start < 0 {
		t.Fatalf("tool %q not found in generated output", name)
	}
	rest := source[start:]
	end := strings.Index(rest, "\n      });")
	if end < 0 {
		t.Fatalf("tool %q block has no closing editor.add call", name)
	}
	return rest[:end]
}

// toolRegistration returns the complete generated editor.add call for one
// tool, from the "editor.add({" line through the closing "});" line. Its
// length is the tool's context cost in bytes.
func toolRegistration(t *testing.T, source, name string) string {
	t.Helper()
	marker := `name: "` + name + `",`
	nameAt := strings.Index(source, marker)
	if nameAt < 0 {
		t.Fatalf("tool %q not found in generated output", name)
	}
	start := strings.LastIndex(source[:nameAt], "      editor.add({")
	if start < 0 {
		t.Fatalf("tool %q has no opening editor.add call", name)
	}
	rest := source[start:]
	const closing = "\n      });"
	end := strings.Index(rest, closing)
	if end < 0 {
		t.Fatalf("tool %q block has no closing editor.add call", name)
	}
	return rest[:end+len(closing)]
}

func TestGenerateToolWrapperLogTools(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	paths := []string{
		`["log", "add", JSON.stringify(payload)]`,
		`["log", "search", JSON.stringify(payload)]`,
		`["log", "tail", JSON.stringify(payload)]`,
	}
	for _, want := range paths {
		if count := strings.Count(result, want); count != 1 {
			t.Errorf("GenerateToolWrapper() %q count = %d, want 1", want, count)
		}
	}

	add := toolBlock(t, result, "log_add")
	search := toolBlock(t, result, "log_search")
	tail := toolBlock(t, result, "log_tail")

	// log_add is the only log tool with required arguments.
	if !strings.Contains(add, `required: ["actor", "content"],`) {
		t.Errorf("log_add block missing exact required list %q", `required: ["actor", "content"],`)
	}
	if count := strings.Count(add, "required: ["); count != 1 {
		t.Errorf("log_add required array count = %d, want 1", count)
	}
	for _, block := range []struct {
		name string
		body string
	}{{"log_search", search}, {"log_tail", tail}} {
		if strings.Contains(block.body, "required: [") {
			t.Errorf("%s block must not carry a required array", block.name)
		}
	}

	// The category enum on every log tool must mirror db.ValidCategories.
	quoted := make([]string, len(db.ValidCategories))
	for i, category := range db.ValidCategories {
		quoted[i] = strconv.Quote(category)
	}
	wantCategoryEnum := "enum: [" + strings.Join(quoted, ", ") + "]"
	if count := strings.Count(result, wantCategoryEnum); count != 3 {
		t.Errorf("category enum %q count = %d, want 3", wantCategoryEnum, count)
	}
	for _, block := range []struct {
		name string
		body string
	}{{"log_add", add}, {"log_search", search}, {"log_tail", tail}} {
		if !strings.Contains(block.body, wantCategoryEnum) {
			t.Errorf("%s block missing category enum %q", block.name, wantCategoryEnum)
		}
	}

	// The category description differs per tool: add defaults to note, while
	// search and tail treat an omitted category as no filter.
	const filterCategoryDesc = `description: "Filter by category: build, test, error, decision, or note. Omit for any category."`
	const defaultCategoryDesc = `description: "Category: build, test, error, decision, or note. Defaults to note."`
	for _, block := range []struct {
		name string
		body string
	}{{"log_search", search}, {"log_tail", tail}} {
		if count := strings.Count(block.body, filterCategoryDesc); count != 1 {
			t.Errorf("%s category description %q count = %d, want 1", block.name, filterCategoryDesc, count)
		}
		if strings.Contains(block.body, defaultCategoryDesc) {
			t.Errorf("%s category description must not default to note", block.name)
		}
	}
	if count := strings.Count(add, defaultCategoryDesc); count != 1 {
		t.Errorf("log_add category description %q count = %d, want 1", defaultCategoryDesc, count)
	}
	if strings.Contains(add, filterCategoryDesc) {
		t.Error("log_add category description must keep the note default, not the no-filter text")
	}

	// Pagination schemas carry the documented minimum values.
	wantProps := []string{
		`limit: { type: "number", minimum: 1, description: "Maximum entries to return (default 20, max 100)" },`,
		`offset: { type: "number", minimum: 0, description: "Entries to skip (default 0)" },`,
		`limit: { type: "number", minimum: 1, description: "Maximum entries to return (default 10, max 100)" },`,
	}
	for _, want := range wantProps {
		if count := strings.Count(result, want); count != 1 {
			t.Errorf("GenerateToolWrapper() %q count = %d, want 1", want, count)
		}
	}

	// Every log description states the append-only and no-diffs rules.
	for _, block := range []struct {
		name string
		body string
	}{{"log_add", add}, {"log_search", search}, {"log_tail", tail}} {
		for _, phrase := range []string{"append-only", "Do not log diffs or file contents"} {
			if !strings.Contains(block.body, phrase) {
				t.Errorf("%s description missing %q", block.name, phrase)
			}
		}
	}

	// Tool-specific result contracts.
	if !strings.Contains(add, "Returns the generated id and created timestamp") {
		t.Error("log_add description missing the id/created result contract")
	}
	if !strings.Contains(search, "Results are excerpts, capped at 100") {
		t.Error("log_search description missing the excerpt/cap contract")
	}
	if !strings.Contains(tail, "capped at 100 and newest first") {
		t.Error("log_tail description missing the newest-first contract")
	}
}

func TestGenerateToolWrapperEmbeddedVersionMatchesPackageVersion(t *testing.T) {
	// This test pins the release: the plugin template and VERSION must move
	// together (SPEC 12.3).
	if version.Version != "0.3.0" {
		t.Fatalf("version.Version = %q, want 0.3.0", version.Version)
	}

	result := generateToolWrapper(t, &ToolWrapperOptions{BinaryPath: "taskflow", Version: version.Version})
	want := `const TASKFLOW_PLUGIN_VERSION = "` + version.Version + `";`
	if !strings.Contains(result, want) {
		t.Errorf("GenerateToolWrapper() output missing: %s", want)
	}
}

func TestGenerateToolWrapperByteBudget(t *testing.T) {
	// The 0.3.0 plugin was 22,746 bytes with 15 tools; the 16-tool 0.3.0-era
	// set must not be larger (SPEC 12.2). The merged list registration must
	// stay within 2,000 bytes.
	const (
		wantMaxPluginBytes = 22746
		wantMaxListBytes   = 2000
	)

	result := generateToolWrapper(t, &ToolWrapperOptions{BinaryPath: "taskflow", Version: version.Version})
	list := toolRegistration(t, result, "list")
	t.Logf("rendered plugin = %d bytes; merged taskflow_list registration = %d bytes; tools = %d",
		len(result), len(list), len(getToolCommands()))

	if len(list) > wantMaxListBytes {
		t.Errorf("merged taskflow_list registration = %d bytes, want <= %d", len(list), wantMaxListBytes)
	}
	if len(result) > wantMaxPluginBytes {
		t.Errorf("rendered plugin = %d bytes, want <= %d", len(result), wantMaxPluginBytes)
	}
}

func TestGenerateToolWrapperDoesNotAdvertiseAllOrListIDKnobs(t *testing.T) {
	// list accepts an "all" status value inside the status array, but no
	// boolean "all" argument and no per-task "id" filter: the individual task
	// tools cover those cases.
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	if strings.Contains(result, "Show all tasks including completed") {
		t.Error(`GenerateToolWrapper() output must not advertise a separate "all" list parameter`)
	}
	if strings.Contains(result, "args.all") {
		t.Error("GenerateToolWrapper() output must not reference args.all in a payload")
	}
	if strings.Contains(result, `all: { type: "boolean"`) {
		t.Error(`GenerateToolWrapper() output must not define an "all" argument`)
	}
	if strings.Contains(result, "specific task") {
		t.Error("GenerateToolWrapper() output must not advertise a get-task-by-id list knob")
	}
	if !strings.Contains(result, `enum: ["todo", "in_progress", "done", "blocked", "all"]`) {
		t.Error(`GenerateToolWrapper() output must advertise "all" only inside the status array enum`)
	}

	// id: args.id belongs to add, update, start, touch, complete, block,
	// unblock, delete, and restore - never to a list payload.
	if count := strings.Count(result, "id: args.id"); count != 9 {
		t.Errorf("GenerateToolWrapper() id: args.id count = %d, want 9", count)
	}
	// The sort knob is advertised once, on the merged list tool.
	if count := strings.Count(result, "sort_by: args.sort_by"); count != 1 {
		t.Errorf("GenerateToolWrapper() sort_by: args.sort_by count = %d, want 1", count)
	}
	if strings.Contains(toolRegistration(t, result, "list"), "id: args.id") {
		t.Error("list payload must not carry an id field")
	}
}

func TestGenerateToolWrapperCancellationAndErrorHelpers(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	wantContains := []string{
		"was canceled",
		`taskflow ${args[0]} failed:`,
		"maxBuffer: 16 * 1024 * 1024",
		"windowsHide: true",
		// The abort/kill detection in runBinary.
		"options.signal?.aborted",
		`err.name === "AbortError"`,
	}
	for _, want := range wantContains {
		if !strings.Contains(result, want) {
			t.Errorf("GenerateToolWrapper() output missing: %s", want)
		}
	}
}

func TestDefaultToolWrapperOptions(t *testing.T) {
	opts := DefaultToolWrapperOptions()

	if opts.BinaryPath != "taskflow" {
		t.Errorf("DefaultToolWrapperOptions() BinaryPath = %v, want taskflow", opts.BinaryPath)
	}
	if opts.Version != "0.0.0" {
		t.Errorf("DefaultToolWrapperOptions() Version = %v, want 0.0.0", opts.Version)
	}
}

func TestGenerateToolWrapperNoErrorsOnValidInput(t *testing.T) {
	testCases := []struct {
		name string
		opts *ToolWrapperOptions
	}{
		{"default options", DefaultToolWrapperOptions()},
		{"custom binary", &ToolWrapperOptions{BinaryPath: "mybin"}},
		{"nil options", nil},
		{"empty binary", &ToolWrapperOptions{BinaryPath: ""}},
		{"empty version", &ToolWrapperOptions{BinaryPath: "taskflow", Version: ""}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := GenerateToolWrapper(tc.opts)
			if err != nil {
				t.Errorf("GenerateToolWrapper() unexpected error on valid input: %v", err)
			}
		})
	}
}

func TestGenerateToolWrapperReturnsNonEmpty(t *testing.T) {
	result := generateToolWrapper(t, DefaultToolWrapperOptions())

	if len(result) == 0 {
		t.Error("GenerateToolWrapper() should return non-empty string")
	}
}
