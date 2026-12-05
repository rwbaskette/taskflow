# TaskFlow

TaskFlow is a command-line task manager for agents and humans. It stores tasks,
soft-deleted tasks, and an append-only project log in a SQLite database found
through a `.taskflow` anchor.

## Overview

TaskFlow is a Go CLI. Every command takes a JSON document as its argument and
prints a result. The database lives at `.taskflow/tasks.db` in the project that
owns it; TaskFlow walks up from the working directory to find the anchor, so
commands work from any subdirectory.

The tool serves two callers: a human at a shell, who gets short prose by
default, and an agent or script, which sets `--format json` or
`TASKFLOW_FORMAT=json` and gets one machine-readable document per call.

The SQLite driver is `modernc.org/sqlite`, a pure-Go implementation. TaskFlow
needs no C compiler and no SQLite development library, and it builds with CGO
disabled. The database is normal SQLite, so standard tools can read it, but
TaskFlow ships and invokes no SQLite shell.

The project log is append-only. The retired `LOG.md` file is not read, written,
or imported; `taskflow log add` replaces it.

## Requirements

| Requirement | Value |
| --- | --- |
| Go toolchain | 1.25.0, as declared in `go.mod` |
| SQLite driver | `modernc.org/sqlite v1.50.1` (pure Go) |
| CLI framework | `spf13/cobra v1.10.2` |
| C compiler | Not required |
| SQLite development library | Not required |
| Node.js | Only for the plugin integration tests |

TaskFlow runs on Windows and Linux. The build needs only the Go toolchain and
the modules in `go.mod`. The CLI has no Node dependency.

## Build and install

```sh
go mod download
go build -o taskflow .
./taskflow version
```

The build is one binary and there is no install script or packaging step. Copy
`taskflow` to a directory on `PATH`, or call it by path. Cross-compilation uses
the usual Go variables, for example `GOOS=linux GOARCH=amd64 go build -o
taskflow .`.

## Project setup

### The anchor and the anchor walk

A project is identified by a `.taskflow` anchor: either a directory named
`.taskflow` that contains `tasks.db`, or a regular file named `.taskflow` that
points at another database. TaskFlow resolves the anchor by walking up from the
working directory, one directory at a time, until it finds a `.taskflow` entry.
`taskflow where` prints the resolved database, the anchor kind, and the searched
chain.

Runtime commands never create a missing database. If the anchor resolves but
`tasks.db` is absent, TaskFlow prints `<db> is missing` and exits 2. Create or
repair the database with `taskflow init`, or set `TASKFLOW_DIR`; that branch is
the documented exception and does create the database. `.taskflow/` is local
state and must not be committed.

### `taskflow init`

`taskflow init` creates or repairs the anchor at the current directory. It is
the only command that creates files, and it never runs git.

```sh
taskflow init                                         # directory anchor
taskflow init --target /work/main/.taskflow/tasks.db  # shared database
taskflow init --force                                 # shadow anchor
```

- `--target <path>` writes a pointer file that shares an existing database. The
  target must name an anchor home (a directory named `.taskflow`) or a database
  file (a file named `tasks.db`).
- `--force` creates a shadow directory anchor below an existing anchor, replaces
  a pointer at the current directory with a directory anchor, or allows an
  anchor in a protected directory. It never deletes a database.

Repair is additive: `init` recreates a missing `tasks.db` and leaves existing
rows and anchors untouched.

### Pointer files and `TASKFLOW_DIR`

A `.taskflow` entry that is a regular file is a pointer anchor. It contains
exactly one line, `database: <path>`, where the path is absolute or relative to
the directory that holds the pointer. Runtime commands resolve the database
through the pointer. A pointer whose target is missing is dangling, and
`taskflow init` heals it.

When `TASKFLOW_DIR` is set and non-empty, it overrides discovery completely: the
database path is `$TASKFLOW_DIR/tasks.db`, the walk is skipped, and no anchor
file is read or written.

```sh
TASKFLOW_DIR=/tmp/work/project taskflow list '{}'
```

Setup checklist: run `taskflow init` once in the project root; run
`taskflow where` and confirm the database path; add tasks with `taskflow add`;
for a second checkout, run `taskflow init --target <first-db>` once.

## Command reference

Every command that takes a JSON document accepts it as a positional argument,
with `-j/--json`, or from stdin with `-`. Unknown keys are ignored and field
names are `snake_case`.

```sh
taskflow add '{"id":"1","title":"Implement login","description":"Add login","milestone":"v1"}'
taskflow add -j '{"id":"2","title":"Fix bug","description":"Fix the bug"}'
echo '{"id":"3","title":"Write docs","description":"Write the docs"}' | taskflow add -
```

`stats`, `doctor`, `where`, `version`, and `batch` take no document; `init` and
`tool-wrapper` take flags only. Unless a subsection says otherwise, exit codes
are `0` on success, `1` with one compact JSON error line on stderr, and `2` with
plain text on stderr for anchor, missing-database, or schema-too-new failures.

### taskflow add

**Use:** `taskflow add <json>`. Create a task; the row starts `todo` with
`version` 0, and a supplied `status` is ignored. Fields: `id` (required,
unique), `title` (required, up to 500 characters), `description` (required,
non-empty), `milestone`, `sprint` (1–64 bytes), `actor` (1–200 bytes).

```text
$ taskflow add '{"id":"1","title":"Implement login","description":"Add login","milestone":"v1","sprint":"s1","actor":"agent:a"}'
Task added successfully:
  ID: 1
  Title: Implement login
  Description: Add login
  Milestone: v1
  Actor: agent:a
  Status: todo

$ taskflow add --format json '{"id":"2","title":"Fix bug","description":"Fix the bug"}'
{"status":"ok","operation":"add","task":{"id":"2","title":"Fix bug","description":"Fix the bug","status":"todo","created":"2026-12-05T15:00:00Z","last_updated":"2026-12-05T15:00:00Z","version":0}}
```

Exit: `0` success; `1` duplicate ID or validation failure; `2` anchor/schema.

### taskflow update

**Use:** `taskflow update <json>`. Update a task; `id` is required and at least
one of `title`, `description`, `status`, `milestone`, `sprint`, `actor`, or
`expected_version` must be present. `update` is last-write-wins unless
`expected_version` is supplied, and it is not a claim: use `start` to claim. A
move to `done` clears the lease; a move to `in_progress` through `update` does
not create one. `expected_version` alone is a legal no-op write that bumps
`version`. `status:"all"` is rejected.

```text
$ taskflow update '{"id":"1","status":"done","expected_version":2}'
Task updated successfully:
  ID: 1
  Title: Implement login
  Description: Add login
  Milestone: v1
  Actor: agent:a
  Status: done

$ taskflow update --format json '{"id":"1","status":"done"}'
{"status":"ok","operation":"update","task":{"id":"1","milestone":"v1","title":"Implement login","description":"Add login","status":"done","actor":"agent:a","created":"2026-12-05T15:00:00Z","last_updated":"2026-12-05T16:00:00Z","version":3}}
```

