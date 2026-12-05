package generator

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"text/template"

	"github.com/rwbaskette/taskflow/internal/db"
)

// ToolWrapperOptions contains options for tool wrapper generation
type ToolWrapperOptions struct {
	BinaryPath string
	// Version is the taskflow version the plugin was generated with.
	// Empty means unknown ("0.0.0"), which disables the plugin's
	// version-compatibility check (the binary is still probed).
	Version string
}

func DefaultToolWrapperOptions() *ToolWrapperOptions {
	return &ToolWrapperOptions{
		BinaryPath: "taskflow",
		Version:    "0.0.0",
	}
}

// ToolArg represents a tool argument definition
type ToolArg struct {
	Name        string
	Type        string
	Description string
	// Required marks the argument as mandatory. Required arguments are
	// collected into the generated JSON Schema "required" array; the
	// description text no longer carries a "(required)" marker.
	Required bool
	// Enum, when non-empty, restricts the argument to exactly these string
	// values and is rendered as a JSON Schema "enum".
	Enum []string
	// Minimum holds the literal JSON Schema minimum number text (for example
	// "0" or "1") for number arguments; empty means no minimum is emitted.
	Minimum string
	// ArrayOf, when non-empty, renders a JSON Schema array whose items are
	// string enums with these values.
	ArrayOf []string
}

// ToolCommand represents a taskflow command definition
type ToolCommand struct {
	Name        string
	Description string
	Args        []ToolArg
	// CLISubcommand is the subcommand passed to the binary (e.g. "list", "update").
	// Defaults to Name if empty.
	CLISubcommand string
	// CLIPath, when non-empty, is the full CLI argument path passed before the
	// JSON payload (e.g. []string{"log", "add"} -> ["log", "add", JSON.stringify(payload)]).
	// When empty, CLISubcommand (or Name) is used as the single argument.
	CLIPath []string
	// FixedStatus, when non-empty, is serialised as a literal "status" field in
	// the JSON payload sent to the binary.
	FixedStatus string
}

