package gormrepo

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/testutil"
	"example.com/roombooking/internal/usecase/booking"
)

// at returns a UTC time on 2026-12-01 (d = day offset from 12-01).
func at(d, h, m int) time.Time { return time.Date(2026, 12, 1+d, h, m, 0, 0, time.UTC) }

func newBooking(roomID int64, who string, start, end time.Time) domain.Booking {
	return domain.Booking{RoomID: roomID, BookerName: who, Start: start, End: end, Status: domain.BookingActive, CreatedAt: suiteNow}
}

func mustBook(t testing.TB, repo *BookingRepo, roomID int64, start, end time.Time) domain.Booking {
	t.Helper()
	b := newBooking(roomID, "Somchai", start, end)
	if err := repo.Create(context.Background(), &b); err != nil {
		t.Fatalf("seed booking %v-%v: %v", start, end, err)
	}
	return b
}

func TestBookingRepo_SQLite(t *testing.T) { runBookingSuite(t, newSQLiteDB) }

// runBookingSuite is shared by the SQLite test and the PostgreSQL/MySQL integration tests.
func runBookingSuite(t *testing.T, newDB func(testing.TB) *gorm.DB) {
	ctx := context.Background()
	db := newDB(t)
	rooms, repo := NewRoomRepo(db), NewBookingRepo(db)
	qc := testutil.CountQueries(t, db)

	t.Run("Create sets id and created_at within 3 statements", func(t *testing.T) {
		room := seedRoom(t, rooms, "create-ok")
		b := newBooking(room, "Somchai", at(0, 9, 0), at(0, 10, 0))
		testutil.AssertMaxQueries(t, qc, statementBudget(db), func() { // [lock timeout] + lock + check + insert
			if err := repo.Create(ctx, &b); err != nil {
				t.Fatalf("create: %v", err)
			}
		})
		if b.ID == 0 {
			t.Fatal("ID not set")
		}
		got, err := repo.GetByID(ctx, b.ID)
		if err != nil {
			t.Fatal(err)
		}
		want := suiteNow.Truncate(time.Microsecond)
		if got.RoomID != room || got.BookerName != "Somchai" || got.Status != domain.BookingActive ||
			!got.Start.Equal(at(0, 9, 0)) || !got.End.Equal(at(0, 10, 0)) || got.CancelledAt != nil ||
			!got.CreatedAt.Equal(want) || got.Start.Location() != time.UTC {
			t.Errorf("got %+v", got)
		}
	})

	t.Run("Create overlap boundaries against 09:00-10:00", func(t *testing.T) { // AC-5.1, 5.2, 5.3
		tests := []struct {
			name       string
			start, end time.Time
			wantErr    error
		}{
			{"partial overlap at the end 09:30-10:30", at(0, 9, 30), at(0, 10, 30), domain.ErrBookingOverlap},
			{"partial overlap at the start 08:30-09:30", at(0, 8, 30), at(0, 9, 30), domain.ErrBookingOverlap},
			{"inside 09:15-09:45", at(0, 9, 15), at(0, 9, 45), domain.ErrBookingOverlap},
			{"enclosing 08:00-11:00", at(0, 8, 0), at(0, 11, 0), domain.ErrBookingOverlap},
			{"identical", at(0, 9, 0), at(0, 10, 0), domain.ErrBookingOverlap},
			{"one minute overlap 09:59-10:30", at(0, 9, 59), at(0, 10, 30), domain.ErrBookingOverlap},
			{"back-to-back after 10:00-11:00", at(0, 10, 0), at(0, 11, 0), nil},
			{"back-to-back before 08:00-09:00", at(0, 8, 0), at(0, 9, 0), nil},
			{"far away", at(1, 9, 0), at(1, 10, 0), nil},
		}
		for i, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				room := seedRoom(t, rooms, "boundary-"+string(rune('a'+i)))
				mustBook(t, repo, room, at(0, 9, 0), at(0, 10, 0))
				b := newBooking(room, "Other", tc.start, tc.end)
				err := repo.Create(ctx, &b)
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if tc.wantErr != nil && b.ID != 0 {
					t.Errorf("ID set (%d) on a rejected booking", b.ID)
				}
			})
		}
	})

	t.Run("Create finds a 4h booking starting exactly 4h before the new start", func(t *testing.T) {
		room := seedRoom(t, rooms, "lookback")
		mustBook(t, repo, room, at(0, 9, 0), at(0, 13, 0)) // longest allowed
		for _, tc := range []struct {
			name       string
			start, end time.Time
			wantErr    error
		}{
			{"overlaps its last minute", at(0, 12, 59), at(0, 13, 14), domain.ErrBookingOverlap},
			{"starts at its end", at(0, 13, 0), at(0, 13, 15), nil},
		} {
			b := newBooking(room, "Other", tc.start, tc.end)
			if err := repo.Create(ctx, &b); !errors.Is(err, tc.wantErr) {
				t.Errorf("%s: err = %v, want %v", tc.name, err, tc.wantErr)
			}
		}
	})

	t.Run("rooms are independent", func(t *testing.T) { // AC-5.4
		r1, r2 := seedRoom(t, rooms, "indep-1"), seedRoom(t, rooms, "indep-2")
		mustBook(t, repo, r1, at(0, 9, 0), at(0, 10, 0))
		mustBook(t, repo, r2, at(0, 9, 0), at(0, 10, 0))
	})

	t.Run("Create on a missing room returns ErrRoomNotFound", func(t *testing.T) { // AC-4.2
		b := newBooking(987654321, "S", at(0, 9, 0), at(0, 10, 0))
		testutil.AssertMaxQueries(t, qc, statementBudget(db), func() {
			if err := repo.Create(ctx, &b); !errors.Is(err, domain.ErrRoomNotFound) {
				t.Errorf("err = %v, want ErrRoomNotFound", err)
			}
		})
	})

	t.Run("GetByID", func(t *testing.T) {
		testutil.AssertMaxQueries(t, qc, 1, func() {
			if _, err := repo.GetByID(ctx, 987654321); !errors.Is(err, domain.ErrBookingNotFound) {
				t.Errorf("err = %v, want ErrBookingNotFound", err)
			}
		})
	})

	t.Run("MarkCancelled is conditional, idempotent and frees the slot", func(t *testing.T) { // AC-5.8, 7.1, 7.5
		room := seedRoom(t, rooms, "cancel")
		b := mustBook(t, repo, room, at(0, 9, 0), at(0, 10, 0))
		first := at(0, 8, 0).Add(123456789 * time.Nanosecond)
		testutil.AssertMaxQueries(t, qc, 1, func() {
			ok, err := repo.MarkCancelled(ctx, b.ID, first)
			if err != nil || !ok {
				t.Fatalf("first cancel = %v, %v, want true, nil", ok, err)
			}
		})
		got, _ := repo.GetByID(ctx, b.ID)
		wantAt := first.Truncate(time.Microsecond)
		if got.Status != domain.BookingCancelled || got.CancelledAt == nil || !got.CancelledAt.Equal(wantAt) {
			t.Fatalf("after cancel: %+v", got)
		}
		testutil.AssertMaxQueries(t, qc, 1, func() {
			ok, err := repo.MarkCancelled(ctx, b.ID, first.Add(time.Hour))
			if err != nil || ok {
				t.Errorf("second cancel = %v, %v, want false, nil", ok, err)
			}
		})
		if again, _ := repo.GetByID(ctx, b.ID); !again.CancelledAt.Equal(wantAt) {
			t.Errorf("cancelled_at overwritten: %v, want %v", again.CancelledAt, wantAt)
		}
		if ok, err := repo.MarkCancelled(ctx, 987654321, first); ok || err != nil {
			t.Errorf("missing id = %v, %v, want false, nil", ok, err)
		}
		mustBook(t, repo, room, at(0, 9, 0), at(0, 10, 0)) // same slot is free again
	})

	t.Run("ListForRoomInRange", func(t *testing.T) {
		room := seedRoom(t, rooms, "list-main")
		other := seedRoom(t, rooms, "list-other")
		edge := seedRoom(t, rooms, "list-edge")
		empty := seedRoom(t, rooms, "list-empty")

		spanIn := mustBook(t, repo, room, at(-1, 23, 30), at(0, 0, 30)) // crosses the start of the day
		morning := mustBook(t, repo, room, at(0, 9, 0), at(0, 10, 0))
		cancelled := mustBook(t, repo, room, at(0, 12, 0), at(0, 13, 0))
		if ok, err := repo.MarkCancelled(ctx, cancelled.ID, suiteNow); !ok || err != nil {
			t.Fatalf("cancel seed: %v %v", ok, err)
		}
		spanOut := mustBook(t, repo, room, at(0, 23, 30), at(1, 0, 30)) // crosses the end of the day
		mustBook(t, repo, room, at(3, 9, 0), at(3, 10, 0))              // other day
		mustBook(t, repo, other, at(0, 9, 0), at(0, 10, 0))             // other room
		mustBook(t, repo, edge, at(-1, 23, 0), at(0, 0, 0))             // ends exactly at day start
		mustBook(t, repo, edge, at(1, 0, 0), at(1, 1, 0))               // starts exactly at day end

		day := booking.ListFilter{From: at(0, 0, 0), To: at(1, 0, 0), Limit: booking.MaxListRows + 1}
		ids := func(bs []domain.Booking) []int64 {
			out := make([]int64, len(bs))
			for i, b := range bs {
				out[i] = b.ID
			}
			return out
		}
		equal := func(a, b []int64) bool {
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

		tests := []struct {
			name    string
			filter  func(f booking.ListFilter) booking.ListFilter
			want    []int64
			wantErr error
		}{
			{"active only, ordered by start, spans in both directions", func(f booking.ListFilter) booking.ListFilter { f.RoomID = room; return f },
				[]int64{spanIn.ID, morning.ID, spanOut.ID}, nil}, // AC-6.1, 6.2, 6.4, 6.5
			{"include cancelled keeps start order", func(f booking.ListFilter) booking.ListFilter {
				f.RoomID, f.IncludeCancelled = room, true
				return f
			}, []int64{spanIn.ID, morning.ID, cancelled.ID, spanOut.ID}, nil}, // AC-6.4
			{"limit is applied", func(f booking.ListFilter) booking.ListFilter { f.RoomID, f.Limit = room, 2; return f },
				[]int64{spanIn.ID, morning.ID}, nil},
			{"limit 1 returns the earliest", func(f booking.ListFilter) booking.ListFilter { f.RoomID, f.Limit = room, 1; return f },
				[]int64{spanIn.ID}, nil},
			{"booking ending at day start and starting at day end are excluded", func(f booking.ListFilter) booking.ListFilter { f.RoomID = edge; return f },
				[]int64{}, nil}, // AC-6.3
			{"existing room without bookings gives an empty list", func(f booking.ListFilter) booking.ListFilter { f.RoomID = empty; return f },
				[]int64{}, nil}, // AC-6.8
			{"missing room gives ErrRoomNotFound", func(f booking.ListFilter) booking.ListFilter { f.RoomID = 987654321; return f },
				nil, domain.ErrRoomNotFound}, // AC-6.8
			{"missing room with cancelled included", func(f booking.ListFilter) booking.ListFilter {
				f.RoomID, f.IncludeCancelled = 987654321, true
				return f
			}, nil, domain.ErrRoomNotFound},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				testutil.AssertMaxQueries(t, qc, 1, func() {
					got, err := repo.ListForRoomInRange(ctx, tc.filter(day))
					if !errors.Is(err, tc.wantErr) {
						t.Fatalf("err = %v, want %v", err, tc.wantErr)
					}
					if tc.wantErr != nil {
						return
					}
					if got == nil || !equal(ids(got), tc.want) {
						t.Errorf("ids = %v (nil=%v), want %v", ids(got), got == nil, tc.want)
					}
				})
			})
		}

		t.Run("mapped fields and UTC", func(t *testing.T) {
			got, err := repo.ListForRoomInRange(ctx, booking.ListFilter{RoomID: room, From: at(0, 0, 0), To: at(1, 0, 0), IncludeCancelled: true, Limit: 10})
			if err != nil || len(got) != 4 {
				t.Fatalf("got %d, %v", len(got), err)
			}
			c := got[2]
			if c.ID != cancelled.ID || c.RoomID != room || c.BookerName != "Somchai" || c.Status != domain.BookingCancelled ||
				c.CancelledAt == nil || !c.CancelledAt.Equal(suiteNow.Truncate(time.Microsecond)) ||
				!c.Start.Equal(at(0, 12, 0)) || !c.End.Equal(at(0, 13, 0)) || c.Start.Location() != time.UTC {
				t.Errorf("mapped = %+v", c)
			}
		})

		t.Run("a window later in the same day finds the booking that started earlier", func(t *testing.T) {
			got, err := repo.ListForRoomInRange(ctx, booking.ListFilter{RoomID: room, From: at(0, 9, 30), To: at(0, 9, 45), Limit: 10})
			if err != nil || len(got) != 1 || got[0].ID != morning.ID {
				t.Errorf("got %v, %v", ids(got), err)
			}
		})
	})
}