Exit: `0` success; `1` missing update field, unknown status, or version
mismatch (`RESOURCE_CONFLICT`); `2` anchor/schema.

### taskflow start

**Use:** `taskflow start <json>`. Claim a `todo` task atomically and set a
lease; only `todo` is a valid source status. Fields: `id` (required), `actor`
(required, 1–200 bytes, becomes the lease owner), `lease_minutes` (integer
1–1440, default 30), `expected_version` (integer ≥ 0, optional).

```text
$ taskflow start '{"id":"1","actor":"agent:a","lease_minutes":30}'
Task started successfully:
  ID: 1
  Title: Implement login
  Status: in_progress
  Owner: agent:a
  Lease Until: 2026-12-05T15:30:00Z

$ taskflow start --format json '{"id":"1","actor":"agent:a"}'
{"status":"ok","operation":"start","task":{"id":"1","milestone":"v1","title":"Implement login","description":"Add login","status":"in_progress","actor":"agent:a","created":"2026-12-05T14:00:00Z","last_updated":"2026-12-05T15:00:00Z","version":2,"lease_until":"2026-12-05T15:30:00Z"}}
```

A lost race returns the current owner and the allowed source statuses:

```json
{"status":"error","error_code":"INVALID_STATUS_TRANSITION","message":"Task 1 is in 'in_progress' status and cannot be started. Only tasks in 'todo' status can be started.","task":{"id":"1","current_status":"in_progress","actor":"agent:a","allowed_statuses":["todo"]}}
```

Exit: `0` success; `1` not found, wrong source status, or version mismatch;
`2` anchor/schema.

### taskflow touch

**Use:** `taskflow touch <json>`. Extend the lease of the current owner; status
never changes. Fields: `id` and `actor` (required), `lease_minutes` (1–1440,
default 30), `expected_version` (optional).

```text
$ taskflow touch '{"id":"1","actor":"agent:a","lease_minutes":60}'
Task touched successfully:
  ID: 1
  Owner: agent:a
  Lease Until: 2026-12-05T16:00:00Z

$ taskflow touch --format json '{"id":"1","actor":"agent:a"}'
{"status":"ok","operation":"touch","task":{"id":"1","milestone":"v1","title":"Implement login","description":"Add login","status":"in_progress","actor":"agent:a","created":"2026-12-05T14:00:00Z","last_updated":"2026-12-05T15:30:00Z","version":3,"lease_until":"2026-12-05T16:00:00Z"}}
```

Exit: `0` success; `1` not found, wrong status, wrong owner, expired or absent
lease, or version mismatch; `2` anchor/schema.

### taskflow complete

**Use:** `taskflow complete <json>`. Mark a task done. It is an update with
`status:"done"`: it clears `lease_until` and bumps `version`. Fields: `id`
(required) and an optional `status` override, which must be a valid status.

```text
$ taskflow complete '{"id":"1"}'
Task completed successfully:
  ID: 1
  Title: Implement login
  Status: done

$ taskflow complete --format json '{"id":"1"}'
{"status":"ok","operation":"complete","task":{"id":"1","milestone":"v1","sprint":"s1","title":"Implement login","description":"Add login","status":"done","actor":"agent:a","created":"2026-12-05T14:00:00Z","last_updated":"2026-12-05T17:00:00Z","version":4}}
```

Exit: `0` success; `1` not found or invalid status; `2` anchor/schema.

### taskflow block

**Use:** `taskflow block <json>`. Block a task and append a reason; source
statuses are `todo` and `in_progress`. Fields: `id` (required), `reason`
(required, trimmed, 1–500 bytes), `expected_version` (optional). `description`
is never modified, `lease_until` is cleared, `actor` is preserved, and at most
32 reasons are allowed.

```text
$ taskflow block '{"id":"1","reason":"waiting on API docs"}'
Task blocked successfully:
  ID: 1
  Title: Implement login
  Status: blocked

$ taskflow block --format json '{"id":"1","reason":"waiting on API docs"}'
{"status":"ok","operation":"block","task":{"id":"1","milestone":"v1","title":"Implement login","description":"Add login","status":"blocked","actor":"agent:a","block_reasons":["waiting on API docs"],"created":"2026-12-05T14:00:00Z","last_updated":"2026-12-05T18:00:00Z","version":5}}
```

Exit: `0` success; `1` not found, wrong source status, version mismatch, or more
than 32 reasons; `2` anchor/schema.

### taskflow unblock

**Use:** `taskflow unblock <json>`. Unblock a blocked task. The result is
always `todo`; `block_reasons` and `lease_until` are cleared and `actor` is
preserved. Fields: `id` (required), `description` (optional overwrite),
`expected_version` (optional).

```text
$ taskflow unblock '{"id":"1","description":"API docs are available"}'
Task unblocked successfully:
  ID: 1
  Title: Implement login
  Status: todo

$ taskflow unblock --format json '{"id":"1"}'
{"status":"ok","operation":"unblock","task":{"id":"1","milestone":"v1","title":"Implement login","description":"Add login","status":"todo","actor":"agent:a","created":"2026-12-05T14:00:00Z","last_updated":"2026-12-05T19:00:00Z","version":6}}
```

Exit: `0` success; `1` not found, status other than `blocked`, or version
mismatch; `2` anchor/schema.

### taskflow delete

**Use:** `taskflow delete <json>`. Soft delete a task by moving it to
`deleted_tasks` with a `deleted_on` timestamp. Field: `id` (required).

```text
$ taskflow delete '{"id":"1"}'
Task deleted successfully:
  ID: 1
  Title: Implement login
  Deleted On: 2026-12-05 20:00:00

$ taskflow delete --format json '{"id":"1"}'
{"status":"ok","operation":"delete","id":"1","title":"Implement login","deleted_on":"2026-12-05T20:00:00Z"}
```

Exit: `0` success; `1` not found or validation failure; `2` anchor/schema.

### taskflow restore

**Use:** `taskflow restore <json>`. Move a soft-deleted task back into `tasks`.
The restored task is always unleased, `version` becomes the stored version plus
one, and a task stored as `in_progress` returns as `todo`. Field: `id`
(required).

```text
$ taskflow restore '{"id":"1"}'
Task restored successfully:
  ID: 1
  Title: Implement login
  Status: todo
  Version: 7

$ taskflow restore --format json '{"id":"1"}'
{"status":"ok","operation":"restore","task":{"id":"1","milestone":"v1","title":"Implement login","description":"Add login","status":"todo","actor":"agent:a","created":"2026-12-05T14:00:00Z","last_updated":"2026-12-05T21:00:00Z","version":7}}
```

Exit: `0` success; `1` missing deleted task or ID already in use
(`RESOURCE_CONFLICT`); `2` anchor/schema.

### taskflow list

