# AGENTS.md

Guidance for AI coding agents working in this repository.

## Project overview

TaskFlow is a Go task-management CLI. Commands take JSON arguments and store
tasks in a local SQLite database that is found through a `.taskflow` anchor. The
same binary serves humans and agents: humans get text by default, and the
OpenCode plugin sets `TASKFLOW_FORMAT=json` so a model gets machine documents.
The target release is `0.4.0` and the schema is version 3.

## Build commands

| Task | Command |
| --- | --- |
| Build the binary | `go build -o taskflow .` |
| Static analysis | `go vet ./...` |
| Format check | `gofmt -l .` (no output means all files are formatted) |

## Test commands

| Task | Command |
| --- | --- |
| All untagged tests | `go test ./...` |
| Unit tests (`cmd/`) | `go test ./cmd/...` |
| Unit tests (`internal/`) | `go test ./internal/...` |
| Integration tests | `go test ./tests/integration/...` |
| CLI e2e tests (`tests/cli/`) | `go test -tags=integration ./tests/cli/...` |
| Standalone e2e | `bash scripts/e2e.sh` |

`tests/cli/` holds CLI end-to-end tests. The files carry a
`//go:build integration` build tag, so they do not run with `go test ./...`. Run
them with `go test -tags=integration ./tests/cli/...`.

## Architecture map

| Path | Responsibility |
| --- | --- |
| `main.go` | Entry point; calls `cmd.Execute()`. |
| `cmd/add.go` | `add` command. |
| `cmd/update.go` | `update` command, including `expected_version` and `sprint`. |
| `cmd/start.go` | `start` command: the atomic claim with a lease. |
| `cmd/touch.go` | `touch` command: lease extension by the owner. |
| `cmd/complete.go` | `complete` command. |
| `cmd/block.go` | `block` command: `block_reasons`, CAS. |
| `cmd/unblock.go` | `unblock` command: `blocked` → `todo`. |
| `cmd/delete.go` | `delete` command: soft delete into `deleted_tasks`. |
| `cmd/restore.go` | `restore` command: `deleted_tasks` → `tasks`. |
| `cmd/list.go` | `list` command: filters, status array, search, `deleted`. |
| `cmd/reset.go` | `reset-timedout` command: lease-aware reaper. |
| `cmd/stats.go` | `stats` command: read-only counts. |
| `cmd/doctor.go` | `doctor` command: read-only health checks. |
| `cmd/export.go` | `export` command: versioned JSON document. |
| `cmd/import.go` | `import` command: merge/replace. |
| `cmd/batch.go` | `batch` command: JSON lines on stdin. |
| `cmd/telemetry.go` | `telemetry` command group. |
| `cmd/telemetry_export.go` | `telemetry export` subcommand. |
| `cmd/log.go`, `cmd/log_add.go`, `cmd/log_search.go`, `cmd/log_tail.go` | `log` command group and its three subcommands. |
| `cmd/init.go`, `cmd/where.go`, `cmd/version.go`, `cmd/tool-wrapper.go` | Anchor init, anchor report, version, plugin generation. |
| `cmd/output.go` | Global `--format`, `TASKFLOW_FORMAT`, `emitJSON`, `emitDocument`. |
| `cmd/root.go` | Root command, `openDB`, `openReadOnly`, `fatal`, telemetry hooks. |
| `internal/anchor/` | Resolves the `.taskflow` anchor (directory anchor, pointer file, or `TASKFLOW_DIR`) by walking up from the working directory. Zero git involvement. |
| `internal/clierr/` | CLI error types, validation, status alias normalization, log category validation (`ValidateLogCategory`), JSON error output. |
| `internal/db/db.go` | Connection open (`NewDB`, `OpenReadOnly`), pool, pragmas. |
| `internal/db/migrate.go` | Forward-only migrations and `PRAGMA user_version`. |
| `internal/db/operations.go` | Task row types, filters, CRUD, delete, restore, list. |
| `internal/db/claims.go` | `StartTask`, `TouchTask`, `BlockTask`: status-guarded writes. |
| `internal/db/stats.go` | `StatsSnapshot`, schema version, file sizes, integrity checks. |
| `internal/db/portability.go` | Export document read and import transaction. |
| `internal/db/usage.go` | `usage_events` UPSERT and usage snapshot. |
| `internal/db/write.go` | `execWrite`, `withWriteTx`, busy retry and backoff. |
| `internal/db/logs.go` | Append-only log writes and searches. |
| `internal/db/errors.go` | Database error types (`TaskNotFoundError`, `SchemaTooNewError`, ...). |
| `internal/db/schema/v1.sql`, `v2.sql`, `v3.sql` | Embedded schema DDL. |
| `internal/service/tasks.go` | Task input types, add/update/block/unblock/list, `TaskItem`. |
| `internal/service/claims.go` | `StartTask`, `TouchTask`, `RestoreTask`, `mapDBError`. |
| `internal/service/stats.go` | `Stats`, `Doctor`, and their output documents. |
| `internal/service/portability.go` | `Export`, `Import`, document validation. |
| `internal/service/search.go` | `EscapeTaskQuery` for the bounded `LIKE` search. |
| `internal/service/secrets.go` | `ScanForSecrets`, the advisory credential warning. |
| `internal/service/dispatch.go` | `Dispatch`, the batch operation router. |
| `internal/service/logs.go` | Log validation, search, tail shaping. |
| `internal/telemetry/` | Local usage recorder and telemetry export snapshot. No SQL of its own. |
| `internal/generator/` | Generates the OpenCode 2.0 plugin, including the 16 tools. |
| `internal/version/` | Version string (`0.4.0`). |
| `tests/integration/` | Integration tests. |
| `tests/cli/` | CLI e2e tests, including the multi-process claim proof. |
| `scripts/` | `release.sh`, `e2e.sh`, `examples/`. |

