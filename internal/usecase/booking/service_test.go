package booking

import (
	"context"
	"errors"
	"testing"
	"time"

	"example.com/roombooking/internal/domain"
)

var fixedNow = time.Date(2026, 11, 21, 3, 4, 5, 123456789, time.UTC)

type fakeRepo struct {
	createErr  error
	getErr     error
	listErr    error
	markErr    error
	markResult bool
	// afterMark is returned by the GetByID call that follows a lost MarkCancelled race.
	stored   map[int64]domain.Booking
	listRows []domain.Booking

	created      []domain.Booking
	gotFilter    ListFilter
	listCalled   bool
	markCalls    int
	markAt       time.Time
	getCalls     int
	mutateOnMark func(map[int64]domain.Booking)
}

func (f *fakeRepo) Create(_ context.Context, b *domain.Booking) error {
	if f.createErr != nil {
		return f.createErr
	}
	b.ID = 7
	f.created = append(f.created, *b)
	return nil
}

func (f *fakeRepo) GetByID(_ context.Context, id int64) (domain.Booking, error) {
	f.getCalls++
	if f.getErr != nil {
		return domain.Booking{}, f.getErr
	}
	b, ok := f.stored[id]
	if !ok {
		return domain.Booking{}, domain.ErrBookingNotFound
	}
	return b, nil
}

func (f *fakeRepo) ListForRoomInRange(_ context.Context, fl ListFilter) ([]domain.Booking, error) {
	f.listCalled = true
	f.gotFilter = fl
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.listRows, nil
}

func (f *fakeRepo) MarkCancelled(_ context.Context, id int64, at time.Time) (bool, error) {
	f.markCalls++
	f.markAt = at
	if f.markErr != nil {
		return false, f.markErr
	}
	if f.mutateOnMark != nil {
		f.mutateOnMark(f.stored)
	}
	return f.markResult, nil
}

func bangkok(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Bangkok")
	if err != nil {
		t.Skipf("tzdata unavailable: %v", err)
	}
	return loc
}

func newSvc(repo *fakeRepo, loc *time.Location) *Service {
	return NewService(repo, func() time.Time { return fixedNow }, loc)
}

func strp(s string) *string { return &s }

func TestService_Create(t *testing.T) {
	boom := errors.New("db down")
	valid := CreateInput{RoomID: 1, BookerName: " Somchai ", StartTime: "2026-12-01T09:00:00+07:00", EndTime: "2026-12-01T10:00:00+07:00"}
	with := func(f func(*CreateInput)) CreateInput { in := valid; f(&in); return in }

	tests := []struct {
		name       string
		in         CreateInput
		repoErr    error
		wantErr    error
		wantCreate bool
	}{
		{name: "creates active booking in UTC with id (AC-4.1)", in: valid, wantCreate: true},
		{name: "start earlier in the same minute as now is rejected (AC-4.7 clock)", in: with(func(i *CreateInput) {
			i.StartTime, i.EndTime = "2026-11-21T03:04:00Z", "2026-11-21T04:04:00Z"
		}), wantErr: domain.ErrInvalidInput}, // fixedNow has seconds 05, so 03:04:00Z is in the past
		{name: "start in the past rejected using injected clock (AC-4.7)", in: with(func(i *CreateInput) {
			i.StartTime, i.EndTime = "2026-11-21T03:00:00Z", "2026-11-21T04:00:00Z"
		}), wantErr: domain.ErrInvalidInput},
		{name: "start at the next minute after now accepted", in: with(func(i *CreateInput) {
			i.StartTime, i.EndTime = "2026-11-21T03:05:00Z", "2026-11-21T04:05:00Z"
		}), wantCreate: true},
		{name: "invalid input never reaches repo", in: with(func(i *CreateInput) { i.BookerName = "" }), wantErr: domain.ErrInvalidInput},
		{name: "propagates ErrRoomNotFound (AC-4.2)", in: valid, repoErr: domain.ErrRoomNotFound, wantErr: domain.ErrRoomNotFound, wantCreate: true},
		{name: "propagates ErrBookingOverlap", in: valid, repoErr: domain.ErrBookingOverlap, wantErr: domain.ErrBookingOverlap, wantCreate: true},
		{name: "propagates ErrBusy", in: valid, repoErr: domain.ErrBusy, wantErr: domain.ErrBusy, wantCreate: true},
		{name: "propagates unexpected error", in: valid, repoErr: boom, wantErr: boom, wantCreate: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{createErr: tt.repoErr}
			got, err := newSvc(repo, time.UTC).Create(context.Background(), tt.in)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if !tt.wantCreate && len(repo.created) != 0 {
					t.Fatal("repo.Create called on invalid input")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.ID != 7 || got.RoomID != 1 || got.BookerName != "Somchai" || got.Status != domain.BookingActive || got.CancelledAt != nil {
				t.Fatalf("got %+v", got)
			}
			if got.Start.Location() != time.UTC {
				t.Fatalf("start not UTC: %v", got.Start.Location())
			}
			if want := fixedNow.Truncate(time.Microsecond); !got.CreatedAt.Equal(want) {
				t.Fatalf("CreatedAt = %v, want %v", got.CreatedAt, want)
			}
			if len(repo.created) != 1 {
				t.Fatalf("repo.Create calls = %d", len(repo.created))
			}
		})
	}

	t.Run("stores the instant in UTC regardless of offset (AC-4.10)", func(t *testing.T) {
		repo := &fakeRepo{}
		got, err := newSvc(repo, time.UTC).Create(context.Background(), valid)
		if err != nil {
			t.Fatal(err)
		}
		if want := time.Date(2026, 12, 1, 2, 0, 0, 0, time.UTC); !got.Start.Equal(want) || !repo.created[0].Start.Equal(want) {
			t.Fatalf("start = %v, want %v", got.Start, want)
		}
	})
}