**Use:** `taskflow list [json]`. List tasks; the document is optional and
defaults to `{}`. `list` always emits an indented JSON document and ignores
`--format`.

| Field | Default | Rules |
| --- | --- | --- |
| `id` | none | Single-task branch; returns one task |
| `milestone`, `sprint`, `actor` | none | Exact match; `sprint` up to 64 bytes |
| `status` | none | One status, `all`, or an array of up to 4 statuses; aliases normalized; `all` only alone |
| `block_reason` | none | Case-insensitive substring on `block_reasons`; up to 500 bytes; `%` and `_` literal |
| `query` | none | Bounded search; see Search and stats |
| `deleted` | `false` | List soft-deleted tasks instead |
| `sort_by` | none | `status`, `milestone`, `sprint`, `created`, `updated`, `id`, `title`, `description`, `actor` |
| `limit` | `20` | Integer 1–100; `0` and negatives are rejected |
| `offset` | `0` | Integer 0–100000 |

```text
$ taskflow list '{"milestone":"v1","status":["todo","in_progress"],"limit":20}'
{
  "tasks": [
    {
      "id": "1",
      "milestone": "v1",
      "sprint": "s1",
      "title": "Implement login",
      "description": "Add login",
      "status": "in_progress",
      "actor": "agent:a",
      "created": "2026-12-01T10:00:00Z",
      "last_updated": "2026-12-05T15:00:00Z",
      "version": 3,
      "lease_until": "2026-12-05T15:30:00Z"
    }
  ],
  "total": 1,
  "limit": 20,
  "offset": 0,
  "has_more": false
}
```

`block_reasons` appears only when reasons exist and is never `null`; `tasks` is
always a list. With `deleted:true` the envelope adds `"deleted": true`, each
item carries `deleted_on`, ordering is `deleted_on DESC, id ASC`, `sort_by` is
ignored, and no item carries `lease_until`.

Exit: `0` success; `1` any validation error or an unknown ID in the single-task
branch; `2` anchor/schema.

### taskflow reset-timedout

**Use:** `taskflow reset-timedout [json]`. Reset `in_progress` tasks whose lease
expired, or tasks without a lease that have not changed for `minutes`. The
document is optional and defaults to `{}`; `minutes` is an integer ≥ 1 and
defaults to 30. A reset clears `lease_until`, keeps `actor`, sets `todo`, and
bumps `version`. A concurrent write wins and the task is skipped.

```text
$ taskflow reset-timedout '{"minutes":30}'
Reset 1 timed out task(s) to todo status:
  - 1: Implement login (was in progress since 2026-12-05 10:00:00) (owner: agent:a)

$ taskflow reset-timedout --format json '{}'
{"status":"ok","operation":"reset-timedout","count":1,"tasks":[{"id":"1","title":"Implement login","previous_owner":"agent:a","previous_status":"in_progress","previous_last_updated":"2026-12-05T10:00:00Z","previous_version":3,"status":"todo","version":4}]}
```

An empty result is `{"status":"ok","operation":"reset-timedout","count":0,"tasks":[]}`.

Exit: `0` success; `1` invalid `minutes` or open failure; `2` anchor/schema.

### taskflow stats

**Use:** `taskflow stats`. Show task, log, database, and usage counts. It takes
no document, opens read-only, runs no migration, and writes nothing. Output is
always indented JSON.

```text
$ taskflow stats
{
  "generated_at": "2026-12-05T15:00:00Z",
  "schema_version": 3,
  "tasks": {
    "total": 12,
    "by_status": {"todo": 5, "in_progress": 2, "done": 4, "blocked": 1},
    "by_milestone": [{"value": "v1", "count": 7}],
    "by_sprint": [{"value": "s1", "count": 3}],
    "by_actor": [{"value": "agent:a", "count": 4}],
    "omitted_groups": {"milestone": 0, "sprint": 0, "actor": 0},
    "leased": 2,
    "expired_leases": 1,
    "age_buckets": {"lt_1d": 2, "1d_7d": 4, "7d_30d": 5, "gte_30d": 1},
    "oldest_created": "2026-10-01T09:00:00Z",
    "newest_created": "2026-12-05T14:00:00Z"
  },
  "deleted_tasks": {
    "total": 1,
    "oldest_deleted_on": "2026-11-01T09:00:00Z",
    "newest_deleted_on": "2026-11-01T09:00:00Z"
  },
  "logs": {
    "total": 40,
    "by_category": {"build": 10, "test": 12, "error": 5, "decision": 8, "note": 5},
    "by_actor": [{"value": "agent:a", "count": 20}],
    "omitted_groups": {"actor": 0},
    "oldest_created": "2026-11-20T09:00:00Z",
    "newest_created": "2026-12-05T14:30:00Z"
  },
  "database": {
    "path": "D:/work/project/.taskflow/tasks.db",
    "size_bytes": 245760,
    "wal_size_bytes": 0,
    "page_count": 60,
    "free_pages": 3
  },
  "usage": {
    "enabled": true,
    "total": 25,
    "failures": 2,
    "by_command": [{"value": "add", "count": 10}],
    "by_day": [{"value": "2026-12-05", "count": 6}],
    "by_client": {"cli": 20, "plugin": 5}
  }
}
```

`by_status` always lists all four statuses and `by_category` all five
categories, zero-filled. Group lists sort by count and cap at 20 entries, with
the unlisted count in `omitted_groups`. `oldest_*` and `newest_*` are omitted
when the table is empty. On a schema v2 database the `logs` section is present,
`usage` is omitted, `leased` and `expired_leases` are 0, and an upgrade warning
goes to stderr.

Exit: `0` when the read-only open succeeds; `1` query failure; `2` anchor or
missing-database failure.

### taskflow doctor

**Use:** `taskflow doctor`. Check the anchor, database integrity, schema
version, and index health. It takes no document, opens read-only, and changes no
row. Output is always indented JSON.

```text
$ taskflow doctor
{
  "status": "warning",
  "database": {
    "path": "D:/work/project/.taskflow/tasks.db",
    "read_only_mode": "ro",
    "size_bytes": 245760,
    "wal_size_bytes": 0,
    "user_version": 3,
    "expected_version": 3
  },
  "checks": [
    {"name": "anchor", "status": "ok", "detail": "directory anchor at D:/work/project/.taskflow"},
    {"name": "quick_check", "status": "ok", "detail": "ok"},
    {"name": "orphan_logs", "status": "warning", "detail": "2 log entries reference missing tasks"}
  ],
  "errors": 0,
  "warnings": 1
}
```

`status` is `ok` with no errors and no warnings, `warning` with warnings only,
and `error` when any check fails. The FTS integrity check needs a short-lived
writable handle and is skipped with a `warning` on a read-only database.

Exit: `0` when `errors` is 0 (warnings do not fail); `1` when `errors` is
greater than 0, with the document on stdout; `2` with plain text for an
unresolvable anchor, a missing database, or a newer schema.

### taskflow export