Module: `github.com/rwbaskette/taskflow`. Go 1.25. Main dependencies:
spf13/cobra v1.10.2, modernc.org/sqlite v1.50.1.

## Command surface

Every command parses flags and a JSON document, then calls one service function.
The `.go` file holds the Cobra command; the service file holds the rules.

| Command | File | Input |
| --- | --- | --- |
| `taskflow add` | `cmd/add.go` | required JSON |
| `taskflow update` | `cmd/update.go` | required JSON |
| `taskflow start` | `cmd/start.go` | required JSON |
| `taskflow touch` | `cmd/touch.go` | required JSON |
| `taskflow complete` | `cmd/complete.go` | required JSON |
| `taskflow block` | `cmd/block.go` | required JSON |
| `taskflow unblock` | `cmd/unblock.go` | required JSON |
| `taskflow delete` | `cmd/delete.go` | required JSON |
| `taskflow restore` | `cmd/restore.go` | required JSON |
| `taskflow list` | `cmd/list.go` | optional JSON (`{}`) |
| `taskflow reset-timedout` | `cmd/reset.go` | optional JSON (`{}`) |
| `taskflow stats` | `cmd/stats.go` | none |
| `taskflow doctor` | `cmd/doctor.go` | none |
| `taskflow export` | `cmd/export.go` | required JSON |
| `taskflow import` | `cmd/import.go` | required JSON |
| `taskflow batch` | `cmd/batch.go` | JSON lines on stdin |
| `taskflow telemetry export` | `cmd/telemetry_export.go` | required JSON |
| `taskflow log add` | `cmd/log_add.go` | required JSON |
| `taskflow log search` | `cmd/log_search.go` | optional JSON |
| `taskflow log tail` | `cmd/log_tail.go` | optional JSON |
| `taskflow init` | `cmd/init.go` | flags only |
| `taskflow where` | `cmd/where.go` | none |
| `taskflow version` | `cmd/version.go` | none |
| `taskflow tool-wrapper` | `cmd/tool-wrapper.go` | flags only |

`stats`, `doctor`, `where`, `version`, `init`, `tool-wrapper`, and `batch` do not
register `-j/--json`. Every other command takes a positional JSON document, the
`-j/--json` flag, or `-` to read stdin.

## Output contract

- `--format text|json` and `TASKFLOW_FORMAT` select the format. Resolution
  order: the flag, then the env var, then `text`. Values are case-sensitive. An
  unknown value is `INVALID_ARGUMENT` before any database open.
- `list`, `log add`, `log search`, `log tail`, `stats`, `doctor`, `import`, and
  `batch` are always JSON and ignore `--format`.
- `export` and `telemetry export` honor `--format` for the confirmation line;
  with `path:"-"` they print the document to stdout in both modes.
- Field names are `snake_case` everywhere. `has_more` replaces `hasMore` and
  `block_reasons` replaces `BlockedBy`. No command emits PascalCase or camelCase
  keys.
- Timestamps are RFC3339 UTC at second precision (`2006-01-02T15:04:05Z`).
  Text-mode prose keeps the `2006-01-02 15:04:05` display.
- Compact JSON (one line) is used for state-changing commands, `log add`,
  `batch`, and every error. Indented JSON (two spaces) is used for `list`,
  `log search`, `log tail`, `stats`, `doctor`, and export documents.
