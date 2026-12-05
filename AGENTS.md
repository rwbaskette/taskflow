# AGENTS.md

Guidance for AI coding agents working in this repository.

## Project overview

TaskFlow is a Go task-management CLI. Commands take JSON arguments and store tasks in a local SQLite database that is found through a `.taskflow` anchor.

## Build commands

| Task | Command |
| --- | --- |
| Build the binary | `go build -o taskflow .` |
| Static analysis | `go vet ./...` |

## Test commands

| Task | Command |
| --- | --- |
| All untagged tests | `go test ./...` |
| Unit tests (`cmd/`) | `go test ./cmd/...` |
| Unit tests (`internal/`) | `go test ./internal/...` |
| Integration tests | `go test ./tests/integration/...` |
| CLI e2e tests (`tests/cli/`) | `go test -tags=integration ./tests/cli/...` |
| Standalone e2e | `bash scripts/e2e.sh` |

`tests/cli/` holds CLI end-to-end tests. The files carry a `//go:build integration` build tag, so they do not run with `go test ./...`. Run them with `go test -tags=integration ./tests/cli/...`.

## Lint/format commands

| Task | Command |
| --- | --- |
| Check formatting | `gofmt -l .` (no output means all files are formatted) |
| Static analysis | `go vet ./...` |

## Architecture map

| Path | Responsibility |
| --- | --- |
| `main.go` | Entry point; calls `cmd.Execute()` |
| `cmd/` | Cobra command implementations (add, update, complete, block, unblock, delete, list, log, reset-timedout, init, where, version, tool-wrapper). `log` has `add`, `search`, and `tail` subcommands. Most commands have a `*_test.go` file. Status alias normalization lives here and in `internal/clierr/`. |
| `internal/anchor/` | Resolves the `.taskflow` anchor (directory anchor or pointer file) by walking up from the working directory. Zero git involvement. |
| `internal/clierr/` | CLI error types, validation, status alias normalization, log category validation (`ValidateLogCategory`), JSON error output |
| `internal/db/` | SQLite layer: `db.go`, `migrate.go`, `operations.go`, `logs.go`, `errors.go`; forward-only migrations embed `schema/v1.sql` and `schema/v2.sql` and track `PRAGMA user_version`. Uses modernc.org/sqlite (pure Go, no CGO). Soft-delete via the `deleted_tasks` table. The append-only `logs` table has an FTS5 `logs_fts` index. |
| `internal/service/` | Business logic: task state transitions, JSON parsing, log validation and response shaping |
| `internal/generator/` | Generates the OpenCode 2.0 plugin (used by the `tool-wrapper` command), including the three `taskflow_log_*` tools |
| `internal/version/` | Version string |
| `tests/integration/` | Integration tests |
| `tests/cli/` | CLI e2e tests |
| `scripts/` | `release.sh`, `e2e.sh`, `examples/` |

Module: `github.com/rwbaskette/taskflow`. Go 1.25. Main dependencies: spf13/cobra v1.10.2, modernc.org/sqlite v1.50.1.

## Key invariants and conventions

- **Layer separation.** `cmd/` parses flags and validates input only. `internal/service/` holds business logic. `internal/db/` holds SQL. Do not move logic across these layers.
- **Error contract.** JSON error output uses exit code 1. Anchor and init-style errors are plain text and use exit code 2.
- **Status values.** Valid statuses: `todo`, `in_progress`, `done`, `blocked`. Aliases are normalized: `pending`, `in-progress`, `inprogress`, `completed`. The value `all` is accepted as a status filter by `list` only.
- **Anchor resolution.** The database normally lives at `.taskflow/tasks.db`, but a pointer anchor can point the database to another path. TaskFlow walks up from the working directory to find a `.taskflow` anchor. The `TASKFLOW_DIR` env var overrides discovery. `taskflow init` creates or repairs the anchor. Runtime commands never auto-create a missing DB; the `TASKFLOW_DIR` env branch is exempt by design and does create the DB.
- **No CGO.** The SQLite driver is modernc.org/sqlite, a pure-Go driver. Do not introduce CGO dependencies.
- **JSON argument style.** Commands take JSON arguments. Example:

  ```sh
  taskflow add '{"id":"1","title":"...","description":"...","milestone":"v1"}'
  ```

  Commands support the `-j` flag and `-` to read from stdin.
- **Append-only log.** The `logs` table is append-only: `internal/db` exposes no update or delete function for logs and no CLI or plugin surface can modify a stored row. The log records what was attempted and why; git records what the code became, so never copy diffs, file contents, or commit messages into the log. Never log secrets, credentials, tokens, or personal data.
- **Adding a new command (checklist).**
  1. Create `cmd/<name>.go`.
  2. Optionally create `internal/service/<name>.go` for business logic.
  3. Call `rootCmd.AddCommand(<name>Cmd)` in the command file's own `init()`.
  4. Add tests.
- **tool-wrapper plugin version coupling.** `taskflow tool-wrapper --output .opencode/plugins/taskflow.ts` generates an OpenCode 2.0 plugin. The plugin embeds the taskflow version and refuses mismatched major versions (and mismatched minor versions while the major version is 0). Keep `internal/version/` and `internal/generator/` consistent.

## Project log (`taskflow log`)

`taskflow log` keeps an append-only process log in the same `tasks.db` as the tasks (`logs` table plus an FTS5 `logs_fts` index). The log records process facts: what ran, what failed, and what was decided and why. Git records what the code became, so the log must not copy git diffs, file contents, or commit messages.

`LOG.md` is retired. TaskFlow does not read, write, or import it, and existing content will not be imported. Do not create or append to a `LOG.md`; use `taskflow log add` instead.

