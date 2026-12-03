//go:build integration

package gormrepo

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/infrastructure/database"
	"example.com/roombooking/internal/testutil"
)

// Run against real databases (local only; the suite DROPS and recreates the
// rooms and bookings tables of the target database on every run):
//
//	TEST_PG_DSN="host=localhost user=roombooking password=roombooking dbname=roombooking port=5432 sslmode=disable TimeZone=UTC"
//	TEST_MYSQL_DSN="roombooking:roombooking@tcp(localhost:3306)/roombooking?parseTime=true&loc=UTC&charset=utf8mb4&time_zone=%27%2B00%3A00%27"
//	TEST_MARIADB_DSN=... (same shape, port 3307)
//	go test -tags=integration ./internal/adapter/repository/...
//
// The lock timeout is applied in code inside the booking transaction (tx.go), so
// the DSNs need no lock_timeout / innodb_lock_wait_timeout parameter.
type engine struct {
	name    string
	envDSN  string
	driver  string
	migDir  string // under migrations/
	mariaDB bool
}

var engines = []engine{
	{"postgres", "TEST_PG_DSN", database.DriverPostgres, "postgres", false},
	{"mysql", "TEST_MYSQL_DSN", database.DriverMySQL, "mysql", false},
	{"mariadb", "TEST_MARIADB_DSN", database.DriverMySQL, "mysql", true},
}

const integrationMaxConns = 60

// forEachEngine runs fn once per configured engine. open returns a *gorm.DB on a
// freshly migrated schema (real migrations: down, then up).
func forEachEngine(t *testing.T, fn func(t *testing.T, e engine, open func(testing.TB) *gorm.DB)) {
	t.Helper()
	for _, e := range engines {
		t.Run(e.name, func(t *testing.T) {
			dsn := os.Getenv(e.envDSN)
			if dsn == "" {
				t.Skipf("%s not set", e.envDSN)
			}
			fn(t, e, func(tb testing.TB) *gorm.DB { return openFresh(tb, e, dsn) })
		})
	}
}

func openFresh(tb testing.TB, e engine, dsn string) *gorm.DB {
	tb.Helper()
	db, err := database.Open(database.Config{
		Driver: e.driver, DSN: dsn, MaxOpenConns: integrationMaxConns, MaxIdleConns: integrationMaxConns, Logger: logger.Discard,
	})
	if err != nil {
		tb.Fatalf("open %s: %v", e.name, err)
	}
	tb.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			if err := sqlDB.Close(); err != nil {
				tb.Errorf("close db: %v", err)
			}
		}
	})
	dir := migrationsDir(tb, e)
	testutil.ApplyDownMigrations(tb, db, dir)
	testutil.ApplyMigrations(tb, db, dir)
	return db
}

// migrationsDir returns the real migration directory. MariaDB has no
// utf8mb4_0900_ai_ci, so for it the files are copied with the documented
// substitution (see the header of migrations/mysql/0001_init.up.sql).
func migrationsDir(tb testing.TB, e engine) string {
	tb.Helper()
	src := filepath.Join("..", "..", "..", "..", "migrations", e.migDir)
	if !e.mariaDB {
		return src
	}
	dst := tb.TempDir()
	files, err := filepath.Glob(filepath.Join(src, "*.sql"))
	if err != nil || len(files) == 0 {
		tb.Fatalf("migrations not found in %s: %v", src, err)
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			tb.Fatal(err)
		}
		out := strings.ReplaceAll(string(raw), "utf8mb4_0900_ai_ci", "utf8mb4_unicode_ci")
		if err := os.WriteFile(filepath.Join(dst, filepath.Base(f)), []byte(out), 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	return dst
}

func TestIntegration_RoomRepo(t *testing.T) {
	forEachEngine(t, func(t *testing.T, _ engine, open func(testing.TB) *gorm.DB) { runRoomSuite(t, open) })
}

func TestIntegration_BookingRepo(t *testing.T) {
	forEachEngine(t, func(t *testing.T, _ engine, open func(testing.TB) *gorm.DB) { runBookingSuite(t, open) })
}

// TestIntegration_Schema checks the constraints that only the real migrations carry.
func TestIntegration_Schema(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine, open func(testing.TB) *gorm.DB) {
		db := open(t)
		room := seedRoom(t, NewRoomRepo(db), "schema")
		const ins = "INSERT INTO bookings (room_id, booker_name, start_at, end_at, status, cancelled_at, created_at) VALUES (?, 'x', ?, ?, ?, ?, ?)"
		now := time.Now().UTC()
		tests := []struct {
			name      string
			start     time.Time
			end       time.Time
			status    string
			cancelled any
			room      int64
			wantErr   bool
		}{
			{"valid 15m", at(0, 9, 0), at(0, 9, 15), "active", nil, room, false},
			{"valid 4h", at(1, 9, 0), at(1, 13, 0), "active", nil, room, false},
			{"14m rejected by CHECK", at(2, 9, 0), at(2, 9, 14), "active", nil, room, true},
			{"4h01m rejected by CHECK", at(3, 9, 0), at(3, 13, 1), "active", nil, room, true},
			{"end before start rejected", at(4, 9, 0), at(4, 8, 0), "active", nil, room, true},
			{"unknown status rejected", at(5, 9, 0), at(5, 10, 0), "pending", nil, room, true},
			{"cancelled without cancelled_at rejected", at(6, 9, 0), at(6, 10, 0), "cancelled", nil, room, true},
			{"active with cancelled_at rejected", at(7, 9, 0), at(7, 10, 0), "active", now, room, true},
			{"unknown room rejected by FK", at(8, 9, 0), at(8, 10, 0), "active", nil, room + 1000, true},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				err := db.Exec(ins, tc.room, tc.start, tc.end, tc.status, tc.cancelled, now).Error
				if (err != nil) != tc.wantErr {
					t.Errorf("err = %v, wantErr %v", err, tc.wantErr)
				}
			})
		}

		t.Run("down then up again is clean", func(t *testing.T) {
			dir := migrationsDir(t, e)
			testutil.ApplyDownMigrations(t, db, dir)
			testutil.ApplyMigrations(t, db, dir)
			if _, total, err := NewRoomRepo(db).List(context.Background(), 0, 10); err != nil || total != 0 {
				t.Errorf("after reset: total=%d err=%v", total, err)
			}
		})
	})
}

