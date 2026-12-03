package gormrepo

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/testutil"
)

// newSQLiteDB gives each test an isolated in-memory DB. The same suites run on
// real PostgreSQL and MySQL in integration_test.go (build tag: integration).
// SQLite drops FOR UPDATE, so it validates logic but not locking.
func newSQLiteDB(t testing.TB) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Discard, TranslateError: true})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("sql db: %v", err)
	}
	t.Cleanup(func() {
		if err := sqlDB.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})
	if err := AutoMigrateForTests(db); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

var suiteNow = time.Date(2026, 11, 21, 3, 0, 0, 123456789, time.UTC)

func mustRoom(t testing.TB, name string, capacity int) domain.Room {
	t.Helper()
	r, err := domain.NewRoom(name, &capacity, suiteNow)
	if err != nil {
		t.Fatalf("NewRoom(%q): %v", name, err)
	}
	return r
}

func seedRoom(t testing.TB, repo *RoomRepo, name string) int64 {
	t.Helper()
	r := mustRoom(t, name, 10)
	if err := repo.Create(context.Background(), &r); err != nil {
		t.Fatalf("seed room %q: %v", name, err)
	}
	return r.ID
}

func TestRoomRepo_SQLite(t *testing.T) { runRoomSuite(t, newSQLiteDB) }

// runRoomSuite is shared by the SQLite test and the PostgreSQL/MySQL integration tests.
func runRoomSuite(t *testing.T, newDB func(testing.TB) *gorm.DB) {
	ctx := context.Background()

	t.Run("List on empty table returns empty non-nil slice and total 0", func(t *testing.T) { // AC-3.4
		db := newDB(t)
		repo := NewRoomRepo(db)
		qc := testutil.CountQueries(t, db)
		testutil.AssertMaxQueries(t, qc, 2, func() {
			got, total, err := repo.List(ctx, 0, 20)
			if err != nil || total != 0 || got == nil || len(got) != 0 {
				t.Errorf("got %v (nil=%v), %d, %v", got, got == nil, total, err)
			}
		})
	})

	t.Run("Create, Get, duplicates", func(t *testing.T) {
		db := newDB(t)
		repo := NewRoomRepo(db)
		qc := testutil.CountQueries(t, db)

		room := mustRoom(t, "  Alpha  ", 10) // AC-1.2: trimmed by the domain
		testutil.AssertMaxQueries(t, qc, 1, func() {
			if err := repo.Create(ctx, &room); err != nil {
				t.Fatalf("create: %v", err)
			}
		})
		if room.ID == 0 {
			t.Fatal("Create did not set ID")
		}

		testutil.AssertMaxQueries(t, qc, 1, func() { // AC-2.1
			got, err := repo.GetByID(ctx, room.ID)
			if err != nil {
				t.Fatalf("get: %v", err)
			}
			if got.ID != room.ID || got.Name != "Alpha" || got.Capacity != 10 {
				t.Errorf("got %+v", got)
			}
			if want := suiteNow.Truncate(time.Microsecond); !got.CreatedAt.Equal(want) || got.CreatedAt.Location() != time.UTC {
				t.Errorf("created_at = %v (%v), want %v UTC", got.CreatedAt, got.CreatedAt.Location(), want)
			}
		})

		testutil.AssertMaxQueries(t, qc, 1, func() { // AC-2.2
			if _, err := repo.GetByID(ctx, room.ID+1000); !errors.Is(err, domain.ErrRoomNotFound) {
				t.Errorf("err = %v, want ErrRoomNotFound", err)
			}
		})

		dups := []struct{ name, in string }{ // AC-1.6
			{"same name", "Alpha"},
			{"different case", "alpha"},
			{"case and padding", " ALPHA "},
		}
		for _, tc := range dups {
			dup := mustRoom(t, tc.in, 5)
			if err := repo.Create(ctx, &dup); !errors.Is(err, domain.ErrRoomNameTaken) {
				t.Errorf("%s: err = %v, want ErrRoomNameTaken", tc.name, err)
			}
			if !errors.Is(domain.ErrRoomNameTaken, domain.ErrConflict) {
				t.Fatal("ErrRoomNameTaken must be a conflict")
			}
		}
		if _, total, _ := repo.List(ctx, 0, 100); total != 1 {
			t.Errorf("total = %d, want 1 (duplicates must not be stored)", total)
		}

		// Binary name_key: accent-insensitive collisions must not happen on any engine.
		for _, name := range []string{"Café", "Cafe"} {
			r := mustRoom(t, name, 4)
			if err := repo.Create(ctx, &r); err != nil {
				t.Errorf("create %q: %v", name, err)
			}
		}
	})

	t.Run("List pages ordered by name then id", func(t *testing.T) { // AC-3.1, 3.2
		db := newDB(t)
		repo := NewRoomRepo(db)
		for i := 24; i >= 0; i-- { // inserted in reverse to prove ordering
			seedRoom(t, repo, fmt.Sprintf("Room %02d", i))
		}
		qc := testutil.CountQueries(t, db)
		tests := []struct {
			name          string
			offset, limit int
			wantLen       int
			wantFirstName string
			wantTotal     int64
		}{
			{"first page", 0, 20, 20, "Room 00", 25},
			{"second page has the remainder", 20, 20, 5, "Room 20", 25},
			{"past the end is empty", 40, 20, 0, "", 25},
			{"page of one", 3, 1, 1, "Room 03", 25},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				testutil.AssertMaxQueries(t, qc, 2, func() {
					got, total, err := repo.List(ctx, tc.offset, tc.limit)
					if err != nil {
						t.Fatalf("list: %v", err)
					}
					if len(got) != tc.wantLen || total != tc.wantTotal || got == nil {
						t.Fatalf("len=%d total=%d nil=%v, want len=%d total=%d", len(got), total, got == nil, tc.wantLen, tc.wantTotal)
					}
					if tc.wantLen > 0 && got[0].Name != tc.wantFirstName {
						t.Errorf("first = %q, want %q", got[0].Name, tc.wantFirstName)
					}
				})
			})
		}
	})
}