// validSortKeys are the sort keys advertised by the list tools' sort_by
// argument. It must match db.ValidSortKeys (internal/db/operations.go); the
// list is duplicated here rather than importing the db package for it.
var validSortKeys = []string{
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

// validLogCategories is the category enum advertised by the log tools. It is
// the same slice the CLI and database layers validate against (SPEC 6.2).
var validLogCategories = db.ValidCategories

// validStatuses is the canonical status enum advertised by taskflow_update's
// status argument. The CLI normalizes aliases before validation, so the
// schema lists only the canonical values.
var validStatuses = []string{
	"todo",
	"in_progress",
	"done",
	"blocked",
}

// listStatuses is the status enum advertised by taskflow_list's status array.
// "all" is accepted by list only, and only when it appears alone.
var listStatuses = []string{
	"todo",
	"in_progress",
	"done",
	"blocked",
	"all",
}

// listArgs holds the argument set for the single merged taskflow_list tool. It
// is read-only: consumers (the wrapper template and tests) never append to or
// mutate it, so sharing one slice is safe.
var listArgs = []ToolArg{
	{Name: "status", Type: "array", ArrayOf: listStatuses, Description: "Status filter"},
	{Name: "milestone", Type: "string", Description: "Milestone filter"},
	{Name: "sprint", Type: "string", Description: "Sprint filter"},
	{Name: "actor", Type: "string", Description: "Actor filter"},
	{Name: "block_reason", Type: "string", Description: "Block reason substring"},
	{Name: "query", Type: "string", Description: "Search terms"},
	{Name: "sort_by", Type: "string", Description: "Sort key", Enum: validSortKeys},
	{Name: "limit", Type: "number", Description: "Max tasks (max 100)", Minimum: "1"},
	{Name: "offset", Type: "number", Description: "Tasks to skip", Minimum: "0"},
}

func getToolCommands() []ToolCommand {
	return []ToolCommand{
		{
			// milestone is Required here even though the CLI itself accepts an
			// empty milestone: the tool asks for an explicit milestone (V1
			// wrapper parity).
			Name:        "add",
			Description: "Add a task to the project.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
				{Name: "title", Type: "string", Description: "Task title", Required: true},
				{Name: "description", Type: "string", Description: "Task description", Required: true},
				{Name: "milestone", Type: "string", Description: "Milestone for the task", Required: true},
				{Name: "sprint", Type: "string", Description: "Sprint"},
				{Name: "actor", Type: "string", Description: "Assigned actor"},
			},
		},
		{
			Name: "update",
			Description: "Update a task. At least one of title, description, status, milestone, sprint, actor, or expected_version " +
				"is required; an id-only call fails with MISSING_ARGUMENT.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
				{Name: "title", Type: "string", Description: "Title"},
				{Name: "description", Type: "string", Description: "Description"},
				{Name: "status", Type: "string", Description: "Status", Enum: validStatuses},
				{Name: "milestone", Type: "string", Description: "Milestone"},
				{Name: "sprint", Type: "string", Description: "Sprint"},
				{Name: "actor", Type: "string", Description: "Actor"},
				{Name: "expected_version", Type: "number", Description: "Expected version", Minimum: "0"},
			},
		},
		{
			Name:        "start",
			Description: "Claim a todo task atomically and set a lease. Requires actor; fails if another agent already started the task.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
				{Name: "actor", Type: "string", Description: "Actor", Required: true},
				{Name: "lease_minutes", Type: "number", Description: "Lease minutes (1-1440, default 30)", Minimum: "1"},
				{Name: "expected_version", Type: "number", Description: "Expected version", Minimum: "0"},
			},
		},
		{
			Name:        "touch",
			Description: "Extend the lease on an in-progress task. Only the current owner can touch it.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
				{Name: "actor", Type: "string", Description: "Actor", Required: true},
				{Name: "lease_minutes", Type: "number", Description: "Lease minutes (1-1440, default 30)", Minimum: "1"},
				{Name: "expected_version", Type: "number", Description: "Expected version", Minimum: "0"},
			},
		},
		{
			Name:        "complete",
			Description: "Mark a task as done.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
			},
		},
		{
			Name:        "block",
			Description: "Block a task with a reason.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
				{Name: "reason", Type: "string", Description: "Block reason", Required: true},
			},
		},
		{
			Name:          "unblock",
			CLISubcommand: "unblock",
			Description:   "Unblock a task, moving it from blocked back to todo.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
				{Name: "description", Type: "string", Description: "New description"},
			},
		},
		{
			Name:        "delete",
			Description: "Soft delete a task.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
			},
		},
		{
			Name:        "restore",
			Description: "Restore a soft-deleted task. Fails if the ID is already in use.",
			Args: []ToolArg{
				{Name: "id", Type: "string", Description: "Task ID", Required: true},
			},
		},
		{
			Name:        "list",
			Description: `List tasks with optional filters. status is an array; omit it for all statuses, and use "all" only alone. limit defaults to 20 and is capped at 100.`,
			Args:        listArgs,
		},
		{
			Name:          "reset_timedout",
			CLISubcommand: "reset-timedout",
			Description:   "Reset timed out tasks to todo status.",
			Args: []ToolArg{
				{Name: "minutes", Type: "number", Description: "Timeout in minutes (default 30)", Minimum: "1"},
			},
		},
		{
			Name:        "stats",
			Description: "Show task, log, database, and usage counts. Read-only.",
			Args:        []ToolArg{},
		},
		{
			Name:        "doctor",
			Description: "Check anchor, database integrity, schema version, and index health. Read-only.",
			Args:        []ToolArg{},
		},
		{
			Name:    "log_add",
			CLIPath: []string{"log", "add"},
			Description: "Append one process fact (build, test, error, decision, note) to the append-only project log. " +
				"Do not log diffs or file contents; git stores those. Returns the generated id and created timestamp.",
			Args: []ToolArg{
				{Name: "actor", Type: "string", Description: "Actor identity, such as agent:tester or a model name", Required: true},
				{Name: "content", Type: "string", Description: "Process fact to append; never include diffs or file contents", Required: true},
				{Name: "category", Type: "string", Description: "Category: build, test, error, decision, or note. Defaults to note.", Enum: validLogCategories},
				{Name: "task_id", Type: "string", Description: "Related task ID"},
			},
		},
		{
			Name:    "log_search",
			CLIPath: []string{"log", "search"},
			Description: "Search the append-only project log. Results are excerpts, capped at 100, and query terms are combined with AND. " +
				"Do not log diffs or file contents; git stores those.",
			Args: []ToolArg{
				{Name: "query", Type: "string", Description: "Plain search terms; combined with AND"},
				{Name: "category", Type: "string", Description: "Filter by category: build, test, error, decision, or note. Omit for any category.", Enum: validLogCategories},
				{Name: "task_id", Type: "string", Description: "Related task ID"},
				{Name: "actor", Type: "string", Description: "Filter by actor"},
				{Name: "since", Type: "string", Description: "Inclusive RFC3339 lower bound"},
				{Name: "until", Type: "string", Description: "Inclusive RFC3339 upper bound"},
				{Name: "limit", Type: "number", Description: "Maximum entries to return (default 20, max 100)", Minimum: "1"},
				{Name: "offset", Type: "number", Description: "Entries to skip (default 0)", Minimum: "0"},
			},
		},
		{
			Name:    "log_tail",
			CLIPath: []string{"log", "tail"},
			Description: "Read the newest full entries from the append-only project log, capped at 100 and newest first. " +
				"Do not log diffs or file contents; git stores those.",
			Args: []ToolArg{
				{Name: "limit", Type: "number", Description: "Maximum entries to return (default 10, max 100)", Minimum: "1"},
				{Name: "category", Type: "string", Description: "Filter by category: build, test, error, decision, or note. Omit for any category.", Enum: validLogCategories},
				{Name: "task_id", Type: "string", Description: "Related task ID"},
				{Name: "actor", Type: "string", Description: "Filter by actor"},
				{Name: "since", Type: "string", Description: "Inclusive RFC3339 lower bound"},
				{Name: "until", Type: "string", Description: "Inclusive RFC3339 upper bound"},
			},
		},
	}
}

