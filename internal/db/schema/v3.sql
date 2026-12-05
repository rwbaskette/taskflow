-- v3: concurrency tokens, leases, block reasons, and local usage metrics.

ALTER TABLE tasks ADD COLUMN version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN lease_until TEXT;
ALTER TABLE tasks RENAME COLUMN blocked_by TO block_reasons;

ALTER TABLE deleted_tasks ADD COLUMN version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE deleted_tasks RENAME COLUMN blocked_by TO block_reasons;

CREATE INDEX IF NOT EXISTS idx_tasks_status_version ON tasks(status, version);
CREATE INDEX IF NOT EXISTS idx_tasks_lease_until ON tasks(lease_until);

CREATE TABLE IF NOT EXISTS usage_events (
    day        TEXT NOT NULL,
    command    TEXT NOT NULL,
    success    INTEGER NOT NULL,
    error_code TEXT NOT NULL DEFAULT '',
    client     TEXT NOT NULL,
    count      INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (day, command, success, error_code, client)
) WITHOUT ROWID;