// failCreate registers a callback that fails the first `times` booking inserts
// with err and counts the attempts.
func failCreate(t *testing.T, db *gorm.DB, err error, times int64) *atomic.Int64 {
	t.Helper()
	var attempts atomic.Int64
	cb := func(d *gorm.DB) {
		if d.Statement.Table == "bookings" && attempts.Add(1) <= times {
			_ = d.AddError(err)
		}
	}
	if rerr := db.Callback().Create().Before("gorm:create").Register("test:fail_booking_insert", cb); rerr != nil {
		t.Fatalf("register: %v", rerr)
	}
	return &attempts
}

func TestBookingRepo_Create_RetryAndBusy(t *testing.T) {
	tests := []struct {
		name         string
		err          error
		failTimes    int64
		wantAttempts int64
		wantErr      error // nil = success
	}{
		{"pg deadlock retried then ok", errDeadlockPG, 1, 2, nil},
		{"mysql deadlock retried twice then ok", errDeadlockMy, 2, 3, nil},
		{"deadlock on every attempt becomes ErrBusy", errDeadlockPG, 99, 3, domain.ErrBusy},
		{"pg lock timeout becomes ErrBusy without retry", errLockTimeoutPG, 99, 1, domain.ErrBusy},
		{"mysql lock timeout becomes ErrBusy without retry", errLockTimeoutMy, 99, 1, domain.ErrBusy},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := newSQLiteDB(t)
			room := seedRoom(t, NewRoomRepo(db), "retry")
			attempts := failCreate(t, db, tc.err, tc.failTimes)
			repo := NewBookingRepo(db)
			b := newBooking(room, "S", at(0, 9, 0), at(0, 10, 0))
			err := repo.Create(context.Background(), &b)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if got := attempts.Load(); got != tc.wantAttempts {
				t.Errorf("insert attempts = %d, want %d", got, tc.wantAttempts)
			}
			var rows int64
			db.Model(&bookingModel{}).Count(&rows)
			if tc.wantErr == nil {
				if rows != 1 || b.ID == 0 {
					t.Errorf("rows = %d, id = %d, want exactly one stored booking", rows, b.ID)
				}
			} else if rows != 0 {
				t.Errorf("rows = %d after failure, want 0 (rolled back)", rows)
			}
		})
	}
}

func TestBookingRepo_Create_ContextCancelled(t *testing.T) {
	db := newSQLiteDB(t)
	room := seedRoom(t, NewRoomRepo(db), "ctx")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := newBooking(room, "S", at(0, 9, 0), at(0, 10, 0))
	if err := NewBookingRepo(db).Create(ctx, &b); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