All three commands take JSON as a positional argument, with `-j/--json`, or from stdin with `-`. `log add` requires a document; `log search` and `log tail` default to `{}`.

### Commands

| Command | Purpose | Default limit |
| --- | --- | --- |
| `taskflow log add` | Append one process fact and print one compact JSON line. | - |
| `taskflow log search` | Find entries and return excerpts only. | 20 (range 1-100) |
| `taskflow log tail` | Read the newest entries with full content. | 10 (range 1-100) |

### `log add`

Fields:

| Field | Required | Rules |
| --- | --- | --- |
| `actor` | yes | Trimmed, 1-200 bytes. Free-form identity such as `agent:tester`. |
| `content` | yes | 1-16384 bytes. Trailing whitespace is removed; leading whitespace is kept. |
| `category` | no | One of `build`, `test`, `error`, `decision`, `note`. Default `note`. Normalized to lowercase. |
| `task_id` | no | Up to 128 bytes. Not checked for existence. |
| `metadata` | no | JSON object only, stored compactly, up to 4096 bytes. |
| `created` | no | RFC3339 timestamp, normalized to UTC seconds. Rejected if more than 24 hours in the future. |
| `id` | never | Generated by taskflow as `log-` plus 16 hex characters. A supplied `id` is rejected. |

```sh
taskflow log add '{"actor":"build-agent","category":"error","task_id":"12","content":"go build failed: undefined: sqlite3.FTS5","metadata":{"exit_code":1}}'
```

Success output is one compact JSON line; `task_id` is omitted when absent:

```json
{"status":"ok","id":"log-9f2c1a7b4d3e6a10","created":"2026-12-05T14:22:31Z","category":"error","task_id":"12"}
```

### `log search`

Fields: `query`, `category`, `actor`, `task_id`, `since`, `until`, `limit` (default 20), and `offset` (default 0, range 0-100000). `since` and `until` are inclusive RFC3339 bounds. Query terms are plain words joined with AND; the raw query is limited to 512 bytes and FTS5 syntax is not exposed. An empty document lists the newest entries.

```sh
taskflow log search '{"query":"linker error","category":"build","task_id":"12"}'
taskflow log search '{}'    # newest 20 entries, excerpts only
```

Output is indented JSON. Entries carry `id`, `created`, `actor`, `task_id`, `category`, `excerpt`, and `content_length`; `score` appears only when `query` is non-empty (lower is better). No full content or metadata is returned. Excerpts surround matched terms with `«` and `»` and use `…` for elided text.

```json
{
  "entries": [
    {
      "id": "log-9f2c1a7b4d3e6a10",
      "created": "2026-12-05T14:22:31Z",
      "actor": "build-agent",
      "task_id": "12",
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

### `log tail`

Fields: `category`, `actor`, `task_id`, `since`, `until`, and `limit` (default 10). There is no offset; use search for paging. Entries are newest first.

```sh
taskflow log tail '{"task_id":"12","category":"error","limit":5}'
```

Output is indented JSON with full `content` and `metadata` as a JSON string. `count` is the number of returned entries; `has_more` shows that older entries exist.

```json
{
  "entries": [
    {
      "id": "log-9f2c1a7b4d3e6a10",
      "created": "2026-12-05T14:22:31Z",
      "actor": "build-agent",
      "task_id": "12",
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

### Rules

- **Append-only.** There is no `log update` and no `log delete`. No CLI or plugin tool can change a stored entry.
- **No diffs.** Do not store diffs, file contents, or commit messages. Git already stores them.
- **No secrets.** Never write credentials, tokens, API keys, or personal data. The log is plaintext in the project database.

### Plugin tools

The generated plugin exposes `taskflow_log_add`, `taskflow_log_search`, and `taskflow_log_tail` (CLI paths `log add`, `log search`, `log tail`). `taskflow_log_add` accepts `actor`, `content`, `category`, and `task_id`; `metadata` and `created` are CLI-only.

`internal/version/VERSION` is `0.3.0`. The generated plugin embeds that version and refuses a binary with a different major version, or a different minor version while the major version is 0. After upgrading taskflow, regenerate the plugin:

```sh
taskflow tool-wrapper --output .opencode/plugins/taskflow.ts
```

An old `0.2.0` plugin against a `0.3.0` binary (or the reverse) fails the version preflight and reports that the plugin must be regenerated.

### Schema migrations

`internal/db` owns schema DDL; no `cmd/` code runs it. `NewDB` reads `PRAGMA user_version` and applies forward-only migrations from `internal/db/migrate.go`. `schemaVersion` is 2:

- version 1: baseline `tasks` and `deleted_tasks` tables and indexes (`schema/v1.sql`);
- version 2: `logs`, its indexes, `logs_fts`, and the FTS triggers (`schema/v2.sql`).

Each migration after the baseline commits its SQL and its `user_version` stamp in one transaction; the v1 baseline is idempotent, so a crash during it leaves version 0 and the next open re-runs it safely. A v1 database upgrades in place on first open and keeps all task and soft-deleted rows; later opens run no DDL. A database stamped with a newer version is refused with `SchemaTooNewError` (plain text, exit 2): upgrade the taskflow binary. To add a schema change, append one entry to `migrations` in `internal/db/migrate.go` with a new `schema/vN.sql` file.

## Environment notes

- The host platform is Windows (win32).
- Files in `scripts/` are bash scripts (`release.sh`, `e2e.sh`). Run them with bash, for example `bash scripts/e2e.sh`.
- `.taskflow/` is local state (anchor and `tasks.db`). Do not commit it.