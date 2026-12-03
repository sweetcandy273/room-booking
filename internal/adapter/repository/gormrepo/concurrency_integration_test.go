//go:build integration

package gormrepo

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"

	"example.com/roombooking/internal/domain"
)

// runConcurrently starts n goroutines behind a closed-channel gate (no sleeps)
// and returns each goroutine's error by index.
func runConcurrently(n int, fn func(i int) error) []error {
	errs := make([]error, n)
	gate := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			errs[i] = fn(i)
		}()
	}
	close(gate)
	wg.Wait()
	return errs
}

func countActive(t *testing.T, db *gorm.DB, room int64) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&bookingModel{}).Where("room_id = ? AND status = ?", room, "active").Count(&n).Error; err != nil {
		t.Fatalf("count active: %v", err)
	}
	return n
}

// tally counts successes and failures with the wanted error; anything else is reported.
func tally(t *testing.T, errs []error, want error) (ok, wanted int) {
	t.Helper()
	for i, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, want):
			wanted++
		default:
			t.Errorf("goroutine %d: unexpected error %v", i, err)
		}
	}
	return ok, wanted
}

func TestConcurrency_Integration(t *testing.T) {
	forEachEngine(t, func(t *testing.T, _ engine, open func(testing.TB) *gorm.DB) {
		db := open(t)
		rooms, repo := NewRoomRepo(db), NewBookingRepo(db)
		ctx := context.Background()

		t.Run("AC-5.5 30 overlapping creates in one room: exactly one wins", func(t *testing.T) {
			const n = 30
			room := seedRoom(t, rooms, "hot-room")
			errs := runConcurrently(n, func(i int) error {
				// Starts within 25 minutes of each other (several identical), all 60 min long:
				// every pair overlaps.
				start := at(0, 9, 0).Add(time.Duration(i%6) * 5 * time.Minute)
				b := newBooking(room, fmt.Sprintf("booker-%d", i), start, start.Add(time.Hour))
				return repo.Create(ctx, &b)
			})
			ok, overlap := tally(t, errs, domain.ErrBookingOverlap)
			if ok != 1 || overlap != n-1 {
				t.Errorf("successes=%d overlaps=%d, want 1 and %d", ok, overlap, n-1)
			}
			if got := countActive(t, db, room); got != 1 {
				t.Errorf("active rows = %d, want 1", got)
			}
		})

		t.Run("AC-5.5 several hot rooms at once: one winner per room", func(t *testing.T) {
			const roomsN, perRoom = 5, 8
			ids := make([]int64, roomsN)
			for i := range ids {
				ids[i] = seedRoom(t, rooms, fmt.Sprintf("multi-%d", i))
			}
			errs := runConcurrently(roomsN*perRoom, func(i int) error {
				b := newBooking(ids[i%roomsN], "x", at(0, 9, 0), at(0, 10, 0))
				return repo.Create(ctx, &b)
			})
			ok, overlap := tally(t, errs, domain.ErrBookingOverlap)
			if ok != roomsN || overlap != roomsN*(perRoom-1) {
				t.Errorf("successes=%d overlaps=%d, want %d and %d", ok, overlap, roomsN, roomsN*(perRoom-1))
			}
			for _, id := range ids {
				if got := countActive(t, db, id); got != 1 {
					t.Errorf("room %d active rows = %d, want 1", id, got)
				}
			}
		})

		t.Run("AC-5.6 20 concurrent back-to-back slots all succeed", func(t *testing.T) {
			const n = 20
			room := seedRoom(t, rooms, "back-to-back")
			errs := runConcurrently(n, func(i int) error {
				start := at(0, 8, 0).Add(time.Duration(i) * 30 * time.Minute)
				b := newBooking(room, "x", start, start.Add(30*time.Minute))
				return repo.Create(ctx, &b)
			})
			for i, err := range errs {
				if err != nil {
					t.Errorf("slot %d: %v", i, err)
				}
			}
			if got := countActive(t, db, room); got != n {
				t.Errorf("active rows = %d, want %d", got, n)
			}
		})

		t.Run("AC-1.7 concurrent creates of the same room name: one wins", func(t *testing.T) {
			const n = 20
			errs := runConcurrently(n, func(i int) error {
				name := "Dup Room"
				if i%2 == 1 {
					name = "  DUP ROOM " // same name_key after trim + lower
				}
				capacity := 8
				r, err := domain.NewRoom(name, &capacity, suiteNow)
				if err != nil {
					return err
				}
				return rooms.Create(ctx, &r)
			})
			ok, taken := tally(t, errs, domain.ErrRoomNameTaken)
			if ok != 1 || taken != n-1 {
				t.Errorf("successes=%d name-taken=%d, want 1 and %d", ok, taken, n-1)
			}
			var stored int64
			db.Model(&roomModel{}).Where("name_key = ?", "dup room").Count(&stored)
			if stored != 1 {
				t.Errorf("stored rooms = %d, want 1", stored)
			}
		})

		t.Run("AC-7.7 cancel racing a re-book never leaves two active overlapping bookings", func(t *testing.T) {
			const rounds = 50
			room := seedRoom(t, rooms, "cancel-race")
			rebookWon, rebookLost := 0, 0
			for r := 0; r < rounds; r++ {
				// Slots are 6 h apart so rounds cannot interact (max booking length is 4 h).
				start := at(0, 0, 0).Add(time.Duration(r) * 6 * time.Hour)
				end := start.Add(time.Hour)
				orig := mustBook(t, repo, room, start, end)
				var cancelled bool
				errs := runConcurrently(2, func(i int) error {
					if i == 0 {
						ok, err := repo.MarkCancelled(ctx, orig.ID, suiteNow)
						cancelled = ok
						return err
					}
					b := newBooking(room, "rebooker", start.Add(15*time.Minute), end.Add(15*time.Minute))
					return repo.Create(ctx, &b)
				})
				if errs[0] != nil || !cancelled {
					t.Fatalf("round %d: cancel = %v (changed=%v)", r, errs[0], cancelled)
				}
				switch {
				case errs[1] == nil:
					rebookWon++
				case errors.Is(errs[1], domain.ErrBookingOverlap):
					rebookLost++
				default:
					t.Fatalf("round %d: unexpected rebook error %v", r, errs[1])
				}
				var active int64
				db.Model(&bookingModel{}).Where("room_id = ? AND status = ? AND start_at < ? AND end_at > ?",
					room, "active", end.Add(15*time.Minute), start).Count(&active)
				if active > 1 {
					t.Fatalf("round %d: %d active overlapping bookings", r, active)
				}
				if errs[1] == nil && active != 1 {
					t.Fatalf("round %d: rebook succeeded but active = %d", r, active)
				}
			}
			t.Logf("rebook won %d, lost %d of %d rounds", rebookWon, rebookLost, rounds)
		})
	})
}