func TestService_Get(t *testing.T) {
	boom := errors.New("db down")
	tests := []struct {
		name    string
		id      int64
		getErr  error
		wantErr error
	}{
		{name: "returns booking", id: 5},
		{name: "returns ErrBookingNotFound", id: 6, wantErr: domain.ErrBookingNotFound},
		{name: "propagates repo error", id: 5, getErr: boom, wantErr: boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{getErr: tt.getErr, stored: map[int64]domain.Booking{5: {ID: 5}}}
			got, err := newSvc(repo, time.UTC).Get(context.Background(), tt.id)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil || got.ID != 5 {
				t.Fatalf("got %+v err %v", got, err)
			}
		})
	}
}

func TestService_List(t *testing.T) {
	bkk := bangkok(t)
	boom := errors.New("db down")
	manyRows := make([]domain.Booking, MaxListRows+1)
	for i := range manyRows {
		manyRows[i] = domain.Booking{ID: int64(i + 1)}
	}

	tests := []struct {
		name          string
		loc           *time.Location
		in            ListInput
		rows          []domain.Booking
		listErr       error
		wantErr       error
		wantFields    []string
		wantRepo      bool
		wantFrom      time.Time
		wantTo        time.Time
		wantTZ        string
		wantLen       int
		wantTruncated bool
	}{
		{
			name: "uses default zone when tz omitted (AC-6.7)", loc: bkk,
			in:       ListInput{RoomID: 1, Date: "2026-12-01"},
			wantRepo: true, wantTZ: "Asia/Bangkok",
			wantFrom: time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC), wantTo: time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC),
		},
		{
			name: "explicit tz overrides default (AC-6.7)", loc: time.UTC,
			in:       ListInput{RoomID: 1, Date: "2026-12-01", TZ: strp("Asia/Bangkok")},
			wantRepo: true, wantTZ: "Asia/Bangkok",
			wantFrom: time.Date(2026, 11, 30, 17, 0, 0, 0, time.UTC), wantTo: time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC),
		},
		{
			name: "UTC default when no location configured", loc: nil,
			in:       ListInput{RoomID: 1, Date: "2026-12-01"},
			wantRepo: true, wantTZ: "UTC",
			wantFrom: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), wantTo: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "past date allowed (AC-6.9)", loc: time.UTC,
			in:       ListInput{RoomID: 1, Date: "2020-01-01"},
			wantRepo: true, wantTZ: "UTC",
			wantFrom: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC), wantTo: time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "passes include_cancelled to repo (AC-6.4) and returns rows", loc: time.UTC,
			in:       ListInput{RoomID: 3, Date: "2026-12-01", IncludeCancelled: true},
			rows:     []domain.Booking{{ID: 1}, {ID: 2}},
			wantRepo: true, wantTZ: "UTC", wantLen: 2,
			wantFrom: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), wantTo: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "empty result is non-nil slice (AC-6.8)", loc: time.UTC,
			in:       ListInput{RoomID: 1, Date: "2026-12-01"},
			rows:     nil,
			wantRepo: true, wantTZ: "UTC", wantLen: 0,
			wantFrom: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), wantTo: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "truncates to MaxListRows and flags it", loc: time.UTC,
			in:       ListInput{RoomID: 1, Date: "2026-12-01"},
			rows:     manyRows,
			wantRepo: true, wantTZ: "UTC", wantLen: MaxListRows, wantTruncated: true,
			wantFrom: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), wantTo: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
		},
		{name: "missing date rejected (AC-6.6)", loc: time.UTC, in: ListInput{RoomID: 1}, wantErr: domain.ErrInvalidInput, wantFields: []string{"date"}},
		{name: "month 13 rejected (AC-6.6)", loc: time.UTC, in: ListInput{RoomID: 1, Date: "2026-13-01"}, wantErr: domain.ErrInvalidInput, wantFields: []string{"date"}},
		{name: "wrong date format rejected (AC-6.6)", loc: time.UTC, in: ListInput{RoomID: 1, Date: "01/12/2026"}, wantErr: domain.ErrInvalidInput, wantFields: []string{"date"}},
		{name: "unknown tz rejected (AC-6.7)", loc: time.UTC, in: ListInput{RoomID: 1, Date: "2026-12-01", TZ: strp("Foo/Bar")}, wantErr: domain.ErrInvalidInput, wantFields: []string{"tz"}},
		{name: "empty explicit tz rejected", loc: time.UTC, in: ListInput{RoomID: 1, Date: "2026-12-01", TZ: strp("")}, wantErr: domain.ErrInvalidInput, wantFields: []string{"tz"}},
		{name: "Local tz rejected", loc: time.UTC, in: ListInput{RoomID: 1, Date: "2026-12-01", TZ: strp("Local")}, wantErr: domain.ErrInvalidInput, wantFields: []string{"tz"}},
		{name: "reports bad date and bad tz together", loc: time.UTC, in: ListInput{RoomID: 1, Date: "nope", TZ: strp("Foo/Bar")}, wantErr: domain.ErrInvalidInput, wantFields: []string{"date", "tz"}},
		{name: "propagates ErrRoomNotFound (AC-6.8)", loc: time.UTC, in: ListInput{RoomID: 9, Date: "2026-12-01"}, listErr: domain.ErrRoomNotFound, wantErr: domain.ErrRoomNotFound, wantRepo: true},
		{name: "propagates unexpected error", loc: time.UTC, in: ListInput{RoomID: 1, Date: "2026-12-01"}, listErr: boom, wantErr: boom, wantRepo: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{listRows: tt.rows, listErr: tt.listErr}
			got, err := newSvc(repo, tt.loc).List(context.Background(), tt.in)
			if repo.listCalled != tt.wantRepo {
				t.Fatalf("repo called = %v, want %v", repo.listCalled, tt.wantRepo)
			}
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if tt.wantFields != nil {
					var ve *domain.ValidationError
					if !errors.As(err, &ve) || len(ve.Fields) != len(tt.wantFields) {
						t.Fatalf("fields = %v, want %v", err, tt.wantFields)
					}
					for i, f := range tt.wantFields {
						if ve.Fields[i].Field != f {
							t.Fatalf("field[%d] = %q, want %q", i, ve.Fields[i].Field, f)
						}
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			f := repo.gotFilter
			if f.RoomID != tt.in.RoomID || f.IncludeCancelled != tt.in.IncludeCancelled || !f.From.Equal(tt.wantFrom) || !f.To.Equal(tt.wantTo) {
				t.Fatalf("filter = %+v", f)
			}
			if f.Limit != MaxListRows+1 {
				t.Fatalf("filter limit = %d, want %d (cap+1 to detect truncation)", f.Limit, MaxListRows+1)
			}
			if got.Bookings == nil || len(got.Bookings) != tt.wantLen {
				t.Fatalf("bookings len = %d (nil=%v), want %d", len(got.Bookings), got.Bookings == nil, tt.wantLen)
			}
			if got.Truncated != tt.wantTruncated || got.TZ != tt.wantTZ || got.Date != tt.in.Date {
				t.Fatalf("out = date %q tz %q truncated %v", got.Date, got.TZ, got.Truncated)
			}
		})
	}
}