// TestIntegration_LockTimeoutIsBusy holds the room lock in another transaction
// and expects Create to give up with ErrBusy once the in-code lock timeout fires
// (no DSN parameter involved), then checks the timeout did not leak onto the
// pooled connection.
func TestIntegration_LockTimeoutIsBusy(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine, open func(testing.TB) *gorm.DB) {
		db := open(t)
		room := seedRoom(t, NewRoomRepo(db), "busy")

		holder := db.Begin()
		if holder.Error != nil {
			t.Fatal(holder.Error)
		}
		var locked roomModel
		if err := holder.Select("id").Where("id = ?", room).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&locked).Error; err != nil {
			t.Fatalf("hold lock: %v", err)
		}
		released := false
		release := func() {
			if !released {
				released = true
				_ = holder.Rollback().Error
			}
		}
		t.Cleanup(release)

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		repo := NewBookingRepo(db)
		b := newBooking(room, "S", at(0, 9, 0), at(0, 10, 0))
		start := time.Now()
		err := repo.Create(ctx, &b)
		if !errors.Is(err, domain.ErrBusy) {
			t.Fatalf("err = %v after %v, want ErrBusy", err, time.Since(start))
		}
		t.Logf("gave up with ErrBusy after %v", time.Since(start).Round(time.Millisecond))

		release()
		if err := repo.Create(ctx, &b); err != nil {
			t.Errorf("create after the lock is released: %v", err)
		}
	})
}

// TestIntegration_LockTimeoutDoesNotLeak runs Create on a one-connection pool and
// then reads the connection's own lock-wait setting: it must be back to what the
// session had before (PostgreSQL: a '7s' sentinel set by the test; MySQL: the
// global value, because the repository resets the session variable to DEFAULT).
func TestIntegration_LockTimeoutDoesNotLeak(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine, open func(testing.TB) *gorm.DB) {
		db := open(t)
		sqlDB, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		sqlDB.SetMaxOpenConns(1) // every statement below uses the same connection
		query := "SHOW lock_timeout"
		want := "7s"
		if db.Name() != "mysql" {
			// The DSN may already set lock_timeout (CI and the Makefile use 3000 ms,
			// the same value the booking transaction sets), which would hide a leak.
			// Give the session a distinct sentinel first; SET LOCAL must restore it.
			if err := db.Exec("SET lock_timeout = '7s'").Error; err != nil {
				t.Fatal(err)
			}
		}
		room := seedRoom(t, NewRoomRepo(db), "leak")
		b := newBooking(room, "S", at(0, 9, 0), at(0, 10, 0))
		if err := NewBookingRepo(db).Create(context.Background(), &b); err != nil {
			t.Fatal(err)
		}
		if db.Name() == "mysql" {
			query = "SELECT CAST(@@SESSION.innodb_lock_wait_timeout AS CHAR)"
			if err := db.Raw("SELECT CAST(@@GLOBAL.innodb_lock_wait_timeout AS CHAR)").Scan(&want).Error; err != nil {
				t.Fatal(err)
			}
		}
		var got string
		if err := db.Raw(query).Scan(&got).Error; err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("lock wait setting after Create = %q, want the session value from before Create %q (leaked)", got, want)
		}
	})
}
