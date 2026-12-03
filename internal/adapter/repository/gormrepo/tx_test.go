package gormrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	mysqldriver "gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"example.com/roombooking/internal/domain"
)

var (
	errDeadlockPG    = &pgconn.PgError{Code: "40P01"}
	errSerialization = &pgconn.PgError{Code: "40001"}
	errLockTimeoutPG = &pgconn.PgError{Code: "55P03"}
	errUniquePG      = &pgconn.PgError{Code: "23505"}
	errFKPG          = &pgconn.PgError{Code: "23503"}
	errDeadlockMy    = &mysql.MySQLError{Number: 1213}
	errLockTimeoutMy = &mysql.MySQLError{Number: 1205}
	errUniqueMy      = &mysql.MySQLError{Number: 1062}
	errFKMy          = &mysql.MySQLError{Number: 1452}
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want errKind
	}{
		{"pg deadlock", errDeadlockPG, kindRetry},
		{"pg serialization failure", errSerialization, kindRetry},
		{"pg lock not available", errLockTimeoutPG, kindLockTimeout},
		{"mysql deadlock", errDeadlockMy, kindRetry},
		{"mysql lock wait timeout", errLockTimeoutMy, kindLockTimeout},
		{"wrapped pg deadlock", fmt.Errorf("lock room: %w", errDeadlockPG), kindRetry},
		{"wrapped mysql lock timeout", fmt.Errorf("x: %w", errLockTimeoutMy), kindLockTimeout},
		{"pg other code", &pgconn.PgError{Code: "23505"}, kindOther},
		{"mysql other code", &mysql.MySQLError{Number: 1062}, kindOther},
		{"plain error", errors.New("boom"), kindOther},
		{"nil", nil, kindOther},
		{"context canceled", context.Canceled, kindOther},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(tc.err); got != tc.want {
				t.Errorf("classify = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestIsUniqueAndForeignKeyViolation(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantUnique bool
		wantFK     bool
	}{
		{"gorm duplicated key", gorm.ErrDuplicatedKey, true, false},
		{"gorm fk violated", gorm.ErrForeignKeyViolated, false, true},
		{"raw pg unique", errUniquePG, true, false},
		{"raw mysql unique", errUniqueMy, true, false},
		{"raw pg fk", errFKPG, false, true},
		{"raw mysql fk", errFKMy, false, true},
		{"wrapped", fmt.Errorf("x: %w", errUniquePG), true, false},
		{"other", errors.New("x"), false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isUniqueViolation(tc.err); got != tc.wantUnique {
				t.Errorf("isUniqueViolation = %v, want %v", got, tc.wantUnique)
			}
			if got := isForeignKeyViolation(tc.err); got != tc.wantFK {
				t.Errorf("isForeignKeyViolation = %v, want %v", got, tc.wantFK)
			}
		})
	}
}

func TestTxOptions(t *testing.T) {
	sqliteDB, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := sqliteDB.DB()
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	tests := []struct {
		name string
		db   *gorm.DB
		want bool // read committed expected
	}{
		{"postgres", &gorm.DB{Config: &gorm.Config{Dialector: postgres.New(postgres.Config{})}}, true},
		{"mysql", &gorm.DB{Config: &gorm.Config{Dialector: mysqldriver.New(mysqldriver.Config{})}}, true},
		{"sqlite keeps default", sqliteDB, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := txOptions(tc.db)
			if tc.want && (got == nil || got.Isolation != sql.LevelReadCommitted) {
				t.Errorf("opts = %+v, want READ COMMITTED", got)
			}
			if !tc.want && got != nil {
				t.Errorf("opts = %+v, want nil", got)
			}
		})
	}
}

