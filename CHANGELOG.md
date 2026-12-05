# Changelog

All notable changes to TaskFlow are recorded here. The format follows the four
groups Added, Changed, Breaking, and Fixed. Breaking entries use the numbering
of the release specification, section 15.3.

## 0.4.0 — 2026-12-05

TaskFlow 0.4.0 makes the task state machine safe for several concurrent agents,
puts the agent-facing output on one machine contract, and adds the read,
diagnostic, portability, batch, and telemetry features that operators asked for.
The database schema moves to version 3.

### Added

- **Atomic start with leases.** New `taskflow start` command. It claims a
  `todo` task with one guarded `UPDATE`, so exactly one caller wins. It requires
  `actor`, writes that actor as the lease owner, and sets `lease_until` from
  `lease_minutes` (integer 1–1440, default 30). Two new task fields, `version`
  and `lease_until`, carry the token and the lease.
- **`taskflow touch`.** Extends the lease of the current owner. It requires
  `id` and `actor`, accepts `lease_minutes` and `expected_version`, and never
  changes status.
- **`taskflow restore` and deleted-task listing.** A soft-deleted task can be
  moved back into `tasks`. `taskflow list '{"deleted":true}'` lists the
  `deleted_tasks` snapshot instead of live tasks.
- **`expected_version` compare-and-swap.** `update`, `start`, `touch`, `block`,
  and `unblock` accept an optional `expected_version`. A mismatch fails with
  `RESOURCE_CONFLICT` and `conflict.reason: "version_mismatch"`.
- **`RESOURCE_CONFLICT` error code.** One new code, exit 1, for version
  mismatches, wrong lease owners, expired leases, duplicate IDs, restore onto an
  in-use ID, import conflicts, and `export`/`telemetry export` refusing to
  overwrite a file.
- **`sprint` on add, update, and list.** The `sprint` column was indexed but
  unreachable in 0.3.0. It is now a writable, filterable, and sortable field
  (trimmed, 1–64 bytes, no control characters).
- **Status arrays in `list`.** `status` accepts one status, `all`, or an array
  of up to four statuses. Aliases are normalized. `all` may appear only alone.
- **Bounded task search.** `list` accepts `query`: up to 256 bytes and eight
  terms, matched with an escaped `LIKE` against `title`, `description`, and
  `id`.
- **`taskflow stats`.** Read-only counts for tasks, statuses, milestones,
  sprints, actors, leases, age buckets, deleted tasks, logs, database size,
  pages, and usage events.
- **`taskflow doctor`.** Read-only checks for the anchor, database open mode,
  `PRAGMA quick_check`, schema version, `logs_fts` integrity, orphan log
  references, and file sizes. Exit 0 when there are no errors, 1 when errors
  exist, 2 for anchor, missing-file, and schema-too-new failures.
- **`taskflow export` and `taskflow import`.** A versioned
  `taskflow-export`/1 JSON document with tasks, deleted tasks, and logs.
  `import` supports `merge` and `replace` modes, `on_conflict` `error` or
  `skip`, and requires `confirm:true` for `replace`. Imports never delete log
  rows.
- **`taskflow batch`.** JSON-lines mode on stdin. One compact JSON response line
  per non-blank input line, in input order, with the 1-based line number. A
  failed line does not stop later lines.
- **Local telemetry and `taskflow telemetry export`.** One `usage_events` row
  per day, command, success flag, error code, and client. Counts only: no
  content, path, task ID, actor, session, hostname, or device identifier.
- **Advisory secret warning on `log add`.** The content and metadata are
  scanned for token-like patterns. A match prints one compact
  `POSSIBLE_SECRET` warning on stderr after the success line. The write is
  never blocked and the matched text is never printed.
- **`block_reasons`.** Blocking stores its reasons in a JSON array in a
  dedicated column, and `list` can filter on `block_reason`.
- **Plugin with 16 tools.** The OpenCode plugin now exposes 16 tools instead of
  15: `add`, `update`, `start`, `touch`, `complete`, `block`, `unblock`,
  `delete`, `restore`, `list`, `reset_timedout`, `stats`, `doctor`, `log_add`,
  `log_search`, and `log_tail`.

### Changed

- **Block reasons no longer pollute `description`.** `block` appends the reason
  to `block_reasons` only. Rows that already carry a `[BLOCKED: ...]` marker
  keep it.
- **`unblock` restores `todo`.** It clears every block reason and the lease,
  and it keeps the stored actor.
- **`reset-timedout` honors leases and reports the previous owner.** It resets
  a leased task only when the lease has expired, and an unleased task only when
  `last_updated` is older than the `minutes` cutoff. The text lines and the JSON
  `tasks` array include `previous_owner`, `previous_status`,
  `previous_last_updated`, and `previous_version`.
- **Schema version 3.** New `version` and `lease_until` columns, the
  `blocked_by` → `block_reasons` rename on `tasks` and `deleted_tasks`, and the
  new `usage_events` table. The migration runs in place on the first read-write
  open and keeps every task, deleted-task, and log row.
- **One machine output contract.** JSON uses snake_case field names, RFC3339
  UTC timestamps, `has_more` instead of `hasMore`, JSON numbers for numeric
  fields, `[]` for empty collections, and one `TaskItem` shape for `list` and
  every state-changing command.