**Use:** `taskflow export <json>`. Write a portable snapshot of tasks, deleted
tasks, and log entries. It opens read-only and requires schema version 3.
Fields: `path` (required; `-` means stdout) and `force` (optional boolean,
default `false`).

```text
$ taskflow export '{"path":"backup.json","force":true}'
Exported 12 tasks, 1 deleted task, and 40 log entries to backup.json

$ taskflow export --format json '{"path":"backup.json","force":true}'
{"status":"ok","operation":"export","path":"backup.json","tasks":12,"deleted_tasks":1,"logs":40}
```

The document has `format` (`taskflow-export`), `format_version` (1),
`exported_at`, `schema_version`, and the `tasks`, `deleted_tasks`, and `logs`
arrays. Exported task objects omit `lease_until`; log `metadata` is an object or
`null`; `usage_events` is not exported. Order is tasks by `id`, deleted tasks by
`deleted_on` then `id`, and logs by `created` then `id`. With `path:"-"` the
document goes to stdout in both modes.

Exit: `0` success; `1` existing file without `force`, v2 database, or marshal
failure; `2` anchor or missing-database failure.

### taskflow import

**Use:** `taskflow import <json>`. Load a snapshot from `taskflow export`.
Output is always JSON. Fields: `path` (required; `-` means stdin), `mode`
(`merge` default, or `replace`), `on_conflict` (`error` default, or `skip`), and
`confirm` (required `true` for `replace`).

The document must be `taskflow-export` format version 1 and at most 64 MiB.
Rows are validated with the command field rules, and duplicate IDs inside one
section are rejected. Imported tasks are always unleased.

`merge` inserts absent IDs and applies `on_conflict` to existing ones. `replace`
deletes the rows of `tasks` and `deleted_tasks`, then inserts the document's
rows. Log rows are never deleted: they merge by ID and existing IDs are skipped.
The whole import is one transaction, so any error rolls back every change.

```text
$ taskflow import '{"path":"backup.json","mode":"merge","on_conflict":"skip"}'
{"status":"ok","operation":"import","mode":"merge","tasks":{"inserted":3,"skipped":1},"deleted_tasks":{"inserted":0,"skipped":0},"logs":{"inserted":5,"skipped":2}}
```

Exit: `0` success; `1` validation error, ID conflict, or missing `confirm`; `2`
anchor/schema.

### taskflow batch

**Use:** `taskflow batch`. Run operations from stdin, one JSON object per line.
It takes no document and no `-j` flag. Output is one compact JSON line per
non-blank input line.

```text
$ printf '%s\n' '{"op":"start","doc":{"id":"1","actor":"agent:a"}}' | taskflow batch
{"status":"ok","operation":"start","line":1,"task":{"id":"1","title":"Implement login","status":"in_progress","actor":"agent:a","created":"2026-12-05T14:00:00Z","last_updated":"2026-12-05T15:00:00Z","version":2,"lease_until":"2026-12-05T15:30:00Z"}}
```

Exit: `0` when every line succeeded; `1` when at least one line failed; `2` for
anchor, schema, or stdin-open failures. See Batch mode.

### taskflow telemetry export

**Use:** `taskflow telemetry export <json>`. Write local usage counts to a file
or stdout; `taskflow telemetry` with no subcommand prints help and exits 0.
Fields: `path` (required; `-` means stdout) and `force` (optional boolean,
default `false`).

```text
$ taskflow telemetry export '{"path":"usage.json","force":false}'
Exported 25 invocations to usage.json

$ taskflow telemetry export --format json '{"path":"usage.json","force":false}'
{"status":"ok","operation":"telemetry-export","path":"usage.json","invocations":25}
```

The document has `format` (`taskflow-telemetry`), `format_version` (1),
`exported_at`, `totals`, `by_command`, `by_day`, and `by_client`; it contains
counts only. With `path:"-"` the document goes to stdout in both modes.

Exit: `0` success; `1` existing file without `force`, or v2 database; `2` anchor
or missing-database failure.

### taskflow log add

**Use:** `taskflow log add <json>`. Append one process fact and print one
compact JSON line. Fields: `actor` (required, 1–200 bytes), `content` (required,
1–16384 bytes), `category` (optional; `build`, `test`, `error`, `decision`,
`note`; default `note`), `task_id` (optional, up to 128 bytes), `metadata`
(optional JSON object, up to 4096 bytes), `created` (optional RFC3339). A
supplied `id` is rejected; the ID is generated as `log-` plus 16 hex characters.

```text
$ taskflow log add '{"actor":"build-agent","category":"error","task_id":"1","content":"go build failed: undefined: sqlite3.FTS5","metadata":{"exit_code":1}}'
{"status":"ok","id":"log-9f2c1a7b4d3e6a10","created":"2026-12-05T14:22:31Z","category":"error","task_id":"1"}
```

If content or metadata looks like a credential, an advisory warning line goes to
stderr after the success line; the entry is still written.

Exit: `0` success; `1` validation failure; `2` anchor/schema.

### taskflow log search

**Use:** `taskflow log search [json]`. Find log entries and return excerpts; the
document is optional and defaults to `{}`. Fields: `query` (plain words joined
with AND, up to 512 bytes), `category`, `actor`, `task_id`, `since`, `until`
(inclusive RFC3339 bounds), `limit` (1–100, default 20), and `offset` (0–100000,
default 0).

```text
$ taskflow log search '{"query":"linker error","category":"build","task_id":"1"}'
{
  "entries": [
    {
      "id": "log-9f2c1a7b4d3e6a10",
      "created": "2026-12-05T14:22:31Z",
      "actor": "build-agent",
      "task_id": "1",
      "category": "error",
      "excerpt": "go build failed: undefined [sqlite3.FTS5]",
      "content_length": 64,
      "score": -1.842
    }
  ],
  "total": 1,
  "limit": 20,
  "offset": 0,
  "has_more": false,
  "query": "linker error"
}
```

Entries carry no full content or metadata. `score` appears only when `query` is
non-empty, and lower is better.

Exit: `0` success; `1` validation failure; `2` anchor/schema.

### taskflow log tail

**Use:** `taskflow log tail [json]`. Read the newest log entries with full
content; the document is optional and defaults to `{}`. Fields: `category`,
`actor`, `task_id`, `since`, `until`, and `limit` (1–100, default 10). There is
no offset; use `log search` to page.

```text
$ taskflow log tail '{"task_id":"1","category":"error","limit":5}'
{
  "entries": [
    {
      "id": "log-9f2c1a7b4d3e6a10",
      "created": "2026-12-05T14:22:31Z",
      "actor": "build-agent",
      "task_id": "1",
      "category": "error",
      "content": "go build failed: undefined: sqlite3.FTS5",
      "metadata": "{\"exit_code\":1}"
    }
  ],
  "count": 1,
  "limit": 5,
  "has_more": true
}
```

`metadata` is returned as a JSON string. `count` is the number of returned
entries, and `has_more` shows that older entries exist.