func TestRetry(t *testing.T) {
	noSleep := func(context.Context, time.Duration) error { return nil }
	other := errors.New("boom")
	tests := []struct {
		name         string
		errs         []error // result of each attempt; the last repeats
		wantAttempts int
		wantErr      error // errors.Is target; nil = success
		wantBusy     bool
	}{
		{"success first try", []error{nil}, 1, nil, false},
		{"pg deadlock then success", []error{errDeadlockPG, nil}, 2, nil, false},
		{"serialization twice then success", []error{errSerialization, errSerialization, nil}, 3, nil, false},
		{"mysql deadlock then success", []error{errDeadlockMy, nil}, 2, nil, false},
		{"deadlock every time gives up after 3 as busy", []error{errDeadlockPG}, 3, domain.ErrBusy, true},
		{"pg lock timeout is not retried", []error{errLockTimeoutPG}, 1, domain.ErrBusy, true},
		{"mysql lock timeout is not retried", []error{errLockTimeoutMy}, 1, domain.ErrBusy, true},
		{"domain error passes through unchanged", []error{domain.ErrBookingOverlap}, 1, domain.ErrBookingOverlap, false},
		{"unknown error is not retried", []error{other}, 1, other, false},
		{"request deadline is not retried", []error{fmt.Errorf("lock room: %w", context.DeadlineExceeded)}, 1, context.DeadlineExceeded, false},
		{"deadlock then domain error", []error{errDeadlockPG, domain.ErrBookingOverlap}, 2, domain.ErrBookingOverlap, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n := 0
			err := retry(context.Background(), func() error {
				e := tc.errs[min(n, len(tc.errs)-1)]
				n++
				return e
			}, noSleep)
			if n != tc.wantAttempts {
				t.Errorf("attempts = %d, want %d", n, tc.wantAttempts)
			}
			if tc.wantErr == nil && err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("err = %v, want %v", err, tc.wantErr)
			}
			if got := errors.Is(err, domain.ErrBusy); got != tc.wantBusy {
				t.Errorf("errors.Is(ErrBusy) = %v, want %v", got, tc.wantBusy)
			}
		})
	}
}

func TestRetry_ContextCancelledDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	n := 0
	err := retry(ctx, func() error { n++; return errDeadlockPG }, func(ctx context.Context, d time.Duration) error {
		cancel()
		return sleepCtx(ctx, time.Hour) // must return immediately because ctx is cancelled
	})
	if !errors.Is(err, context.Canceled) || n != 1 {
		t.Errorf("err = %v after %d attempts, want context.Canceled after 1", err, n)
	}
}

func TestBackoffBounds(t *testing.T) {
	for attempt := 1; attempt <= maxTxAttempts; attempt++ {
		lo := time.Duration(attempt) * 5 * time.Millisecond
		for i := 0; i < 50; i++ {
			if d := backoff(attempt); d < lo || d >= lo+20*time.Millisecond {
				t.Fatalf("backoff(%d) = %v, want [%v, %v)", attempt, d, lo, lo+20*time.Millisecond)
			}
		}
	}
}

// M-1: the lock wait is bounded in code, per transaction, so correctness does
// not depend on DSN parameters. PostgreSQL uses SET LOCAL (dies with the
// transaction); MySQL has no transaction-scoped variant, so it is set on the
// session and restored before the connection returns to the pool.
func TestLockTimeoutSQL(t *testing.T) {
	tests := []struct {
		dialect     string
		wantSet     string
		wantRestore string
	}{
		{"postgres", "SET LOCAL lock_timeout = '3000ms'", ""},
		{"mysql", "SET SESSION innodb_lock_wait_timeout = 3", "SET SESSION innodb_lock_wait_timeout = DEFAULT"},
		{"sqlite", "", ""},
		{"unknown", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.dialect, func(t *testing.T) {
			set, restore := lockTimeoutSQL(tc.dialect)
			if set != tc.wantSet || restore != tc.wantRestore {
				t.Errorf("lockTimeoutSQL(%q) = %q, %q; want %q, %q", tc.dialect, set, restore, tc.wantSet, tc.wantRestore)
			}
		})
	}
}

// statementBudget is the number of counted statements one Create may run:
// lock + overlap check + insert, plus the lock-timeout statements of the dialect.
func statementBudget(db *gorm.DB) int64 {
	set, restore := lockTimeoutSQL(db.Name())
	n := int64(3)
	if set != "" {
		n++
	}
	if restore != "" {
		n++
	}
	return n
}

func TestStatementBudget(t *testing.T) {
	pg := &gorm.DB{Config: &gorm.Config{Dialector: postgres.New(postgres.Config{})}}
	my := &gorm.DB{Config: &gorm.Config{Dialector: mysqldriver.New(mysqldriver.Config{})}}
	if got := statementBudget(pg); got != 4 {
		t.Errorf("postgres budget = %d, want 4 (SET LOCAL + 3)", got)
	}
	if got := statementBudget(my); got != 5 {
		t.Errorf("mysql budget = %d, want 5 (SET + 3 + restore)", got)
	}
}
