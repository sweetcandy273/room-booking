package booking

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"example.com/roombooking/internal/domain"
)

// Service implements the booking use cases.
type Service struct {
	repo       Repository
	now        func() time.Time
	defaultLoc *time.Location
}

// NewService builds a Service. now is injected for deterministic tests;
// defaultLoc is the zone used for day listings when no tz is given (nil = UTC).
func NewService(repo Repository, now func() time.Time, defaultLoc *time.Location) *Service {
	if defaultLoc == nil {
		defaultLoc = time.UTC
	}
	return &Service{repo: repo, now: now, defaultLoc: defaultLoc}
}

// clock returns now in UTC, truncated to microseconds so values returned to
// the caller equal what PostgreSQL and MySQL store.
func (s *Service) clock() time.Time { return s.now().UTC().Truncate(time.Microsecond) }

// Create validates the request and stores the booking. The no-overlap rule is
// enforced atomically by the repository.
func (s *Service) Create(ctx context.Context, in CreateInput) (domain.Booking, error) {
	b, err := domain.NewBooking(in.RoomID, in.BookerName, in.StartTime, in.EndTime, s.clock())
	if err != nil {
		return domain.Booking{}, err
	}
	if err := s.repo.Create(ctx, &b); err != nil {
		return domain.Booking{}, err
	}
	return b, nil
}

// Get returns one booking.
func (s *Service) Get(ctx context.Context, id int64) (domain.Booking, error) {
	return s.repo.GetByID(ctx, id)
}

// List returns the bookings of a room on one calendar day in the request zone.
func (s *Service) List(ctx context.Context, in ListInput) (ListOutput, error) {
	v := &domain.ValidationError{}
	loc := s.defaultLoc
	if in.TZ != nil {
		l, ok := loadZone(*in.TZ)
		if !ok {
			v.Add("tz", "must be a valid IANA time zone name, e.g. Asia/Bangkok")
		} else {
			loc = l
		}
	}
	from, to, err := domain.DayRange(in.Date, loc)
	if err != nil {
		if dv, ok := err.(*domain.ValidationError); ok {
			v.Fields = append(append([]domain.FieldError{}, dv.Fields...), v.Fields...)
		} else {
			return ListOutput{}, err
		}
	}
	if err := v.OrNil(); err != nil {
		return ListOutput{}, err
	}

	// Ask for one extra row to detect truncation without a COUNT query.
	rows, err := s.repo.ListForRoomInRange(ctx, ListFilter{
		RoomID: in.RoomID, From: from, To: to,
		IncludeCancelled: in.IncludeCancelled, Limit: MaxListRows + 1,
	})
	if err != nil {
		return ListOutput{}, err
	}
	out := ListOutput{Bookings: rows, Date: in.Date, TZ: loc.String()}
	if len(rows) > MaxListRows {
		out.Bookings = rows[:MaxListRows]
		out.Truncated = true
	}
	if out.Bookings == nil {
		out.Bookings = []domain.Booking{}
	}
	return out, nil
}

const (
	maxZoneNameLen = 64   // longest IANA name accepted from a client
	maxCachedZones = 1024 // above the ~600 IANA names plus case variants, still a hard cap
)

var (
	zoneCache     sync.Map // zone name -> *time.Location, valid zones only
	zoneCacheSize atomic.Int64
)

// storeZone remembers a loaded zone until the cache is full. Names that differ
// only in case can all load on case-insensitive filesystems, so the cap keeps
// client input from growing the cache without bound.
func storeZone(name string, loc *time.Location) {
	if zoneCacheSize.Load() >= maxCachedZones {
		return
	}
	if _, loaded := zoneCache.LoadOrStore(name, loc); !loaded {
		zoneCacheSize.Add(1)
	}
}

// loadZone resolves an IANA zone name. Empty, "Local" and over-long names are
// rejected so the server's own zone never leaks into API behavior and no
// file-system lookup happens for junk. Valid zones are cached because
// time.LoadLocation reads and parses zone data on every call.
func loadZone(name string) (*time.Location, bool) {
	if name == "" || name == "Local" || len(name) > maxZoneNameLen {
		return nil, false
	}
	if v, ok := zoneCache.Load(name); ok {
		return v.(*time.Location), true
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, false
	}
	storeZone(name, loc)
	return loc, true
}

// Cancel soft-cancels a booking. Order: validate name (422) -> load (404) ->
// booker match (403) -> already cancelled (200, unchanged) -> ended (409) -> update.
func (s *Service) Cancel(ctx context.Context, id int64, bookerName string) (domain.Booking, error) {
	v := &domain.ValidationError{}
	name := domain.ValidateBookerName(v, bookerName)
	if err := v.OrNil(); err != nil {
		return domain.Booking{}, err
	}

	b, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return domain.Booking{}, err
	}
	now := s.clock()
	if err := b.CanBeCancelledBy(name, now); err != nil {
		return domain.Booking{}, err
	}
	if b.Status == domain.BookingCancelled {
		return b, nil
	}

	changed, err := s.repo.MarkCancelled(ctx, id, now)
	if err != nil {
		return domain.Booking{}, err
	}
	if !changed {
		// A concurrent cancel won; return the stored state (and its cancelled_at).
		return s.repo.GetByID(ctx, id)
	}
	b.Status = domain.BookingCancelled
	b.CancelledAt = &now
	return b, nil
}