Exit: `0` success; `1` validation failure; `2` anchor/schema.

### taskflow init

**Use:** `taskflow init [--target <path>] [--force]`. Create or repair the
anchor; see Project setup for the behavior and flag rules.

```text
$ taskflow init
anchor: /work/project/.taskflow
db: /work/project/.taskflow/tasks.db

$ taskflow init --format json
{"status":"ok","operation":"init","action":"created","anchor":"/work/project/.taskflow","db":"/work/project/.taskflow/tasks.db"}
```

`action` is one of `env`, `created`, `repaired`, `exists`, `pointer_created`,
`pointer_repaired`, `pointer_replaced`, or `shadow_created`; `anchor` is omitted
for `env`. Exit: `0` success; `2` for an anchor, target, or database failure.

### taskflow where

**Use:** `taskflow where`. Print the resolved database, anchor kind, anchor path,
and search chain.

```text
$ taskflow where
db: /work/project/.taskflow/tasks.db
anchor: dir
anchor path: /work/project
search chain:
  /work/project/sub (anchor found)

$ taskflow where --format json
{"db":"/work/project/.taskflow/tasks.db","anchor_kind":"dir","anchor_path":"/work/project","search_chain":["/work/project/sub"],"database_exists":true}
```

`pointer_target` and `pointer_status` appear only for a pointer anchor.
`anchor_kind` is `dir`, `pointer`, or `env`. Exit: `0` when the anchor resolves
to an openable database; `2` with the plain-text anchor contract otherwise.

### taskflow version

**Use:** `taskflow version`. Print the version without resolving an anchor, so
it works outside a project.

```text
$ taskflow version
taskflow version 0.4.0

$ taskflow version --format json
{"version":"0.4.0"}
```

Exit: `0` always.

### taskflow tool-wrapper

**Use:** `taskflow tool-wrapper [--output <path>] [--binary-path <name>]`.
Generate the OpenCode plugin; see OpenCode plugin for the tool set and the
compatibility matrix.

```text
$ taskflow tool-wrapper --output .opencode/plugins/taskflow.ts
Generated plugin file: .opencode/plugins/taskflow.ts

$ taskflow tool-wrapper --format json --output .opencode/plugins/taskflow.ts
{"status":"ok","operation":"tool-wrapper","path":".opencode/plugins/taskflow.ts","version":"0.4.0"}
```

With no `--output`, the plugin text is the whole stdout payload and `--format`
is ignored. The output path must stay inside the current directory tree, and the
file is written with mode 0644. Exit: `0` success; `1` path, generation, or write
failure.

## Output formats

The output mode is a persistent flag plus an environment variable:

- `--format text` is the default; `--format json` emits machine JSON.
- `TASKFLOW_FORMAT=json` is equivalent; the flag wins.
- Any other value is `INVALID_ARGUMENT`, raised before any database open.

`-j/--json` is unrelated: it reads the input document. `--format json` changes
only success output; errors and exit codes do not change. The plugin sets
`TASKFLOW_FORMAT=json` for its child processes.

`list`, `log add`, `log search`, `log tail`, `stats`, `doctor`, `import`, and
`batch` are always JSON and ignore `--format`. `export` and `telemetry export`
honor it for their confirmation line; with `path:"-"` they always print the
document.

Rules:

- Field names are `snake_case`, and pagination uses `has_more`.
- Timestamps are RFC3339 UTC with second precision, for example
  `2026-12-05T15:00:00Z`; text prose keeps `2006-01-02 15:04:05`.
- Empty collections are `[]`, never `null`; empty optional strings are omitted.
- Numeric fields are JSON numbers, never strings.
- State-changing commands print one compact line. `list`, `log search`,
  `log tail`, `stats`, `doctor`, `export`, and `telemetry export` print
  two-space-indented documents.
- One task object shape is used by every task result and by `list`.

### Breaking changes in this release

- `list` field names are `snake_case`; `hasMore` is `has_more`; list timestamps
  are RFC3339 UTC.
- `list` `limit` is capped at 100, and `0` is rejected.
- `block` no longer appends `[BLOCKED: ...]` to `description`.
- `blocked_by` is now `block_reasons` in input and output.
- `unblock` always restores `todo` and clears all reasons.
- `start` is a real command and requires `actor`.
- `update` applies `sprint` and accepts `expected_version`.
- The five separate list plugin tools are removed in favor of `taskflow_list`.
- The plugin must be regenerated for 0.4.0; mixed minor versions are refused.
- `RESOURCE_CONFLICT` is a new error code.
- Restoring an `in_progress` task returns it as `todo`.
- `reset-timedout` text lines include the previous owner.

## Status values

A task has exactly one of four canonical statuses:

| Status | Meaning |
| --- | --- |
| `todo` | Created, not started |
| `in_progress` | Claimed and leased |
| `done` | Completed |
| `blocked` | Blocked with a reason |

The accepted aliases are exactly these four:

| Alias | Canonical |
| --- | --- |
| `pending` | `todo` |
| `in-progress` | `in_progress` |
| `inprogress` | `in_progress` |
| `completed` | `done` |

`all` is a list filter only. It is never stored and cannot be combined with
another status value.

### Status transitions

| Operation | Allowed source statuses | Result status | Notes |
| --- | --- | --- | --- |
| `add` | — | `todo` | `version = 0` |
| `start` | `todo` | `in_progress` | Requires `actor`; sets the lease |
| `touch` | `in_progress` | `in_progress` | Owner only; unexpired lease only |
| `update` | any | as supplied | Optional compare-and-swap |
| `complete` | any | `done` | Clears the lease |
| `block` | `todo`, `in_progress` | `blocked` | Clears the lease; appends a reason |
| `unblock` | `blocked` | `todo` | Clears reasons and the lease |
| `delete` | any | — | Row moves to `deleted_tasks` |
| `restore` | — | stored status, or `todo` if stored `in_progress` | `version = stored version + 1` |
| `reset-timedout` | `in_progress` | `todo` | Expired lease, or unleased and older than the cutoff |

Any other transition returns `INVALID_STATUS_TRANSITION` with the current
status, the current actor, and the allowed source statuses.

## Concurrency

The integer `version` column is the only compare-and-swap token. `last_updated`
is a display timestamp and is never a token. Every successful write increments
`version` and rewrites `last_updated`.

A caller that needs optimistic concurrency reads a task, keeps its `version`,
and passes `expected_version`:

```sh
taskflow list '{"id":"1"}'
taskflow update '{"id":"1","title":"New title","expected_version":3}'
```

A mismatch returns `RESOURCE_CONFLICT`:

```json
{"status":"error","error_code":"RESOURCE_CONFLICT","message":"Task 1 changed since it was read (expected version 3, current version 5).","conflict":{"reason":"version_mismatch","id":"1","expected_version":3,"current_version":5}}
```

Claims and leases:

