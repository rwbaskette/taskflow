#!/usr/bin/env bash
# scripts/e2e.sh — standalone, dependency-free end-to-end test for taskflow.
#
# Complements the Go e2e tests under tests/cli (tag-gated). Requires only
# bash, go, and coreutils. Runs the full task lifecycle plus error paths
# against a throwaway database.
#
# Verified against the code before writing:
#   - Isolation env var is TASKFLOW_DIR (cmd/init.go, internal/db/db.go):
#     when set and non-empty, every command resolves the DB at
#     abs($TASKFLOW_DIR/tasks.db) and the .taskflow anchor walk is skipped
#     entirely, so the repo's own .taskflow anchor can never be touched.
#   - Pinned error codes (internal/clierr/errors.go, cmd/unblock_e2e_test.go):
#     INVALID_STATUS_TRANSITION, RESOURCE_NOT_FOUND, INVALID_ARGUMENT,
#     MISSING_ARGUMENT. Errors print JSON {"status":"error",...} to stderr,
#     exit 1. Anchor errors are plain text, exit 2.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# ---------------------------------------------------------------------------
# Scratch environment: one temp dir for the binary and one for the DB, both
# cleaned up on exit. Kept under $ROOT/tmp so nothing is written outside the
# project tree.
# ---------------------------------------------------------------------------
# tmp/ is gitignored, so a fresh clone does not have it and mktemp would fail.
mkdir -p "$ROOT/tmp"
SCRATCH="$(mktemp -d "${ROOT}/tmp/e2e-scratch.XXXXXX")"
export TASKFLOW_DIR="$SCRATCH/taskflow-data"
trap 'rm -rf "$SCRATCH"' EXIT

BIN="$SCRATCH/taskflow"

# CLI runner: always executes with cwd = scratch dir. TASKFLOW_DIR keeps the
# commands off the repository anchor; calls that deliberately clear it must use
# TF_CWD inside a directory that has its own .taskflow (see the log section).
# Captures merged stdout+stderr into TF_OUT and the exit code into TF_RC.
#
# Two optional knobs, both one-shot: they apply to the next call only and are
# reset immediately, so they cannot leak into a later assertion.
#   TF_STDIN     non-empty -> that text becomes the command's stdin (used by
#                `log add -`).
#   TF_CWD       working directory for the call; empty -> $SCRATCH.
#   TF_NO_ENV_DIR 1 -> clear TASKFLOW_DIR (set it to the empty string, which
#                disables the env branch) inside the subshell, so the .taskflow
#                anchor walk runs from TF_CWD.
TF_RC=0
TF_OUT=""
TF_STDIN=""
TF_CWD=""
TF_NO_ENV_DIR=0
tf() {
  local dir="${TF_CWD:-$SCRATCH}"
  local data="$TF_STDIN"
  local no_env="$TF_NO_ENV_DIR"
  local -a runner=(env)
  TF_RC=0
  TF_STDIN=""
  TF_CWD=""
  TF_NO_ENV_DIR=0
  if [ "$no_env" = "1" ]; then
    # TASKFLOW_DIR= is an empty value, not an unset one; both skip the env
    # branch in every command, so the anchor walk is what resolves the DB.
    runner=(env TASKFLOW_DIR=)
  fi
  # `cd` and the pipeline sit inside the same subshell, so cwd and captured
  # output stay scoped to this one call.
  if [ -n "$data" ]; then
    TF_OUT="$(cd "$dir" && printf '%s' "$data" | "${runner[@]}" "$BIN" "$@" 2>&1)" || TF_RC=$?
  else
    TF_OUT="$(cd "$dir" && "${runner[@]}" "$BIN" "$@" 2>&1)" || TF_RC=$?
  fi
}

# ---------------------------------------------------------------------------
# Assertion helpers (fail fast: echo the failing command and actual output).
# ---------------------------------------------------------------------------
COUNT=0
fail() {
  echo "FAIL: $1" >&2
  echo "  command: $2" >&2
  echo "  exit: $3 (expected $4)" >&2
  echo "  output:" >&2
  printf '%s\n' "$TF_OUT" | sed 's/^/    /' >&2
  exit 1
}

