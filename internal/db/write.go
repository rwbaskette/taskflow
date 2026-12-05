package db

// Write-path contention handling. Read paths do not retry.

import (
	"database/sql"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"modernc.org/sqlite"
)

const (
	busyTimeoutMillis   = 10000
	writeRetryAttempts  = 5
	writeRetryBaseDelay = 20 * time.Millisecond
)

// writeTestHook is the package-level test seam: when non-nil it runs before
// each attempt with the 1-based attempt number and a non-nil result is used as
// that attempt's outcome instead of touching the database. It is nil in
// production.
var writeTestHook func(attempt int) error

// retryDelay returns the backoff before the given 1-based attempt:
// writeRetryBaseDelay << (attempt-1), capped at 320 ms, with +/-20% jitter.
func retryDelay(attempt int) time.Duration {
	const maxDelay = 320 * time.Millisecond
	delay := writeRetryBaseDelay << (attempt - 1)
	if delay > maxDelay {
		delay = maxDelay
	}
	jitter := 0.8 + 0.4*rand.Float64()
	return time.Duration(float64(delay) * jitter)
}

// execWrite runs one write statement, retrying SQLITE_BUSY (5) and
// SQLITE_LOCKED (6) with exponential backoff and jitter. It is the only way a
// single-statement write is executed; transaction bodies use tx.Exec and are
// retried as a whole by withWriteTx.
func (db *DB) execWrite(query string, args ...any) (sql.Result, error) {
	if db == nil || db.conn == nil {
		return nil, ErrNilDB
	}

	var lastErr error
	for attempt := 1; attempt <= writeRetryAttempts; attempt++ {
		time.Sleep(retryDelay(attempt))

		if writeTestHook != nil {
			if err := writeTestHook(attempt); err != nil {
				if !isBusyError(err) {
					return nil, err
				}
				lastErr = err
				continue
			}
		}

		res, err := db.conn.Exec(query, args...)
		if err == nil {
			return res, nil
		}
		if !isBusyError(err) {
			return nil, err
		}
		lastErr = err
	}

	return nil, fmt.Errorf("write failed after %d attempts: %w", writeRetryAttempts, lastErr)
}

// withWriteTx runs fn inside one transaction. The whole transaction is retried
// for busy errors because a failed statement aborts it. Statements inside fn
// must use tx.Exec, never db.execWrite.
func (db *DB) withWriteTx(fn func(tx *sql.Tx) error) error {
	if db == nil || db.conn == nil {
		return ErrNilDB
	}

	var lastErr error
	for attempt := 1; attempt <= writeRetryAttempts; attempt++ {
		time.Sleep(retryDelay(attempt))

		if writeTestHook != nil {
			if err := writeTestHook(attempt); err != nil {
				if !isBusyError(err) {
					return err
				}
				lastErr = err
				continue
			}
		}

		err := db.runWriteTx(fn)
		if err == nil {
			return nil
		}
		if !isBusyError(err) {
			return err
		}
		lastErr = err
	}

	return fmt.Errorf("transaction failed after %d attempts: %w", writeRetryAttempts, lastErr)
}

// runWriteTx runs fn in one transaction and commits it. A callback error rolls
// the transaction back and is returned unwrapped so the retry loop and callers
// keep the error identity.
func (db *DB) runWriteTx(fn func(tx *sql.Tx) error) error {
	tx, err := db.conn.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// isBusyError reports SQLITE_BUSY (5) and SQLITE_LOCKED (6), using
// *sqlite.Error from modernc.org/sqlite with a string fallback for wrapped
// errors.
func isBusyError(err error) bool {
	if err == nil {
		return false
	}

	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) {
		switch sqliteErr.Code() {
		case 5, 6: // SQLITE_BUSY, SQLITE_LOCKED
			return true
		}
	}

	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "sqlite_locked") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked")
}