// toolWrapperTmpl is the text/template used to render the OpenCode 2.0
// plugin. Template data is toolWrapperTmplData.
var toolWrapperTmpl = template.Must(template.New("tool-wrapper").Funcs(template.FuncMap{
	// jsonProp returns the JSON Schema property object text for a ToolArg: a
	// string or number schema, a string schema with an enum when the argument
	// carries one, or an array-of-string-enum schema when ArrayOf is set.
	"jsonProp": func(arg ToolArg) string {
		desc := fmt.Sprintf("description: %q", arg.Description)
		switch {
		case len(arg.ArrayOf) > 0:
			quoted := make([]string, len(arg.ArrayOf))
			for i, value := range arg.ArrayOf {
				quoted[i] = strconv.Quote(value)
			}
			return fmt.Sprintf(`{ type: "array", items: { type: "string", enum: [%s] }, %s }`, strings.Join(quoted, ", "), desc)
		case len(arg.Enum) > 0:
			quoted := make([]string, len(arg.Enum))
			for i, value := range arg.Enum {
				quoted[i] = strconv.Quote(value)
			}
			return fmt.Sprintf(`{ type: "string", enum: [%s], %s }`, strings.Join(quoted, ", "), desc)
		case arg.Type == "number":
			if arg.Minimum != "" {
				return fmt.Sprintf(`{ type: "number", minimum: %s, %s }`, arg.Minimum, desc)
			}
			return fmt.Sprintf(`{ type: "number", %s }`, desc)
		default:
			return fmt.Sprintf(`{ type: "string", %s }`, desc)
		}
	},
	// requiredLine returns the JSON Schema "required" array line for a
	// command's arguments, or the empty string when no argument is required.
	"requiredLine": func(cmd ToolCommand) string {
		var names []string
		for _, arg := range cmd.Args {
			if arg.Required {
				names = append(names, strconv.Quote(arg.Name))
			}
		}
		if len(names) == 0 {
			return ""
		}
		return "required: [" + strings.Join(names, ", ") + "],"
	},
	// cliArgs returns the complete JS argument array passed to runBinary: the
	// command's CLI path (or the legacy single subcommand) followed by the
	// stringified JSON payload.
	"cliArgs": func(cmd ToolCommand) string {
		var args []string
		if len(cmd.CLIPath) > 0 {
			for _, part := range cmd.CLIPath {
				args = append(args, strconv.Quote(part))
			}
		} else {
			sub := cmd.CLISubcommand
			if sub == "" {
				sub = cmd.Name
			}
			args = append(args, strconv.Quote(sub))
		}
		args = append(args, "JSON.stringify(payload)")
		return "[" + strings.Join(args, ", ") + "]"
	},
}).Parse(`// Code generated by taskflow tool-wrapper for OpenCode 2.0. DO NOT EDIT.
//
// This file is a complete OpenCode 2.0 plugin: it default-exports
// Plugin.define and registers the taskflow_* tools through ctx.tool.transform.
// Every tool shells out to the taskflow CLI in the session's working
// directory, so taskflow finds the project's task database by walking up from
// there for the .taskflow anchor.
//
// Project-local install (auto-discovered by OpenCode 2.0):
//   taskflow tool-wrapper --output .opencode/plugins/taskflow.ts
//
// For a plugin stored outside the project, save the file anywhere and add its
// path to the "plugins" array in opencode.jsonc (a "binaryPath" plugin option
// overrides the taskflow binary per project).

import { Plugin } from "@opencode/plugin";
import { execFile } from "node:child_process";

const TASKFLOW_PLUGIN_VERSION = {{printf "%q" .Version}};
const DEFAULT_BINARY = {{printf "%q" .BinaryPath}};
const NAMESPACE = "taskflow";

const runtimeVersions = new Map();

function parseSemver(text) {
  const m = String(text).trim().match(/(\d+)\.(\d+)\.(\d+)/);
  return m ? { major: Number(m[1]), minor: Number(m[2]), patch: Number(m[3]) } : null;
}

function compatible(want, got) {
  if (!want || !got) return false;
  if (want.major === 0 && want.minor === 0 && want.patch === 0) return true;
  if (want.major !== got.major) return false;
  if (want.major === 0 && want.minor !== got.minor) return false;
  return true;
}

function runBinary(bin, args, options) {
  return new Promise((resolve, reject) => {
    execFile(bin, args, {
      encoding: "utf-8",
      windowsHide: true,
      maxBuffer: 16 * 1024 * 1024,
      cwd: options.cwd,
      signal: options.signal,
      env: { ...process.env, TASKFLOW_CLIENT: "plugin", TASKFLOW_FORMAT: "json" },
    }, (err, stdout, stderr) => {
      if (err) {
        if (options.signal?.aborted || err.signal || err.name === "AbortError") {
          reject(new Error(` + "`" + `taskflow ${args[0]} was canceled` + "`" + `));
          return;
        }
        const detail = String(stderr || stdout || err.message).trim();
        reject(new Error(` + "`" + `taskflow ${args[0]} failed: ${detail}` + "`" + `));
        return;
      }
      resolve(stdout);
    });
  });
}

async function checkVersion(bin) {
  if (runtimeVersions.has(bin)) return;
  let out;
  try {
    out = await runBinary(bin, ["version"], {});
  } catch (err) {
    throw new Error(` + "`" + `taskflow binary "${bin}" is missing, not on PATH, or too old to report a version (${String(err.message).split("\n")[0]}). Upgrade taskflow and regenerate the plugin: taskflow tool-wrapper --output .opencode/plugins/taskflow.ts` + "`" + `);
  }
  const got = parseSemver(out);
  if (!got) {
    throw new Error(` + "`" + `taskflow version output is not a semver: ${String(out).trim().split("\n")[0]}. Upgrade taskflow and regenerate the plugin: taskflow tool-wrapper --output .opencode/plugins/taskflow.ts` + "`" + `);
  }
  if (!compatible(parseSemver(TASKFLOW_PLUGIN_VERSION), got)) {
    throw new Error(` + "`" + `taskflow plugin was generated for taskflow ${TASKFLOW_PLUGIN_VERSION} but the installed taskflow reports ${got.major}.${got.minor}.${got.patch}; rebuild taskflow and regenerate the plugin: taskflow tool-wrapper --output .opencode/plugins/taskflow.ts` + "`" + `);
  }
  runtimeVersions.set(bin, got);
}

function makeDirectoryResolver(ctx, fallback) {
  // Session directories are cached for the process lifetime; a directory
  // move mid-session is not observed.
  const cache = new Map();
  return async (sessionID) => {
    if (!sessionID) return fallback;
    if (cache.has(sessionID)) return cache.get(sessionID);
    let dir = fallback;
    try {
      const session = await ctx.session.get({ sessionID });
      const sessionDir = session && session.location ? session.location.directory : undefined;
      if (typeof sessionDir === "string" && sessionDir !== "") {
        dir = sessionDir;
      }
    } catch {
      // Keep the plugin directory when the session lookup fails.
    }
    cache.set(sessionID, dir);
    return dir;
  };
}

export default Plugin.define({
  id: "taskflow",
  async setup(ctx) {
    const optionBinary = ctx.options ? ctx.options.binaryPath : undefined;
    const binary = typeof optionBinary === "string" && optionBinary.trim() !== "" ? optionBinary.trim() : DEFAULT_BINARY;
    const pluginDirectory = ctx.location && typeof ctx.location.directory === "string" ? ctx.location.directory : process.cwd();
    const directoryFor = makeDirectoryResolver(ctx, pluginDirectory);
    await ctx.tool.transform((editor) => {
      editor.namespace({ name: NAMESPACE, description: "Taskflow task management backed by the taskflow CLI: add, start, complete, block, unblock, delete, and list tasks stored in the project's task database." });
{{- range $cmd := .Commands}}
      editor.add({
        name: {{printf "%q" $cmd.Name}},
        description: {{printf "%q" $cmd.Description}},
        input: {
          "type": "object",
          properties: {
{{- range $arg := $cmd.Args}}
            {{$arg.Name}}: {{jsonProp $arg}},
{{- end}}
          },
{{- with requiredLine $cmd}}
          {{.}}
{{- end}}
          additionalProperties: false,
        },
        options: { namespace: NAMESPACE },
        async execute(args, context) {
          await checkVersion(binary);
          const payload = {
{{- range $arg := $cmd.Args}}
            {{$arg.Name}}: args.{{$arg.Name}},
{{- end}}
{{- if $cmd.FixedStatus}}
            status: "{{$cmd.FixedStatus}}",
{{- end}}
          };
          const result = await runBinary(binary, {{cliArgs $cmd}}, { cwd: await directoryFor(context.sessionID), signal: context.signal });
          return { content: result };
        },
      });
{{- end}}
    });
  },
});`))

// toolWrapperTmplData is the data passed to toolWrapperTmpl.
type toolWrapperTmplData struct {
	BinaryPath string
	Version    string
	Commands   []ToolCommand
}

// GenerateToolWrapper generates a complete OpenCode 2.0 plugin: a file that
// default-exports Plugin.define and registers the taskflow_* tools through
// ctx.tool.transform. An empty Version in opts is normalized to "0.0.0". The
// generated plugin treats an embedded 0.0.0 as unknown: the semver
// compatibility rule is disabled, but the plugin still probes the binary with
// `version` and refuses a missing binary.
func GenerateToolWrapper(opts *ToolWrapperOptions) (string, error) {
	if opts == nil {
		opts = DefaultToolWrapperOptions()
	}
	if opts.BinaryPath == "" {
		opts.BinaryPath = "taskflow"
	}
	if opts.Version == "" {
		opts.Version = "0.0.0"
	}

	var buf bytes.Buffer
	if err := toolWrapperTmpl.Execute(&buf, toolWrapperTmplData{
		BinaryPath: opts.BinaryPath,
		Version:    opts.Version,
		Commands:   getToolCommands(),
	}); err != nil {
		return "", fmt.Errorf("tool wrapper template: %w", err)
	}
	return buf.String(), nil
}