# assert_ok <desc> [grep-pattern] <cmd...> : exit 0, and output matches
# the ERE pattern when one is given.
assert_ok() {
  local desc="$1" pattern="$2"
  shift 2
  tf "$@"
  if [ "$TF_RC" -ne 0 ]; then
    fail "$desc" "$*" "$TF_RC" 0
  fi
  if [ -n "$pattern" ] && ! printf '%s' "$TF_OUT" | grep -qE -- "$pattern"; then
    TF_RC="pattern-miss"
    fail "$desc (pattern: $pattern)" "$*" "no match" "match"
  fi
  COUNT=$((COUNT + 1))
}

# assert_fail <desc> <grep-pattern> <cmd...> : exit non-zero, and output
# matches the ERE pattern (error code, message fragment).
assert_fail() {
  local desc="$1" pattern="$2"
  shift 2
  tf "$@"
  if [ "$TF_RC" -eq 0 ]; then
    TF_RC="zero"
    fail "$desc (expected failure)" "$*" 0 "non-zero"
  fi
  if ! printf '%s' "$TF_OUT" | grep -qE -- "$pattern"; then
    TF_RC="pattern-miss"
    fail "$desc (pattern: $pattern)" "$*" "no match" "match"
  fi
  COUNT=$((COUNT + 1))
}

# ---------------------------------------------------------------------------
# 1. Build the binary once.
# ---------------------------------------------------------------------------
echo "== building taskflow binary =="
(cd "$ROOT" && go build -o "$BIN" .)

# ---------------------------------------------------------------------------
# 2. CLI basics: help and version.
# ---------------------------------------------------------------------------
echo "== help / version =="
assert_ok "--help exits 0" '.' --help
assert_ok "--version exits 0" 'taskflow version' --version
assert_ok "version exits 0" 'taskflow version' version

# ---------------------------------------------------------------------------
# 3. Init: TASKFLOW_DIR set -> creates $TASKFLOW_DIR/tasks.db, no anchor.
# ---------------------------------------------------------------------------
echo "== init =="
assert_ok "init creates the db and prints its path" 'db: .*[\\/]tasks\.db' init

# ---------------------------------------------------------------------------
# 4. Add two tasks; JSON-argument style.
# ---------------------------------------------------------------------------
echo "== add =="
# Note: output is multiline and grep is line-oriented, so each marker
# ("Task added successfully:", "Status: todo") is asserted separately.
assert_ok "add task 1" 'Task added successfully:' \
  add '{"id":"e2e-1","milestone":"e2e-m1","title":"First task","actor":"e2e","description":"Do the first thing"}'
assert_ok "add task 1 status is todo" '"status": "todo"' list '{"id":"e2e-1"}'
assert_ok "add task 2" 'Task added successfully:' \
  add '{"id":"e2e-2","milestone":"e2e-m1","title":"Second task","actor":"e2e","description":"Do the second thing"}'
assert_ok "add task 2 status is todo" '"status": "todo"' list '{"id":"e2e-2"}'

# ---------------------------------------------------------------------------
# 5. List: both tasks present, total 2.
# ---------------------------------------------------------------------------
echo "== list =="
assert_ok "list shows total 2 and both ids" '"total": 2' list '{}'
assert_ok "list contains task 1" '"id": "e2e-1"' list '{}'
assert_ok "list contains task 2" '"id": "e2e-2"' list '{}'

# ---------------------------------------------------------------------------
# 6. Update and complete task 1.
# ---------------------------------------------------------------------------
echo "== update / complete =="
assert_ok "update task 1 title" 'Task updated successfully:' \
  update '{"id":"e2e-1","title":"First task (renamed)"}'
assert_ok "update took effect" 'First task \(renamed\)' list '{"id":"e2e-1"}'
assert_ok "complete task 1" 'Status: done' complete '{"id":"e2e-1"}'
assert_ok "list status=done shows only task 1" '"status": "done"' list '{"status":"done"}'

# ---------------------------------------------------------------------------
# 7. Block / unblock lifecycle on task 2.
# ---------------------------------------------------------------------------
echo "== block / unblock =="
assert_ok "block task 2 with reason" 'Status: blocked' \
  block '{"id":"e2e-2","reason":"waiting on review-777"}'