- Empty collections are `[]`, never `null`. Empty optional strings are omitted.
  Numeric fields are JSON numbers, never strings.
- A state-changing command under `--format json` emits
  `{"status":"ok","operation":"<op>","task":{...TaskItem...}}`. `delete` emits
  `id`, `title`, and `deleted_on`; `reset-timedout` emits `count` and `tasks`.
- Error output is unchanged by `--format`: one compact JSON line on stderr with
  exit 1, or plain text with exit 2.

## Status values and transitions

Valid statuses: `todo`, `in_progress`, `done`, `blocked`. Aliases are
normalized: `pending`, `in-progress`, `inprogress`, `completed`. The value `all`
is accepted as a status filter by `list` only.

| Operation | Allowed source | Result | Notes |
| --- | --- | --- | --- |
| `add` | — | `todo` | `version = 0`. |
| `start` | `todo` | `in_progress` | Requires `actor`; sets the lease. |
| `touch` | `in_progress` | `in_progress` | Owner only, unexpired lease only. |
| `update` | any | as supplied | Last-write-wins unless `expected_version` is given. |
| `complete` | any | `done` | Clears `lease_until`. |
| `block` | `todo`, `in_progress` | `blocked` | Clears the lease; appends to `block_reasons`. |
| `unblock` | `blocked` | `todo` | Clears `block_reasons` and the lease. |
| `delete` | any | — | The row moves to `deleted_tasks`. |
| `restore` | — | stored status, or `todo` when stored `in_progress` | `version = stored version + 1`; always unleased. |
| `reset-timedout` | `in_progress` | `todo` | Expired lease, or unleased and older than the cutoff. |

Any other transition returns `INVALID_STATUS_TRANSITION` with the current
status, the current actor, and `allowed_statuses`. `block_reasons` is a JSON
array of strings, at most 32 reasons of 500 bytes each. `block` never modifies
`description`; pre-0.4.0 `[BLOCKED: ...]` markers stay as they are. `restore`
fails with `RESOURCE_CONFLICT` `id_in_use` when the ID already exists in
`tasks`.

## Concurrency, CAS, and leases

- `version` is the only compare-and-swap token. `last_updated` is display only.
  Every successful write bumps `version` by one.
- `start` is the only claim. It is one `UPDATE` guarded by `status = 'todo'`; the
  database decides the winner. The loser gets `INVALID_STATUS_TRANSITION`.
  `update` with `status:"in_progress"` is last-write-wins and is not a claim.
- The lease owner is `actor`. A task is leased when `status = 'in_progress'` and
  `lease_until IS NOT NULL`.
- `start` requires `actor` and sets `lease_until = now + lease_minutes`.
  `lease_minutes` is an integer 1–1440, default 30
  (`db.DefaultLeaseMinutes = 30`, `db.MaxLeaseMinutes = 1440`).
- `touch` requires `id` and `actor`. It refuses a different owner
  (`RESOURCE_CONFLICT` `owner_mismatch`) and an absent or expired lease
  (`RESOURCE_CONFLICT` `lease_expired`). It never changes status.
- `reset-timedout` resets a leased task only when `lease_until <= now`, and an
  unleased task only when `last_updated < now - minutes`. It keeps `actor`,
  clears `lease_until`, sets `todo`, and bumps `version`. A CAS loss is skipped.
- `expected_version` is optional on `update`, `start`, `touch`, `block`, and
  `unblock`. A mismatch is `RESOURCE_CONFLICT` `version_mismatch` before any
  write. `expected_version` alone on `update` is a legal no-op write that bumps
  `version`.
- The pool is one connection per process (`SetMaxOpenConns(1)`). The DSN
  `busy_timeout` is 10,000 ms. Write statements retry `SQLITE_BUSY` and
  `SQLITE_LOCKED` up to five times with exponential backoff and jitter, then
  fail; read statements do not retry.

## Error codes

Structured errors are one compact JSON line on stderr. Every one uses exit
code 1.

| Code | Meaning |
| --- | --- |
| `INVALID_ARGUMENT` | A field or flag failed validation; carries `invalid_parameters`. |
| `MISSING_ARGUMENT` | A required field is absent; carries `missing_parameters`. |
| `RESOURCE_NOT_FOUND` | The task or log ID does not exist. |
| `INVALID_STATUS_TRANSITION` | The source status does not allow the operation; carries `task` with `id`, `current_status`, `actor`, and `allowed_statuses`. |
| `UNEXPECTED_ERROR` | An unclassified failure, including a final busy-retry failure. |
| `RESOURCE_CONFLICT` | A CAS or identity conflict; carries `conflict` with `reason` (`version_mismatch`, `owner_mismatch`, `lease_expired`, `id_in_use`, `file_exists`). |

