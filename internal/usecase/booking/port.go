// Package booking contains the application business rules (use cases) for bookings.
// It depends only on the domain package and on the ports it defines here.
package booking

import (
	"context"
	"time"

	"example.com/roombooking/internal/domain"
)

// Repository is an output port implemented by the persistence adapter.
type Repository interface {
	// Create atomically enforces the no-overlap rule and inserts the booking
	// (sets b.ID). Returns domain.ErrRoomNotFound, domain.ErrBookingOverlap or domain.ErrBusy.
	Create(ctx context.Context, b *domain.Booking) error
	// GetByID returns domain.ErrBookingNotFound when missing.
	GetByID(ctx context.Context, id int64) (domain.Booking, error)
	// ListForRoomInRange returns bookings of the room overlapping [From, To),
	// ordered by start, id, at most Limit rows. Returns domain.ErrRoomNotFound
	// when the room does not exist.
	ListForRoomInRange(ctx context.Context, f ListFilter) ([]domain.Booking, error)
	// MarkCancelled sets status=cancelled and cancelled_at=at only when the
	// booking is still active. The bool reports whether a row changed.
	MarkCancelled(ctx context.Context, id int64, at time.Time) (bool, error)
}

// ListFilter is the repository query for one room and a UTC time range.
type ListFilter struct {
	RoomID           int64
	From, To         time.Time // half-open [From, To), UTC
	IncludeCancelled bool
	Limit            int
}

// CreateInput is the transport-agnostic input for creating a booking.
// Times are raw RFC 3339 strings; the domain parses and validates them.
type CreateInput struct {
	RoomID     int64
	BookerName string
	StartTime  string
	EndTime    string
}

// ListInput selects the bookings of a room on one calendar day.
// TZ nil means the service default zone; an explicit empty string is invalid.
type ListInput struct {
	RoomID           int64
	Date             string // YYYY-MM-DD
	TZ               *string
	IncludeCancelled bool
}

// ListOutput is the day listing. Bookings is never nil.
type ListOutput struct {
	Bookings  []domain.Booking
	Date      string
	TZ        string // resolved IANA zone name
	Truncated bool   // true when more than MaxListRows rows matched
}

// MaxListRows caps a day listing.
const MaxListRows = 1000