- The lease owner is `actor`. A task is leased when it is `in_progress` and
  `lease_until` is set.
- `start` requires `actor`, writes it, and sets `lease_until` to now plus
  `lease_minutes`.
- A claim is one UPDATE with a `status = 'todo'` guard; the database decides the
  winner and the loser gets `INVALID_STATUS_TRANSITION`.
- `lease_minutes` defaults to 30 and must be an integer from 1 to 1440.
- `touch` requires the stored owner and an unexpired lease, extends
  `lease_until`, and never changes status.
- `reset-timedout` resets a leased task only when the lease expired; an unleased
  task is reset only when `last_updated` is older than the `minutes` cutoff.
- A reset keeps `actor` so the previous owner stays reportable.

Storage behavior: one connection per process, and writes serialize inside a
process. `busy_timeout` is 10,000 ms. Write statements retry a bounded number of
times and then fail with a JSON error; read statements rely on `busy_timeout`
alone and do not retry.

## Blocking and restoring

`block` appends its reason to `block_reasons`, a JSON array of strings. A task
holds at most 32 reasons, and each reason is at most 500 bytes. `description` is
never modified, and `lease_until` is cleared.

Older rows may still contain a `[BLOCKED: ...]` note inside `description`. That
text is legacy data and is left as it is; new blocks never add it. Read
`block_reasons` for the current reasons.

`unblock` always restores `todo`, clears `block_reasons`, and clears the lease. A
pre-block lease is stale by definition, so work must be claimed again with
`start`.

`delete` moves a row to `deleted_tasks` with `deleted_on`; `restore` moves it
back, always unleased, with `version` incremented by one. If the ID is already in
use in `tasks`, `restore` returns `RESOURCE_CONFLICT` with `reason:"id_in_use"`.
To list deleted tasks, use `deleted:true`: the envelope adds
`"deleted": true`, each item carries `deleted_on`, ordering is
`deleted_on DESC, id ASC`, and no item carries `lease_until`.

```sh
taskflow list '{"deleted":true,"limit":20}'
```

## Search and stats

`list` search uses a bounded `LIKE` scan with `ESCAPE`, not a full-text index.

- `query` is limited to 256 bytes and 8 terms, joined with AND in the given
  order.
- Each term must contain at least one letter or digit and is matched against
  `title`, `description`, and `id`.
