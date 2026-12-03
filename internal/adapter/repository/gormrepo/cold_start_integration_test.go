//go:build integration

package gormrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/infrastructure/database"
	"example.com/roombooking/internal/usecase/booking"
)

// openCold opens a fresh *gorm.DB exactly like production (database.Open, so the
// same gorm.Config) with a pool of conns connections on an already migrated
// schema. The returned DB has an empty statement cache (a cold start).
func openCold(t *testing.T, e engine, conns int) *gorm.DB {
	t.Helper()
	dsn := os.Getenv(e.envDSN)
	db, err := database.Open(database.Config{
		Driver: e.driver, DSN: dsn, MaxOpenConns: conns, MaxIdleConns: conns, Logger: logger.Discard,
	})
	if err != nil {
		t.Fatalf("open cold %s: %v", e.name, err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if db.PrepareStmt {
		t.Fatal("database.Open enabled PrepareStmt: GORM's pool-level prepare can stall the pool (F-2)")
	}
	return db
}

// F-2: a cold process with every pool connection held by a booking transaction
// must not stall. Each booking runs inside one transaction, so preparing its
// statements must never need a second connection. N writers on a pool of N
// connections is the worst case; with a pool-level prepare each of them would wait
// for a free connection that another of them holds.
func TestColdStart_BookingWritersDoNotStall(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine, open func(testing.TB) *gorm.DB) {
		seed := open(t) // migrated schema
		room := seedRoom(t, NewRoomRepo(seed), "cold-hot")

		for _, conns := range []int{1, 4, 25} {
			t.Run(fmt.Sprintf("pool=%d", conns), func(t *testing.T) {
				db := openCold(t, e, conns)
				repo := NewBookingRepo(db)
				ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				defer cancel()
				start := time.Now()
				errs := runConcurrently(conns, func(i int) error {
					s := at(10+conns, 9, 0).Add(time.Duration(i) * time.Hour)
					b := newBooking(room, fmt.Sprintf("w-%d", i), s, s.Add(30*time.Minute))
					return repo.Create(ctx, &b)
				})
				for i, err := range errs {
					if err != nil {
						t.Errorf("writer %d: %v (after %v)", i, err, time.Since(start).Round(time.Millisecond))
					}
				}
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					t.Errorf("stalled: context deadline exceeded; domain.ErrBusy=%v", domain.ErrBusy)
				}
			})
		}
	})
}

// A cold read path also must not need more than one connection.
func TestColdStart_ReadsOnOneConnection(t *testing.T) {
	forEachEngine(t, func(t *testing.T, e engine, open func(testing.TB) *gorm.DB) {
		seed := open(t)
		room := seedRoom(t, NewRoomRepo(seed), "cold-read")
		db := openCold(t, e, 1)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := NewRoomRepo(db).GetByID(ctx, room); err != nil {
			t.Fatalf("cold GetByID on one connection: %v", err)
		}
	})
}

// TestColdStart_HotRoomWithMixedTrafficLoop repeats the F-2 scenario in-process
// (fresh *gorm.DB each round): 50 writers on one room plus non-transactional
// readers and cancels on a 25-connection pool. A round that does not finish
// within its deadline is a stall.
func TestColdStart_HotRoomWithMixedTrafficLoop(t *testing.T) {
	rounds := 100
	if testing.Short() {
		rounds = 20
	}
	forEachEngine(t, func(t *testing.T, e engine, open func(testing.TB) *gorm.DB) {
		seed := open(t)
		room := seedRoom(t, NewRoomRepo(seed), "cold-loop")
		stalls := 0
		for round := 0; round < rounds; round++ {
			db := openCold(t, e, 25)
			repo, rooms := NewBookingRepo(db), NewRoomRepo(db)
			ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
			begin := time.Now()
			errs := runConcurrently(90, func(i int) error {
				switch {
				case i < 50:
					s := at(30+round, 0, 0).Add(time.Duration(i) * 15 * time.Minute)
					b := newBooking(room, fmt.Sprintf("w-%d", i), s, s.Add(15*time.Minute))
					return repo.Create(ctx, &b)
				case i < 70:
					_, err := rooms.GetByID(ctx, room)
					return err
				default:
					_, err := repo.ListForRoomInRange(ctx, booking.ListFilter{RoomID: room, From: at(30+round, 0, 0), To: at(30+round, 0, 0).Add(24 * time.Hour)})
					return err
				}
			})
			cancel()
			for _, err := range errs {
				if err != nil {
					stalls++
					t.Errorf("round %d stalled/failed after %v: %v", round, time.Since(begin).Round(time.Millisecond), err)
					break
				}
			}
			if sqlDB, err := db.DB(); err == nil {
				_ = sqlDB.Close()
			}
		}
		t.Logf("rounds=%d stalls=%d", rounds, stalls)
	})
}
