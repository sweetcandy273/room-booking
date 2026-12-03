package gormrepo

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"example.com/roombooking/internal/domain"
)

// W-C: the MySQL branch of withTx cannot run without a MySQL server, so these tests
// run the real repository code on SQLite while the dialect reports "mysql" and a
// ConnPool wrapper records every statement and the commit/rollback. The "SET SESSION"
// statements are replaced by a harmless SELECT 1 (SQLite has no such statement).

// mysqlNamed makes GORM treat a SQLite connection as MySQL (db.Name() == "mysql").
type mysqlNamed struct{ gorm.Dialector }

func (mysqlNamed) Name() string { return "mysql" }

type stmtRecorder struct {
	mu        sync.Mutex
	events    []string
	failReset bool // make "SET SESSION ... = DEFAULT" fail
}

func (r *stmtRecorder) add(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *stmtRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

// recPool wraps the real pool. It implements gorm.ConnPoolBeginner only (not
// TxBeginner), so GORM begins transactions through BeginTx below.
type recPool struct {
	gorm.ConnPool
	rec *stmtRecorder
}

func (p *recPool) BeginTx(ctx context.Context, _ *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.ConnPool.(gorm.TxBeginner).BeginTx(ctx, nil) // SQLite: default isolation
	if err != nil {
		return nil, err
	}
	return &recTx{Tx: tx, rec: p.rec}, nil
}

type recTx struct {
	*sql.Tx
	rec *stmtRecorder
}

func (t *recTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	t.rec.add(q)
	if strings.HasPrefix(q, "SET SESSION") {
		if t.rec.failReset && strings.HasSuffix(q, "= DEFAULT") {
			return nil, errors.New("connection reset by peer")
		}
		q = "SELECT 1"
	}
	return t.Tx.ExecContext(ctx, q, args...)
}

func (t *recTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	t.rec.add(q)
	return t.Tx.QueryContext(ctx, q, args...)
}

func (t *recTx) Commit() error   { t.rec.add("COMMIT"); return t.Tx.Commit() }
func (t *recTx) Rollback() error { t.rec.add("ROLLBACK"); return t.Tx.Rollback() }

// newMySQLNamedDB returns a plain SQLite handle (for seeding/reading back) and a
// second handle on the same in-memory database that behaves as MySQL and records.
func newMySQLNamedDB(t *testing.T) (plain, asMySQL *gorm.DB, rec *stmtRecorder) {
	t.Helper()
	plain = newSQLiteDB(t)
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	asMySQL, err := gorm.Open(mysqlNamed{sqlite.Open(dsn)}, &gorm.Config{Logger: logger.Discard, TranslateError: true})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	sqlDB, err := asMySQL.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if got := asMySQL.Name(); got != "mysql" {
		t.Fatalf("dialect = %q, want mysql", got)
	}
	rec = &stmtRecorder{}
	pool := &recPool{ConnPool: asMySQL.ConnPool, rec: rec}
	asMySQL.ConnPool = pool
	asMySQL.Statement.ConnPool = pool // gorm.Open copied the original pool into the base statement
	return plain, asMySQL, rec
}

func kinds(events []string) []string {
	out := make([]string, len(events))
	for i, e := range events {
		switch {
		case strings.HasPrefix(e, "SET SESSION") && strings.HasSuffix(e, "= 3"):
			out[i] = "set"
		case strings.HasPrefix(e, "SET SESSION") && strings.HasSuffix(e, "= DEFAULT"):
			out[i] = "reset"
		case strings.HasPrefix(e, "INSERT"):
			out[i] = "insert"
		case e == "COMMIT" || e == "ROLLBACK":
			out[i] = e
		case strings.Contains(e, "FROM `rooms`") || strings.Contains(e, `FROM "rooms"`):
			out[i] = "lock"
		case strings.Contains(e, "bookings"):
			out[i] = "check"
		default:
			out[i] = e
		}
	}
	return out
}

func TestBookingRepo_Create_MySQLLockTimeoutOrdering(t *testing.T) {
	ctx := context.Background()

	t.Run("set, lock, check, insert, reset, then commit", func(t *testing.T) {
		plain, my, rec := newMySQLNamedDB(t)
		room := seedRoom(t, NewRoomRepo(plain), "order-ok")
		b := newBooking(room, "Somchai", at(0, 9, 0), at(0, 10, 0))
		if err := NewBookingRepo(my).Create(ctx, &b); err != nil {
			t.Fatalf("create: %v", err)
		}
		want := []string{"set", "lock", "check", "insert", "reset", "COMMIT"}
		if got := kinds(rec.snapshot()); !equal(got, want) {
			t.Errorf("statements = %v, want %v\nraw: %v", got, want, rec.snapshot())
		}
	})

	t.Run("failing reset does not fail the booking", func(t *testing.T) {
		plain, my, rec := newMySQLNamedDB(t)
		rec.failReset = true
		room := seedRoom(t, NewRoomRepo(plain), "order-reset-fails")
		b := newBooking(room, "Somchai", at(0, 9, 0), at(0, 10, 0))
		if err := NewBookingRepo(my).Create(ctx, &b); err != nil {
			t.Fatalf("create must succeed when only the reset fails: %v", err)
		}
		if got := kinds(rec.snapshot()); !equal(got, []string{"set", "lock", "check", "insert", "reset", "COMMIT"}) {
			t.Errorf("statements = %v", got)
		}
		stored, err := NewBookingRepo(plain).GetByID(ctx, b.ID)
		if err != nil || stored.RoomID != room {
			t.Errorf("booking not committed: %+v, %v", stored, err)
		}
	})

	t.Run("business error still resets before rollback", func(t *testing.T) {
		plain, my, rec := newMySQLNamedDB(t)
		room := seedRoom(t, NewRoomRepo(plain), "order-overlap")
		mustBook(t, NewBookingRepo(plain), room, at(0, 9, 0), at(0, 10, 0))
		b := newBooking(room, "Other", at(0, 9, 30), at(0, 10, 30))
		if err := NewBookingRepo(my).Create(ctx, &b); !errors.Is(err, domain.ErrBookingOverlap) {
			t.Fatalf("err = %v, want overlap", err)
		}
		want := []string{"set", "lock", "check", "reset", "ROLLBACK"}
		if got := kinds(rec.snapshot()); !equal(got, want) {
			t.Errorf("statements = %v, want %v", got, want)
		}
	})
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