- `%`, `_`, and `\` are escaped and match literally.
- Matching is ASCII-case-insensitive, the SQLite `LIKE` default; the service
  changes no case.
- `block_reason` is a case-insensitive substring match on `block_reasons`,
  limited to 500 bytes, with `%` and `_` literal.

```sh
taskflow list '{"query":"login api","status":["todo","in_progress"]}'
```

Search is not indexed; with 100,000 tasks and a limit of 20 it is expected in the
low to tens of milliseconds on a developer machine. `list` is capped at 100 rows
per call.

`stats` reports `generated_at`, `schema_version`, `tasks` (`total`, `by_status`,
`by_milestone`, `by_sprint`, `by_actor`, `omitted_groups`, `leased`,
`expired_leases`, `age_buckets`, `oldest_created`, `newest_created`),
`deleted_tasks`, `logs` (`total`, `by_category`, `by_actor`, `omitted_groups`,
`oldest_created`, `newest_created`), `database` (`path`, `size_bytes`,
`wal_size_bytes`, `page_count`, `free_pages`), and `usage` (`enabled`, `total`,
`failures`, `by_command`, `by_day`, `by_client`).

## Backup and portability

`taskflow export` writes one JSON document with tasks, deleted tasks, and log
entries; `taskflow import` reads it back. The format is versioned:

```json
{
  "format": "taskflow-export",
  "format_version": 1,
  "exported_at": "2026-12-05T15:00:00Z",
  "schema_version": 3,
  "tasks": [],
  "deleted_tasks": [],
  "logs": []
}
```

- Export requires schema version 3 and returns `INVALID_ARGUMENT` with an
  upgrade message on a v2 database.
- `path:"-"` writes to stdout on export and reads stdin on import.
- An existing output file is overwritten only with `force:true`.
- The import document is limited to 64 MiB.
- `mode:"merge"` inserts absent IDs; `on_conflict` is `error` or `skip`.
- `mode:"replace"` replaces the rows of `tasks` and `deleted_tasks` only, and
  requires `confirm:true`.
- Log rows are never deleted by an import. They merge by ID and existing IDs are
  skipped, so the log stays append-only.
- Imported tasks and deleted tasks are always unleased; a `lease_until` key is
  ignored.
- Any error rolls back the whole transaction.
- `usage_events` is not exported; it is operational metrics, not project data.

```sh
taskflow export '{"path":"backup.json"}'
taskflow import '{"path":"backup.json","mode":"merge"}'
taskflow export '{"path":"-"}' > backup.json
```

Treat an export file as sensitive as the database: it contains full task and log
content.

## Diagnostics

`taskflow doctor` runs these checks, in order:

| Check | What it does | Status rules |
| --- | --- | --- |
| `anchor` | Reports anchor kind, anchor path, and database path | `ok`; an anchor failure exits 2 with plain text |
| `database_open` | Opens read-only and reports the mode | `ok`; `error` only when the file exists but cannot be read |
| `quick_check` | Runs `PRAGMA quick_check` | `ok` when the result is `ok`, else `error` |
| `schema_version` | Compares `PRAGMA user_version` with 3 | `ok` when equal, `warning` when lower; a higher value exits 2 |
| `logs_fts_integrity` | Runs the FTS5 integrity check | `ok`, `error`, or `warning` when skipped |
| `orphan_logs` | Counts non-empty `task_id` values with no matching task | `warning` when greater than 0, never `error` |
| `sizes` | Reports database and WAL sizes, page count, and free pages | `warning` when the WAL is over 16 MiB |
| `writable` | Reports file and directory modes from `os.Stat` | `ok` |

`doctor` reports `read_only_mode` as `rw`, `ro`, or `immutable` so an operator
can see which open mode was used. It performs no data or schema write.

Exit: `0` when `errors` is 0, including when warnings exist; `1` when `errors`
is greater than 0, with the diagnostic document on stdout; `2` with plain text
for anchor, missing-database, or schema-too-new failures.

## Batch mode

`taskflow batch` reads stdin and processes one JSON object per line, UTF-8 with
LF or CRLF line endings:

```json
{"op":"start","doc":{"id":"1","actor":"agent:a"}}
```

- `op` is required and must be one of `add`, `update`, `start`, `touch`,
  `complete`, `block`, `unblock`, `delete`, `restore`, `list`, `log-add`,
  `log-search`, or `log-tail`.
- `doc` is optional only for `list`, `log-search`, and `log-tail`.
- Unknown line keys are ignored; an unknown `op` is a per-line error.
- A blank line is skipped and produces no output.
- A line longer than 1 MiB produces one error response and the rest of that line
  is discarded.
- Each line is atomic: one statement or one transaction. A failed line does not
  change rows of other lines, and lines run sequentially in input order.
- Limits: 1 MiB per line and 100,000 lines per invocation.

Every non-blank line produces exactly one compact JSON line, in order. Success
lines add `line`, the 1-based physical line number. Parse failures set
`error_code` to `INVALID_ARGUMENT`, omit `operation` when the line was not valid
JSON, report the parse position in `message`, and never echo the line content.

Exit: `0` when every line succeeded; `1` when at least one line failed; `2` for
anchor, schema, or stdin-open failures.

## Project log

`taskflow log` keeps an append-only process log in the same database. It records
what ran, what failed, and what was decided and why. Git records what the code
became, so the log does not hold diffs, file contents, or commit messages.

`LOG.md` is retired. TaskFlow does not read, write, or import it, and existing
content is not imported. Use `taskflow log add` instead. The five categories are
`build`, `test`, `error`, `decision`, and `note`; `note` is the default.

```sh
taskflow log add '{"actor":"agent:tester","category":"test","content":"go test ./... passed","task_id":"1"}'
taskflow log search '{"query":"go test","limit":10}'
taskflow log tail '{"limit":5}'
```

- The log is append-only. There is no `log update` and no `log delete`, and no
  CLI or plugin surface can change a stored row.
- Do not copy diffs, file contents, or commit messages into the log.
- Never write secrets, credentials, tokens, or personal data. The log is
  plaintext in the project database.
- `log add` scans content and metadata for token-like patterns and prints one
  advisory warning line to stderr on a match. The scan never blocks the write,
  never includes the matched text, and does not change the exit code. In batch
  mode the warning appears as `"warnings":["POSSIBLE_SECRET"]` in the success
  line.
- `log search` returns excerpts only; `log tail` returns full content and
  metadata.

### Retention

Retention is unlimited by default. No command, plugin tool, or schema trigger
deletes a log row. An operator who has decided to prune uses this procedure
outside TaskFlow:

1. Stop every agent and shell that writes to the project.
2. Run `taskflow export '{"path":"backup-before-prune.json"}'`.
3. With an external `sqlite3` tool, not shipped and not invoked by TaskFlow, run
   `DELETE FROM logs WHERE created < '<RFC3339 cutoff>';` in one transaction.
4. Run `INSERT INTO logs_fts(logs_fts) VALUES('integrity-check');` and require
   success.
5. Run `VACUUM;` to reclaim space.
6. Run `taskflow doctor` and confirm `logs_fts_integrity` is `ok` and the size
   is as expected.

`taskflow stats` and `taskflow doctor` report log size, age, and index health so
the decision is data-driven.

## Telemetry

TaskFlow records local usage counts in the `usage_events` table of the same
database. It is on by default. Stored: one row per day, command, success flag,
error code, and client, with an increment count; the client is `plugin` or
`cli`.

Never stored: content, paths, task IDs, actors, session IDs, user names,
hostnames, or device identifiers. Those values are not parameters of the
recorder.

- Recording happens only for `add`, `update`, `start`, `touch`, `complete`,
  `block`, `unblock`, `delete`, `restore`, `reset-timedout`, `log-add`, `batch`,
  and `import`.
- Read commands record nothing, which keeps a read path from becoming a write
  path, including on a read-only filesystem.
- `batch` records one row for the whole invocation and no per-line rows.
- Set `TASKFLOW_NO_TELEMETRY=1` (or `true`) to disable writes. Reading and
  exporting existing rows still works.
- A telemetry write failure is ignored; the command result and exit code stand.
- TaskFlow makes no network call in any path. No source file imports a network
  package, and a test enforces that. `taskflow telemetry export` writes a file
  that the caller names.

```sh
taskflow telemetry export '{"path":"usage.json"}'
TASKFLOW_NO_TELEMETRY=1 taskflow add '{"id":"1","title":"Implement login","description":"Add login"}'
```

`taskflow stats` reports `usage.enabled` from the same setting; historical rows
remain visible when recording is disabled.

## OpenCode plugin

`taskflow tool-wrapper` generates an OpenCode 2.0 plugin. The plugin
default-exports `Plugin.define`, registers tools through `ctx.tool.transform`,
and runs the taskflow CLI in the session's working directory, so the anchor walk
starts in the right project. It registers exactly 16 tools:

| Tool | CLI path | Required args | Optional args |
| --- | --- | --- | --- |
| `taskflow_add` | `add` | `id`, `title`, `description`, `milestone` | `sprint`, `actor` |
| `taskflow_update` | `update` | `id` | `title`, `description`, `status`, `milestone`, `sprint`, `actor`, `expected_version` |
| `taskflow_start` | `start` | `id`, `actor` | `lease_minutes`, `expected_version` |
| `taskflow_touch` | `touch` | `id`, `actor` | `lease_minutes`, `expected_version` |
| `taskflow_complete` | `complete` | `id` | none |
| `taskflow_block` | `block` | `id`, `reason` | none |
| `taskflow_unblock` | `unblock` | `id` | `description` |
| `taskflow_delete` | `delete` | `id` | none |
| `taskflow_restore` | `restore` | `id` | none |
| `taskflow_list` | `list` | none | `status`, `milestone`, `sprint`, `actor`, `block_reason`, `query`, `sort_by`, `limit`, `offset` |
| `taskflow_reset_timedout` | `reset-timedout` | none | `minutes` |
| `taskflow_stats` | `stats` | none | none |
| `taskflow_doctor` | `doctor` | none | none |
| `taskflow_log_add` | `log add` | `actor`, `content` | `category`, `task_id` |
| `taskflow_log_search` | `log search` | none | `query`, `category`, `actor`, `task_id`, `since`, `until`, `limit`, `offset` |
| `taskflow_log_tail` | `log tail` | none | `category`, `actor`, `task_id`, `since`, `until`, `limit` |

`taskflow_list` takes `status` as an array; omit it for all statuses.
Deleted-task listing is CLI and batch only, so the plugin has no `deleted`
argument. `taskflow_update` requires at least one of `title`, `description`,
`status`, `milestone`, `sprint`, `actor`, or `expected_version`; an ID-only call
fails with `MISSING_ARGUMENT`.

Generate the plugin after every taskflow upgrade:

```sh
taskflow tool-wrapper --output .opencode/plugins/taskflow.ts
```

The plugin embeds the version it was generated with and passes
`TASKFLOW_CLIENT=plugin` and `TASKFLOW_FORMAT=json` to every child process; that
attribution is how usage rows distinguish plugin calls from shell calls.

| Plugin | Binary | Result |
| --- | --- | --- |
| 0.4.0 | 0.4.0 | Works |
| 0.3.0 | 0.4.0 | Refused (minor differs while major is 0); regenerate the plugin |
| 0.4.0 | 0.3.0 | Refused; regenerate the plugin |
| 0.0.0 | any | Version rule disabled; the binary is still probed |

The refusal message ends with the regeneration command:
`taskflow tool-wrapper --output .opencode/plugins/taskflow.ts`.

## Database schema

The schema is versioned by `PRAGMA user_version`, and `internal/db` owns all
DDL; no command runs schema code.

| Version | Contents |
| --- | --- |
| 1 | Baseline `tasks` and `deleted_tasks` tables and their indexes |
| 2 | `logs`, its indexes, the FTS5 `logs_fts` index, and the FTS triggers |
| 3 | `tasks.version`, `tasks.lease_until`, the `blocked_by` to `block_reasons` rename, `deleted_tasks.version` and the same rename, the `status`/`version` and `lease_until` indexes, and `usage_events` |

`tasks` has `id` (primary key), `milestone`, `sprint`, `title`, `description`,
`status`, `actor`, `block_reasons`, `created`, `last_updated`, `version`, and
`lease_until`. `deleted_tasks` has the same columns except `lease_until`, plus
`deleted_on`.

- Migrations are forward-only and applied in order at open time.
- A v1 or v2 database upgrades in place on the first read-write open by any
  command, including `taskflow init`. All task, deleted-task, and log rows
  survive.
- Each migration after the baseline commits its SQL and its `user_version` stamp
  in one transaction; later opens run no DDL.
- A database stamped with a newer version than the binary supports is refused
  with plain text and exit 2; the binary never touches a newer schema.
- `stats`, `doctor`, and `export` open read-only and never migrate.
- Downgrade is not supported. Export before you upgrade a database you intend to
  keep.

Text columns hold RFC3339 UTC seconds, except `version` (integer) and
`block_reasons` (JSON array of strings or `NULL`). `NULL` and `[]` both mean no
reasons. `usage_events` holds counts only.

## Error handling

Structured errors are one compact JSON line on stderr:

```json
{"status":"error","error_code":"<CODE>","message":"<text>"}
```

There are six codes, all with exit 1:

| Code | Meaning |
| --- | --- |
| `INVALID_ARGUMENT` | A field value is malformed or out of range |
| `MISSING_ARGUMENT` | A required field or document is absent |
| `RESOURCE_NOT_FOUND` | The task or log row does not exist |
| `INVALID_STATUS_TRANSITION` | The operation does not accept the current status |
| `UNEXPECTED_ERROR` | An unclassified failure |
| `RESOURCE_CONFLICT` | A version, owner, lease, or identity conflict |

`INVALID_ARGUMENT`:

```json
{"status":"error","error_code":"INVALID_ARGUMENT","message":"Invalid value for limit: 0; expected an integer from 1 to 100","invalid_parameters":{"limit":0}}
```

`MISSING_ARGUMENT`:

```json
{"status":"error","error_code":"MISSING_ARGUMENT","message":"Missing required argument: update field\nUsage: provide at least one of title, description, status, milestone, sprint, actor, or expected_version","missing_parameters":["update field"]}
```

`RESOURCE_NOT_FOUND`:

```json
{"status":"error","error_code":"RESOURCE_NOT_FOUND","message":"No task found with id '99'"}
```

`INVALID_STATUS_TRANSITION`:

```json
{"status":"error","error_code":"INVALID_STATUS_TRANSITION","message":"Task 1 is in 'done' status and cannot be blocked. Only tasks in 'todo' or 'in_progress' status can be blocked.","task":{"id":"1","current_status":"done","actor":"agent:a","allowed_statuses":["todo","in_progress"]}}
```

`UNEXPECTED_ERROR`:

```json
{"status":"error","error_code":"UNEXPECTED_ERROR","message":"database is locked"}
```

`RESOURCE_CONFLICT`; `conflict.reason` is one of `version_mismatch`,
`owner_mismatch`, `lease_expired`, `id_in_use`, or `file_exists`:

```json
{"status":"error","error_code":"RESOURCE_CONFLICT","message":"Task 1 is leased by agent:a; only the lease owner can extend it.","conflict":{"reason":"owner_mismatch","id":"1","current_actor":"agent:a","lease_until":"2026-12-05T15:30:00Z"}}
```

Plain-text failures use exit 2: `taskflow: no .taskflow anchor found` with the
searched chain and a remedy; `<db> is missing` with the `taskflow init` remedy; a
malformed, dangling, or wrong-type pointer with a remedy; and
`taskflow: database schema version <n> is newer than the supported version <m>`
with the upgrade remedy.

`doctor` is the one exception to the stderr rule: it exits 1 with its diagnostic
document on stdout, and no second error line follows.

| Failure | Behavior |
| --- | --- |
| Anchor missing | Plain text, exit 2, no file created |
| Database file missing | Plain text, exit 2 |
| Schema newer than the binary | Plain text, exit 2 |
| Schema older than the binary | Migrated on the next read-write open |
| Lock contention | Bounded retry, then a JSON error with exit 1 |
| Disk full during a write | The transaction rolls back |
| Telemetry write fails | Ignored; the result and exit code stand |
| Plugin version mismatch | The plugin refuses before running a tool |

## Development

Run these from the repository root:

```sh
go test ./...                              # unit and integration tests
go test -tags=integration ./tests/cli/...  # CLI end-to-end tests
go vet ./...                               # static analysis
gofmt -l .                                 # formatting; no output means clean
bash scripts/e2e.sh                        # standalone scripted end-to-end
```

`tests/cli/` carries an `integration` build tag, so those tests do not run under
`go test ./...`. The plugin generator tests need Node.js:

```sh
go test -tags=integration ./internal/generator/...
```

| Path | Responsibility |
| --- | --- |
| `main.go` | Entry point; calls `cmd.Execute()` |
| `cmd/` | Cobra commands, flags, and JSON documents |
| `internal/anchor/` | Anchor resolution by walking up from the working directory |
| `internal/clierr/` | Error types, validation, status normalization |
| `internal/db/` | SQLite layer, migrations, SQL |
| `internal/service/` | Validation and response shaping |
| `internal/telemetry/` | Local usage recorder |
| `internal/generator/` | OpenCode plugin generator |
| `internal/version/` | Version string |
| `tests/integration/` | Integration tests |
| `tests/cli/` | CLI end-to-end tests |

Adding a command: create `cmd/<name>.go` with a package-level command variable;
add business logic in `internal/service/<name>.go` when needed; call
`rootCmd.AddCommand(<name>Cmd)` in that file's `init()`; add tests. Keep the
layer split: `cmd/` parses flags and JSON, `internal/service/` holds logic, and
`internal/db/` holds SQL.

## Release notes

Release notes live in [CHANGELOG.md](CHANGELOG.md). The 0.4.0 entry lists the
added commands, the changed output, the breaking changes, and the fixed issues.

Upgrade steps for 0.4.0:

1. Build or install the 0.4.0 binary.
2. Run `taskflow init` or any write command to migrate a v2 database to v3.
3. Regenerate the plugin with
   `taskflow tool-wrapper --output .opencode/plugins/taskflow.ts`.
