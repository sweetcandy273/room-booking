package gormrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"example.com/roombooking/internal/domain"
)

// maxTxAttempts is the total number of tries for a transaction that hits a deadlock.
const maxTxAttempts = 3

// txOptions is the single place that chooses the isolation level (DB-18).
// READ COMMITTED gives each statement a fresh snapshot, so the overlap check
// after the room lock sees everything the previous lock holder committed, and
// InnoDB takes no gap locks. SQLite (unit tests) keeps its default.
func txOptions(db *gorm.DB) *sql.TxOptions {
	switch db.Name() {
	case "postgres", "mysql":
		return &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	default:
		return nil
	}
}

type errKind int

const (
	kindOther       errKind = iota
	kindRetry               // deadlock / serialization failure: rerun the whole transaction
	kindLockTimeout         // lock wait exceeded: do not retry, report busy
)

// classify inspects driver errors. PG: 40P01 deadlock, 40001 serialization,
// 55P03 lock_not_available. MySQL/MariaDB: 1213 deadlock, 1205 lock wait timeout.
func classify(err error) errKind {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "40P01", "40001":
			return kindRetry
		case "55P03":
			return kindLockTimeout
		}
	}
	var myErr *mysql.MySQLError
	if errors.As(err, &myErr) {
		switch myErr.Number {
		case 1213:
			return kindRetry
		case 1205:
			return kindLockTimeout
		}
	}
	return kindOther
}

// isUniqueViolation also checks raw driver codes in case the *gorm.DB was
// opened without TranslateError (PG 23505, MySQL 1062).
func isUniqueViolation(err error) bool {
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return true
	}
	var myErr *mysql.MySQLError
	return errors.As(err, &myErr) && myErr.Number == 1062
}

// isForeignKeyViolation: PG 23503, MySQL 1452 (child row has no parent).
func isForeignKeyViolation(err error) bool {
	if errors.Is(err, gorm.ErrForeignKeyViolated) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return true
	}
	var myErr *mysql.MySQLError
	return errors.As(err, &myErr) && myErr.Number == 1452
}

type sleepFunc func(ctx context.Context, d time.Duration) error

// sleepCtx waits for d or until ctx is done.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// backoff is 5ms x attempt plus up to 20ms of jitter.
func backoff(attempt int) time.Duration {
	return time.Duration(attempt)*5*time.Millisecond + rand.N(20*time.Millisecond)
}

// retry runs attempt up to maxTxAttempts times while it fails with a
// deadlock/serialization error. A lock timeout or exhausted retries become
// domain.ErrBusy; any other error is returned unchanged.
func retry(ctx context.Context, attempt func() error, sleep sleepFunc) error {
	var last error
	for n := 1; n <= maxTxAttempts; n++ {
		err := attempt()
		if err == nil {
			return nil
		}
		switch classify(err) {
		case kindLockTimeout:
			return fmt.Errorf("%w: lock wait timeout: %w", domain.ErrBusy, err)
		case kindRetry:
			last = err
		default:
			return err
		}
		if n < maxTxAttempts {
			if serr := sleep(ctx, backoff(n)); serr != nil {
				return serr
			}
		}
	}
	return fmt.Errorf("%w: gave up after %d attempts: %w", domain.ErrBusy, maxTxAttempts, last)
}

// lockTimeout bounds how long a booking transaction waits for the room lock.
// Longer waits mean the database is stuck: the caller gets ErrBusy (503).
const lockTimeout = 3 * time.Second

// lockTimeoutSQL returns the statement that applies lockTimeout inside the
// current transaction and the one that undoes it ("" = nothing to undo).
//
//   - PostgreSQL: SET LOCAL is scoped to the transaction and reverts by itself at
//     COMMIT/ROLLBACK, so a pooled connection can never keep it.
//   - MySQL/MariaDB: innodb_lock_wait_timeout has no transaction-scoped form, only
//     SESSION. A session value would outlive the transaction on a pooled
//     connection, so it is reset to the server default before the transaction ends
//     (SET does not wait for locks, so the reset cannot itself time out). Should the
//     reset be skipped (connection error, expired context), the connection merely
//     keeps the same 3 s value that every booking sets again anyway.
//   - SQLite (unit tests) has no lock wait: nothing to set.
//
// The values are constants, never request data.
func lockTimeoutSQL(dialect string) (set, restore string) {
	switch dialect {
	case "postgres":
		return fmt.Sprintf("SET LOCAL lock_timeout = '%dms'", lockTimeout.Milliseconds()), ""
	case "mysql":
		return fmt.Sprintf("SET SESSION innodb_lock_wait_timeout = %d", int(lockTimeout.Seconds())),
			"SET SESSION innodb_lock_wait_timeout = DEFAULT"
	default:
		return "", ""
	}
}

// applyLockTimeout runs the dialect's lock-timeout statement on tx and returns
// the function that restores the session (a no-op where nothing leaks).
func applyLockTimeout(tx *gorm.DB) (restore func(), err error) {
	set, undo := lockTimeoutSQL(tx.Name())
	if set == "" {
		return func() {}, nil
	}
	if err := tx.Exec(set).Error; err != nil {
		return nil, fmt.Errorf("set lock timeout: %w", err)
	}
	return func() {
		if undo != "" {
			_ = tx.Exec(undo).Error // best effort, see lockTimeoutSQL
		}
	}, nil
}

// withTx runs fn in one transaction with the dialect's isolation level and lock
// timeout, retrying the whole transaction on deadlock. fn must be safe to rerun.
func withTx(ctx context.Context, db *gorm.DB, fn func(tx *gorm.DB) error) error {
	opts := txOptions(db)
	return retry(ctx, func() error {
		return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			restore, err := applyLockTimeout(tx)
			if err != nil {
				return err
			}
			defer restore()
			return fn(tx)
		}, opts)
	}, sleepCtx)
}