Anchor failures, `init`-style failures, a missing database file, and a schema
newer than the binary are plain text on stderr with exit 2. No other condition
uses exit 2.

## Key invariants and conventions

- **Layer separation.** `cmd/` parses flags and validates input only.
  `internal/service/` holds business logic and response shaping.
  `internal/db/` holds SQL and migrations. Do not move logic across these
  layers.
- **Anchor resolution.** The database normally lives at `.taskflow/tasks.db`,
  but a pointer anchor can point the database to another path. TaskFlow walks up
  from the working directory to find a `.taskflow` anchor. The `TASKFLOW_DIR`
  env var overrides discovery. `taskflow init` creates or repairs the anchor.
  Runtime commands never auto-create a missing DB; the `TASKFLOW_DIR` env branch
  is exempt by design and does create the DB.
- **Read-only access.** `stats`, `doctor`, and `export` open with
  `db.OpenReadOnly`, which creates no directory, runs no migration, and uses
  `mode=ro` with an `immutable=1` retry for a read-only filesystem.
  `list`, `log search`, and `log tail` keep `openDB`, so a v2 database still
  upgrades on first use.
- **No CGO.** The SQLite driver is modernc.org/sqlite, a pure-Go driver. Do not
  introduce CGO dependencies.
- **JSON argument style.** Example:

  ```sh
  taskflow add '{"id":"1","title":"...","description":"...","milestone":"v1","sprint":"s1"}'
  ```

- **Append-only log.** The `logs` table is append-only: `internal/db` exposes no
  update or delete function for logs, and no CLI or plugin surface can modify a
  stored row. The log records what was attempted and why; git records what the
  code became, so never copy diffs, file contents, or commit messages into the
  log. Never log secrets, credentials, tokens, or personal data.
- **Adding a new command (checklist).**
  1. Create `cmd/<name>.go`.
  2. Create `internal/service/<name>.go` for business logic when needed.
  3. Call `rootCmd.AddCommand(<name>Cmd)` in the command file's own `init()`.
  4. Register `-j/--json` unless the command takes no JSON document.
  5. Add the canonical operation name to the telemetry allowlist only if it is a
     write.
  6. Add tests, including the command metadata test.

## Project log (`taskflow log`)

`taskflow log` keeps an append-only process log in the same `tasks.db` as the
tasks (`logs` table plus an FTS5 `logs_fts` index). The log records process
facts: what ran, what failed, and what was decided and why. Git records what the
code became, so the log must not copy git diffs, file contents, or commit
messages.

`LOG.md` is retired. TaskFlow does not read, write, or import it, and existing
content will not be imported. Do not create or append to a `LOG.md`; use
`taskflow log add` instead.

All three commands take JSON as a positional argument, with `-j/--json`, or from
stdin with `-`. `log add` requires a document; `log search` and `log tail`
default to `{}`.

| Command | Purpose | Default limit |
| --- | --- | --- |
| `taskflow log add` | Append one process fact and print one compact JSON line. | - |
| `taskflow log search` | Find entries and return excerpts only. | 20 (range 1-100) |
| `taskflow log tail` | Read the newest entries with full content. | 10 (range 1-100) |

`log add` fields: `actor` (required, 1-200 bytes), `content` (required,
1-16384 bytes), `category` (`build`, `test`, `error`, `decision`, `note`;
default `note`), `task_id` (up to 128 bytes), `metadata` (JSON object, up to
4096 bytes), and `created` (RFC3339, at most 24 hours ahead). `id` is generated
as `log-` plus 16 hex characters; a supplied `id` is rejected.

`log add` scans `content` and `metadata` for token-like patterns. A match prints
one compact `POSSIBLE_SECRET` warning on stderr after the success line. The scan
is advisory: it never blocks the write and never prints the matched text.

The log is append-only. There is no `log update` and no `log delete`. Retention
is unlimited by default and pruning is an operator procedure: stop the writers,
run `taskflow export`, delete rows with an external `sqlite3` in one transaction,
run the `logs_fts` integrity check, run `VACUUM`, then confirm with
`taskflow doctor`. `taskflow` never deletes a log row.

## Telemetry and retention

`usage_events` holds one row per `(day, command, success, error_code, client)`.
It stores counts only: no content, no path, no task ID, no actor, no session ID,
no user name, no hostname, and no device identifier. `client` is `plugin` or
`cli`.