func TestService_Cancel(t *testing.T) {
	boom := errors.New("db down")
	nowMicro := fixedNow.Truncate(time.Microsecond)
	future := fixedNow.Add(2 * time.Hour)
	earlier := fixedNow.Add(-24 * time.Hour)

	active := func(end time.Time) domain.Booking {
		return domain.Booking{ID: 5, RoomID: 1, BookerName: "Somchai", Start: end.Add(-time.Hour), End: end, Status: domain.BookingActive}
	}
	cancelledBefore := func() domain.Booking {
		b := active(future)
		b.Status = domain.BookingCancelled
		b.CancelledAt = &earlier
		return b
	}

	tests := []struct {
		name         string
		id           int64
		name_        string
		stored       domain.Booking
		getErr       error
		markResult   bool
		markErr      error
		mutate       func(map[int64]domain.Booking)
		wantErr      error
		wantMarks    int
		wantGets     int
		wantCancelAt *time.Time
	}{
		{name: "cancels active booking and builds result in memory (AC-7.1)", id: 5, name_: "Somchai", stored: active(future), markResult: true, wantMarks: 1, wantGets: 1, wantCancelAt: &nowMicro},
		{name: "name match is trimmed and case-insensitive (AC-7.1)", id: 5, name_: "  sOmChAi ", stored: active(future), markResult: true, wantMarks: 1, wantGets: 1, wantCancelAt: &nowMicro},
		{name: "booking in progress can be cancelled (AC-7.6)", id: 5, name_: "Somchai", stored: func() domain.Booking {
			b := active(fixedNow.Add(30 * time.Minute))
			b.Start = fixedNow.Add(-30 * time.Minute)
			return b
		}(), markResult: true, wantMarks: 1, wantGets: 1, wantCancelAt: &nowMicro},
		{name: "empty booker_name rejected before repo (AC-7.4)", id: 5, name_: "  ", stored: active(future), wantErr: domain.ErrInvalidInput},
		{name: "overlong booker_name rejected before repo", id: 5, name_: string(make([]rune, 101)), stored: active(future), wantErr: domain.ErrInvalidInput},
		{name: "control char in booker_name rejected before repo (L-1)", id: 5, name_: "Som\x00chai", stored: active(future), wantErr: domain.ErrInvalidInput},
		{name: "zero-width char in booker_name rejected before repo (L-1)", id: 5, name_: "Som\u200bchai", stored: active(future), wantErr: domain.ErrInvalidInput},
		{name: "unknown booking returns ErrBookingNotFound (AC-7.3)", id: 99, name_: "Somchai", stored: active(future), wantErr: domain.ErrBookingNotFound, wantGets: 1},
		{name: "422 takes precedence over 404 (validation first)", id: 99, name_: "", stored: active(future), wantErr: domain.ErrInvalidInput},
		{name: "mismatching name returns ErrBookerMismatch, no update (AC-7.4)", id: 5, name_: "Other", stored: active(future), wantErr: domain.ErrBookerMismatch, wantGets: 1},
		{name: "already cancelled returns as is, cancelled_at kept (AC-7.5)", id: 5, name_: "Somchai", stored: cancelledBefore(), wantGets: 1, wantCancelAt: &earlier},
		{name: "mismatch takes precedence over already cancelled", id: 5, name_: "Other", stored: cancelledBefore(), wantErr: domain.ErrBookerMismatch, wantGets: 1},
		{name: "finished booking returns ErrBookingEnded (AC-7.6)", id: 5, name_: "Somchai", stored: active(earlier), wantErr: domain.ErrBookingEnded, wantGets: 1},
		{name: "booking ending exactly now is ended (AC-7.6)", id: 5, name_: "Somchai", stored: active(nowMicro), wantErr: domain.ErrBookingEnded, wantGets: 1},
		{name: "mismatch takes precedence over ended", id: 5, name_: "Other", stored: active(earlier), wantErr: domain.ErrBookerMismatch, wantGets: 1},
		{
			name: "lost race re-reads stored cancelled_at (concurrent cancel)", id: 5, name_: "Somchai", stored: active(future), markResult: false, wantMarks: 1, wantGets: 2, wantCancelAt: &earlier,
			mutate: func(m map[int64]domain.Booking) { m[5] = cancelledBefore() },
		},
		{name: "propagates GetByID error", id: 5, name_: "Somchai", stored: active(future), getErr: boom, wantErr: boom, wantGets: 1},
		{name: "propagates MarkCancelled error", id: 5, name_: "Somchai", stored: active(future), markErr: boom, wantErr: boom, wantMarks: 1, wantGets: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{
				stored: map[int64]domain.Booking{5: tt.stored}, getErr: tt.getErr,
				markResult: tt.markResult, markErr: tt.markErr, mutateOnMark: tt.mutate,
			}
			got, err := newSvc(repo, time.UTC).Cancel(context.Background(), tt.id, tt.name_)
			if repo.markCalls != tt.wantMarks || repo.getCalls != tt.wantGets {
				t.Fatalf("mark calls %d (want %d), get calls %d (want %d)", repo.markCalls, tt.wantMarks, repo.getCalls, tt.wantGets)
			}
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.Status != domain.BookingCancelled || got.CancelledAt == nil || !got.CancelledAt.Equal(*tt.wantCancelAt) {
				t.Fatalf("got %+v, want cancelled at %v", got, tt.wantCancelAt)
			}
			if tt.wantMarks > 0 && !repo.markAt.Equal(nowMicro) {
				t.Fatalf("MarkCancelled at = %v, want %v", repo.markAt, nowMicro)
			}
		})
	}
}