assert_ok "list status=blocked shows task 2" '"id": "e2e-2"' list '{"status":"blocked"}'
assert_ok "blocked list carries the block reason" 'review-777' list '{"status":"blocked"}'
assert_ok "unblock task 2" 'Task unblocked successfully:' unblock '{"id":"e2e-2"}'
assert_ok "unblock task 2 status is todo" '"status": "todo"' list '{"id":"e2e-2"}'

# Error paths (codes pinned from cmd/unblock_e2e_test.go):
assert_fail "unblock a non-blocked task fails" 'INVALID_STATUS_TRANSITION' unblock '{"id":"e2e-2"}'
assert_fail "unblock a nonexistent task fails" 'RESOURCE_NOT_FOUND' unblock '{"id":"no-such-task"}'

# ---------------------------------------------------------------------------
# 8. Delete task 2 (soft delete), then re-list.
# ---------------------------------------------------------------------------
echo "== delete =="
# One call only: the delete is a soft delete, so a second delete of the
# same id would fail with RESOURCE_NOT_FOUND. Assert both markers here.
assert_ok "delete task 2 (soft delete, shows Deleted On)" 'Deleted On:' delete '{"id":"e2e-2"}'
assert_ok "list shows total 1" '"total": 1' list '{}'
if printf '%s' "$TF_OUT" | grep -q '"id": "e2e-2"'; then
  TF_RC="still-listed"
  fail "deleted task 2 must not appear in list" "list '{}'" 0 0
fi
assert_ok "task 1 survives the delete" '"id": "e2e-1"' list '{}'

# ---------------------------------------------------------------------------
# 9. Error paths: bad JSON, missing required fields.
# ---------------------------------------------------------------------------
echo "== error paths =="
# Invalid JSON: ParseJSON fails; HandleError wraps it as a JSON error body
# ("status":"error") on stderr, exit 1.
assert_fail "list with invalid JSON fails with JSON error" '"status": ?"error"' list '{not json'
# Missing required fields on add: id/title/milestone empty -> INVALID_ARGUMENT;
# missing description -> MISSING_ARGUMENT. Either code is a contract failure.
assert_fail "add with missing title fails" '"status": ?"error"' \
  add '{"id":"e2e-bad","milestone":"m","actor":"a","description":"d"}'
assert_fail "add with missing description fails" 'MISSING_ARGUMENT' \
  add '{"id":"e2e-bad2","milestone":"m","title":"t","actor":"a"}'

# ---------------------------------------------------------------------------
# 10. where: with TASKFLOW_DIR set it reports the env override, walk skipped.
# ---------------------------------------------------------------------------
echo "== where =="
assert_ok "where reports the env-resolved db" 'db: .*[\\/]tasks\.db' where
assert_ok "where reports the env anchor kind" 'anchor: env' where

# ---------------------------------------------------------------------------
# 11. log (SPEC 12.7): add via positional JSON, -j, and stdin; search; tail;
#     error paths; then the old anchor path against an isolated DB copy.
# ---------------------------------------------------------------------------
echo "== log =="
LOG_TERM="flaky-linker"
assert_ok "log add (positional JSON, category build)" '"status":"ok"' \
  log add "{\"actor\":\"e2e\",\"category\":\"build\",\"content\":\"build failed: $LOG_TERM retry exhausted\"}"
assert_ok "log add (-j flag, category decision)" '"status":"ok"' \
  log add -j '{"actor":"e2e","category":"decision","content":"search returns excerpts only; tail returns full content"}'
# One-shot stdin: tf() pipes TF_STDIN to the binary and clears it again.
TF_STDIN='{"actor":"e2e","category":"note","content":"stdin-note-marker added through log add -"}'
assert_ok "log add (stdin via -, category note)" '"status":"ok"' log add -

assert_ok "log search finds the build entry" '"total": 1' log search "{\"query\":\"$LOG_TERM\"}"
assert_ok "log search excerpt carries the query term" "$LOG_TERM" log search "{\"query\":\"$LOG_TERM\"}"
assert_ok "log search returns excerpts, not full entries" '"excerpt"' log search "{\"query\":\"$LOG_TERM\"}"