- **One global output mode.** `--format text|json` and the `TASKFLOW_FORMAT`
  environment variable select the format. Text stays the default for a human
  shell; the plugin sets `TASKFLOW_FORMAT=json`.
- **`list` limits are 1–100.** `limit` defaults to 20 and rejects `0`,
  negatives, and values above 100. `offset` is 0–100000.
- **`log add` warns about possible credentials.** The warning is advisory and
  the entry is always written.
- **`AGENTS.md` and `README.md` describe 0.4.0.** The architecture map, command
  surface, schema section, output contract, error codes, concurrency rules, and
  plugin section are updated.

### Breaking

1. `list` output field names move from PascalCase to snake_case, `hasMore`
   becomes `has_more`, and list timestamps become RFC3339 UTC.
2. `list` `limit` is capped at 100 and `0` is rejected.
3. `block` no longer appends `[BLOCKED: ...]` to `description`; the reason lives
   in `block_reasons`. Existing rows keep any marker they already have.
4. `blocked_by` is renamed `block_reasons` in JSON output and input.
5. `unblock` always restores `todo` and clears all reasons.
6. `start` is a real command and requires `actor`; the plugin tool of the same
   name changes its required arguments.
7. `update` applies `sprint`; a document that previously sent `sprint`
   expecting it to be ignored now changes the row.
8. `update` accepts `expected_version`; without it, behavior is last-write-wins
   plus a version bump.
9. The five `taskflow_list_*` plugin tools are removed in favor of
   `taskflow_list`.
10. The plugin must be regenerated for `0.4.0`; mixed minor versions are
    refused.
11. A new `RESOURCE_CONFLICT` code appears for CAS and identity conflicts.
12. `restore` of an `in_progress` task returns it as `todo`.
13. `reset-timedout` text lines now include the previous owner.

Deleted-task listing is CLI and batch only. The plugin `taskflow_list` tool
lists live tasks only, because the template supports only string, number, enum,
and array arguments.

#### Plugin compatibility

| Plugin version | Binary version | Result |
| --- | --- | --- |
| 0.4.0 | 0.4.0 | Works. |
| 0.3.0 | 0.4.0 | Refused. The minor version differs while the major version is 0. The message ends with the regeneration instruction. |
| 0.4.0 | 0.3.0 | Refused, with the same message. |
| 0.0.0 | Any | The version rule is disabled; the binary is still probed. |

The version preflight refuses a mismatched major version, or a mismatched minor
version while the major version is 0. Regenerate the plugin after every
upgrade:

```sh
taskflow tool-wrapper --output .opencode/plugins/taskflow.ts
```

#### Upgrade

1. Upgrade the `taskflow` binary.
2. Migrate the database. `taskflow init`, or any write command, upgrades a v2
   database to v3 in place on the first read-write open. A schema version 4 or
   higher is refused with plain text and exit 2; upgrade the binary instead.
3. Regenerate the plugin with the command above. A 0.3.0 plugin does not run
   against a 0.4.0 binary.

Downgrade is not supported. Run `taskflow export` before you upgrade a database
that you intend to keep.

`LOG.md` is retired. TaskFlow does not read, write, or import it. Use
`taskflow log add` instead.

### Fixed

- **Lost claims.** Two agents that start one task no longer both succeed.
  `start` is one guarded `UPDATE` with `status = 'todo'`; the database decides
  the winner, and the loser gets `INVALID_STATUS_TRANSITION`.
- **Timestamp as a CAS token.** `last_updated` is display only. The `version`
  column is the only compare-and-swap token, so two writes inside one second are
  distinguishable.
- **Unsafe reaper.** `reset-timedout` no longer resets a live agent's task. It
  resets a lease only after expiry, and it skips a task that a concurrent write
  changed.
- **`done` → `blocked` transition.** `block` accepts only `todo` and
  `in_progress`; `done` and `blocked` return `INVALID_STATUS_TRANSITION`.
- **Unreachable soft deletes.** `restore` and `list '{"deleted":true}'` read the
  `deleted_tasks` table, so a mistaken delete is recoverable from the CLI.
- **Unstable machine output.** PascalCase keys, `hasMore`, and
  space-separated timestamps are gone. Every document is snake_case, RFC3339
  UTC, and either one compact line or an indented document by contract.
- **Lock contention.** The DSN `busy_timeout` rises from 5000 ms to 10000 ms,
  and write statements retry `SQLITE_BUSY` and `SQLITE_LOCKED` up to five times
  with exponential backoff and jitter, then fail with a JSON error and exit 1.
  Read statements do not retry.

### Verification

0.4.0 final verification, measured on Windows:

- Generated plugin: **22,691 bytes** (0.3.0 was 22,746), **16 tools**.
- Merged `taskflow_list` registration: **1,892 bytes** (limit 2,000).
- Two-process claim (`TestStartCLI_TwoProcessesSingleWinner`): two concurrent
  `taskflow start` processes on one database produced **exactly one exit 0 and
  one `INVALID_STATUS_TRANSITION` exit 1**.
- `go build -o taskflow .`, `go vet ./...`, `gofmt -l .`, `go test ./...`,
  `go test -tags=integration ./tests/cli/...`, and `bash scripts/e2e.sh`
  (72 assertions) all pass.