- Allowlisted write commands record one row: `add`, `update`, `start`, `touch`,
  `complete`, `block`, `unblock`, `delete`, `restore`, `reset-timedout`,
  `log-add`, `batch`, and `import`. Read commands record nothing, so a read path
  can never become a write path.
- `TASKFLOW_NO_TELEMETRY=1` (or `true`, case-insensitive) disables recording.
  Reading and exporting existing rows still works.
- `TASKFLOW_CLIENT=plugin` attributes a row to the plugin; any other value is
  `cli`.
- Telemetry is local only. No file imports `net`, `net/http`, or `net/url`, and
  `telemetry export` writes only the file the caller names.
- Telemetry is best effort: it never changes stdout, stderr, or the exit code,
  and a write failure is a no-op.

## OpenCode plugin

`taskflow tool-wrapper --output .opencode/plugins/taskflow.ts` generates the
OpenCode 2.0 plugin. It embeds `TASKFLOW_PLUGIN_VERSION` = `0.4.0` and exposes
exactly 16 tools:

| Tool | CLI path |
| --- | --- |
| `taskflow_add` | `add` |
| `taskflow_update` | `update` |
| `taskflow_start` | `start` |
| `taskflow_touch` | `touch` |
| `taskflow_complete` | `complete` |
| `taskflow_block` | `block` |
| `taskflow_unblock` | `unblock` |
| `taskflow_delete` | `delete` |
| `taskflow_restore` | `restore` |
| `taskflow_list` | `list` |
| `taskflow_reset_timedout` | `reset-timedout` |
| `taskflow_stats` | `stats` |
| `taskflow_doctor` | `doctor` |
| `taskflow_log_add` | `log add` |
| `taskflow_log_search` | `log search` |
| `taskflow_log_tail` | `log tail` |

- `taskflow_list` replaces the five `taskflow_list_*` tools. Its `status`
  argument is an array of enums; omit it for all statuses. It lists live tasks
  only. Deleted-task listing (`list '{"deleted":true}'`) is CLI and batch only.
- The plugin sets `TASKFLOW_CLIENT=plugin` and `TASKFLOW_FORMAT=json` in the
  child environment, so a tool call returns machine JSON and its usage row is
  attributed to the plugin.
- The preflight refuses a binary with a different major version, or a different
  minor version while the major version is 0. A `0.0.0` plugin disables the
  version rule but still probes the binary.
- 0.4.0 plugin + 0.4.0 binary works. A 0.3.0 plugin with a 0.4.0 binary, or the
  reverse, is refused with the regeneration message.
- Regenerate the plugin after every upgrade:

  ```sh
  taskflow tool-wrapper --output .opencode/plugins/taskflow.ts
  ```

- The generator's `validSortKeys` slice must stay identical to
  `db.ValidSortKeys`, including `sprint`.

## Schema migrations

`internal/db` owns schema DDL; no `cmd/` code runs it. `NewDB` reads
`PRAGMA user_version` and applies forward-only migrations from
`internal/db/migrate.go`. `schemaVersion` is 3:

- version 1: baseline `tasks` and `deleted_tasks` tables and indexes
  (`schema/v1.sql`);
- version 2: `logs`, its indexes, `logs_fts`, and the FTS triggers
  (`schema/v2.sql`);
- version 3: `tasks.version`, `tasks.lease_until`, the `blocked_by` →
  `block_reasons` rename on both task tables, `deleted_tasks.version`, two new
  indexes, and `usage_events` (`schema/v3.sql`).

The v3 migration has no table rebuild and no `DELETE`, so it preserves every
row apart from the renamed column and the new defaults. `version` starts at 0
for existing rows. A v1 or v2 database upgrades in place on the first read-write
open by any command, including `taskflow init`; later opens run no DDL. Each
migration after the v1 baseline commits its SQL and its `user_version` stamp in
one transaction. The v1 baseline is idempotent, so a crash during it leaves
version 0 and the next open re-runs it safely. A database stamped newer than 3
is refused with `SchemaTooNewError` (plain text, exit 2): upgrade the binary. To
add a schema change, append one entry to `migrations` in
`internal/db/migrate.go` with a new `schema/vN.sql` file.

## Environment notes

- The host platform is Windows (win32).
- Files in `scripts/` are bash scripts (`release.sh`, `e2e.sh`). Run them with
  bash, for example `bash scripts/e2e.sh`.
- `.taskflow/` is local state (anchor and `tasks.db`). Do not commit it.