assert_ok "log tail counts the three entries" '"count": 3' log tail '{}'
assert_ok "log tail returns the stdin entry content" 'stdin-note-marker' log tail '{}'
assert_ok "log tail returns full content" '"content"' log tail '{}'

# Error paths: an unknown category is INVALID_ARGUMENT, a missing actor is
# MISSING_ARGUMENT (both JSON on stderr, exit 1).
assert_fail "log add with an invalid category fails" 'INVALID_ARGUMENT' \
  log add '{"actor":"e2e","category":"docs","content":"bad category"}'
assert_fail "log add without an actor fails" 'MISSING_ARGUMENT' \
  log add '{"category":"note","content":"missing actor"}'

# --- old anchor behavior, isolated -----------------------------------------
# Isolation rationale: with TASKFLOW_DIR unset the .taskflow anchor walk starts
# at the cwd and climbs upward. Run from $SCRATCH (the shared cwd used above)
# the walk would skip the scratch tree and reach the repository anchor, so the
# command would write to the LIVE database at D:\taskflow\.taskflow. The anchor
# test therefore runs inside its own project directory, which has its own
# .taskflow, so the walk stops there and the repository anchor is never reached.
# The project gets a copy of the env-scoped DB: every command above has already
# exited, so tasks.db is complete (the WAL is checkpointed on close) and the
# copy is consistent. TF_NO_ENV_DIR=1 keeps TASKFLOW_DIR empty for these calls.
ANCHOR_DIR="$SCRATCH/anchor-project"
ANCHOR_TERM="anchor-only-marker"
mkdir -p "$ANCHOR_DIR/.taskflow"
# Every CLI process has exited, so the database and any sidecars form a
# consistent set. Copy the WAL and SHM files alongside the database when they
# exist; SQLite replays the WAL when the anchor copy is opened. (A short-lived
# telemetry writer can leave a non-empty WAL even after the command closes.)
cp "$TASKFLOW_DIR/tasks.db" "$ANCHOR_DIR/.taskflow/tasks.db"
if [ -f "$TASKFLOW_DIR/tasks.db-wal" ]; then
  cp "$TASKFLOW_DIR/tasks.db-wal" "$ANCHOR_DIR/.taskflow/tasks.db-wal"
fi
if [ -f "$TASKFLOW_DIR/tasks.db-shm" ]; then
  cp "$TASKFLOW_DIR/tasks.db-shm" "$ANCHOR_DIR/.taskflow/tasks.db-shm"
fi

TF_CWD="$ANCHOR_DIR"; TF_NO_ENV_DIR=1
assert_ok "where resolves the directory anchor" 'anchor: dir' where
TF_CWD="$ANCHOR_DIR"; TF_NO_ENV_DIR=1
assert_ok "where reports the anchor db path" 'db: .*anchor-project.*tasks\.db' where
TF_CWD="$ANCHOR_DIR"; TF_NO_ENV_DIR=1
assert_ok "log add writes through the directory anchor" '"status":"ok"' \
  log add "{\"actor\":\"e2e\",\"category\":\"note\",\"content\":\"$ANCHOR_TERM written through the anchor\"}"
TF_CWD="$ANCHOR_DIR"; TF_NO_ENV_DIR=1
assert_ok "log search finds the anchor-only entry" "$ANCHOR_TERM" log search "{\"query\":\"$ANCHOR_TERM\"}"
TF_CWD="$ANCHOR_DIR"; TF_NO_ENV_DIR=1
assert_ok "the anchor db holds only the new entry" '"total": 1' log search "{\"query\":\"$ANCHOR_TERM\"}"

# The anchor run must not have touched the env-scoped DB: still three entries,
# and the anchor-only term is absent there.
assert_ok "env db still holds exactly three entries" '"total": 3' log search '{}'
tf log search "{\"query\":\"$ANCHOR_TERM\"}"
if printf '%s' "$TF_OUT" | grep -q '"total": 0'; then
  COUNT=$((COUNT + 1))
else
  TF_RC="anchor-leak"
  fail "the anchor run must not write to the env db" "log search '{\"query\":\"$ANCHOR_TERM\"}'" \
    "$TF_RC" '"total": 0'
