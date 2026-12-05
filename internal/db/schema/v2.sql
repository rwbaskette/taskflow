-- Project log table (SPEC 6.1). Ordinary rowid table; FTS5 external content needs rowid.
CREATE TABLE IF NOT EXISTS logs (
    id       TEXT PRIMARY KEY,
    created  TEXT NOT NULL,
    actor    TEXT NOT NULL,
    task_id  TEXT,
    category TEXT NOT NULL,
    content  TEXT NOT NULL,
    metadata TEXT
);

CREATE INDEX IF NOT EXISTS idx_logs_created           ON logs(created);
CREATE INDEX IF NOT EXISTS idx_logs_category_created  ON logs(category, created);
CREATE INDEX IF NOT EXISTS idx_logs_task_id           ON logs(task_id);

CREATE VIRTUAL TABLE IF NOT EXISTS logs_fts USING fts5(
    content,
    content='logs',
    content_rowid='rowid',
    tokenize='porter unicode61'
);

CREATE TRIGGER IF NOT EXISTS logs_ai AFTER INSERT ON logs BEGIN
    INSERT INTO logs_fts(rowid, content) VALUES (new.rowid, new.content);
END;

CREATE TRIGGER IF NOT EXISTS logs_ad AFTER DELETE ON logs BEGIN
    INSERT INTO logs_fts(logs_fts, rowid, content) VALUES ('delete', old.rowid, old.content);
END;

CREATE TRIGGER IF NOT EXISTS logs_au AFTER UPDATE ON logs BEGIN
    INSERT INTO logs_fts(logs_fts, rowid, content) VALUES ('delete', old.rowid, old.content);
    INSERT INTO logs_fts(rowid, content) VALUES (new.rowid, new.content);
END;

INSERT INTO logs_fts(logs_fts) VALUES('rebuild');