fi

# ---------------------------------------------------------------------------
# 12. start and claim, touch, block reasons, restore, output formats,
#     diagnostics, portability, batch, and the secret warning.
# ---------------------------------------------------------------------------
echo "== start / touch =="
assert_ok "add task 3 for the claim" 'Task added successfully:' \
  add '{"id":"e2e-3","milestone":"e2e-m1","title":"Claim me","actor":"e2e","description":"claim body"}'
assert_ok "start claims task 3" '"operation":"start"' \
  --format json start '{"id":"e2e-3","actor":"agent:a"}'
assert_fail "a second start loses the claim" 'INVALID_STATUS_TRANSITION' \
  --format json start '{"id":"e2e-3","actor":"agent:b"}'
assert_ok "touch extends the lease" '"operation":"touch"' \
  --format json touch '{"id":"e2e-3","actor":"agent:a"}'
assert_fail "touch by a non-owner fails" 'owner_mismatch' \
  --format json touch '{"id":"e2e-3","actor":"agent:b"}'

echo "== block reasons =="
assert_ok "block an in-progress task" '"operation":"block"' \
  --format json block '{"id":"e2e-3","reason":"waiting on vendor-42"}'
assert_ok "block keeps the description" 'claim body' list '{"id":"e2e-3"}'
if printf '%s' "$TF_OUT" | grep -q '\[BLOCKED'; then
  TF_RC="desc-polluted"
  fail "block must not append [BLOCKED] to the description" "list" 0 0
fi
assert_ok "block_reason filter finds the reason" '"id": "e2e-3"' list '{"block_reason":"vendor-42"}'
assert_ok "unblock task 3" 'Status: todo' unblock '{"id":"e2e-3"}'
assert_ok "unblock returns todo" '"status": "todo"' list '{"id":"e2e-3"}'

echo "== restore =="
assert_ok "delete task 3" 'Deleted On:' delete '{"id":"e2e-3"}'
assert_ok "deleted listing shows the snapshot" '"deleted_on"' list '{"deleted":true}'
assert_ok "restore brings it back" '"operation":"restore"' \
  --format json restore '{"id":"e2e-3"}'
assert_ok "restored task is live" '"id": "e2e-3"' list '{"id":"e2e-3"}'

echo "== format / stats / doctor =="
assert_ok "--format json add" '"operation":"add"' \
  --format json add '{"id":"e2e-4","title":"Format","description":"d"}'
assert_ok "stats reports schema 3" '"schema_version": 3' stats
assert_ok "stats has the usage section" '"usage": \{' stats
assert_ok "doctor exits 0 on a healthy database" '"errors": 0' doctor

echo "== export / import =="
EXPORT_FILE="backup.json"
assert_ok "export writes a document" 'Exported [0-9]+ tasks' export "{\"path\":\"$EXPORT_FILE\"}"
assert_ok "import merge succeeds" '"operation":"import"' import "{\"path\":\"$EXPORT_FILE\",\"on_conflict\":\"skip\"}"

echo "== batch =="
BATCH_INPUT='{"op":"add","doc":{"id":"e2e-5","title":"Batch","description":"d"}}'$'\n''{"op":"start","doc":{"id":"no-such-task","actor":"agent:a"}}'$'\n'
TF_STDIN="$BATCH_INPUT"
assert_fail "batch reports a mixed session" '"line":2' batch
TF_STDIN='{"op":"list","doc":{}}'$'\n'
assert_ok "batch list succeeds" '"line":1' batch
TF_STDIN=''

echo "== secret warning =="
assert_ok "log add warns about a fake token" 'POSSIBLE_SECRET' \
  log add '{"actor":"e2e","content":"credential sk-xxxxxxxxxxxxxxxxxxxx"}'

# New commands must also work through the anchor walk at least once.
TF_CWD="$ANCHOR_DIR"; TF_NO_ENV_DIR=1
assert_ok "stats works through the directory anchor" '"schema_version": 3' stats

# ---------------------------------------------------------------------------
# Summary.
# ---------------------------------------------------------------------------
echo "e2e: ALL PASSED ($COUNT assertions)"
exit 0
