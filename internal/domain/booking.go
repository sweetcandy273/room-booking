package domain

import (
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MinBookingDuration = 15 * time.Minute
	MaxBookingDuration = 4 * time.Hour
	MaxBookerNameLen   = 100
	// MaxYear is the last UTC year a booking instant may fall in. Anything later is
	// outside what the databases store and what RFC 3339 formatting round-trips safely.
	MaxYear = 9998
)

// BookingStatus is the lifecycle state of a booking.
type BookingStatus string

const (
	BookingActive    BookingStatus = "active"
	BookingCancelled BookingStatus = "cancelled"
)

// Booking reserves a room for the half-open interval [Start, End). Times are UTC.
type Booking struct {
	ID          int64
	RoomID      int64
	BookerName  string
	Start       time.Time
	End         time.Time
	Status      BookingStatus
	CancelledAt *time.Time
	CreatedAt   time.Time
}

// NewBooking parses and validates a booking request. All field errors are
// collected so the client sees them at once. Times must be RFC 3339 with an
// explicit offset and minute precision; they are normalized to UTC.
func NewBooking(roomID int64, bookerName, startRaw, endRaw string, now time.Time) (Booking, error) {
	v := &ValidationError{}
	name := ValidateBookerName(v, bookerName)

	start, startOK := parseMinute(v, "start_time", startRaw)
	end, endOK := parseMinute(v, "end_time", endRaw)
	if startOK && start.Before(now) {
		v.Add("start_time", "must not be in the past")
	}
	if startOK && endOK {
		d := end.Sub(start)
		switch {
		case d <= 0:
			v.Add("end_time", "must be after start_time")
		case d < MinBookingDuration:
			v.Add("end_time", "booking must last at least 15 minutes")
		case d > MaxBookingDuration:
			v.Add("end_time", "booking must last at most 4 hours")
		}
	}
	if err := v.OrNil(); err != nil {
		return Booking{}, err
	}
	return Booking{
		RoomID: roomID, BookerName: name, Start: start, End: end,
		Status: BookingActive, CreatedAt: now,
	}, nil
}

// ValidateBookerName trims raw and records a "booker_name" field error on v when
// it is empty, longer than MaxBookerNameLen runes, or contains control or
// invisible formatting characters. It returns the trimmed name.
func ValidateBookerName(v *ValidationError, raw string) string {
	name := strings.TrimSpace(raw)
	switch {
	case name == "":
		v.Add("booker_name", "is required")
	case utf8.RuneCountInString(name) > MaxBookerNameLen:
		v.Add("booker_name", "must be at most 100 characters")
	case hasInvisibleRune(name):
		v.Add("booker_name", errInvisibleChars)
	}
	return name
}

func parseMinute(v *ValidationError, field, raw string) (time.Time, bool) {
	if raw == "" {
		v.Add(field, "is required")
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		v.Add(field, "must be RFC 3339 with a UTC offset, e.g. 2026-12-01T09:00:00+07:00")
		return time.Time{}, false
	}
	if t.Second() != 0 || t.Nanosecond() != 0 {
		v.Add(field, "must be minute precision (seconds must be 00)")
		return time.Time{}, false
	}
	t = t.UTC()
	if t.Year() > MaxYear {
		v.Add(field, "must be before the year 9999 (UTC)")
		return time.Time{}, false
	}
	return t, true
}

// Overlaps reports whether the booking intersects [start, end) (half-open).
// It does not look at Status; callers filter active bookings.
func (b Booking) Overlaps(start, end time.Time) bool {
	return b.Start.Before(end) && start.Before(b.End)
}

// CanBeCancelledBy applies the cancel rules in order: booker name must match
// (trimmed, case-insensitive) -> ErrBookerMismatch; an already cancelled
// booking is fine (idempotent) -> nil; a finished booking (now >= End) ->
// ErrBookingEnded. A booking in progress can be cancelled.
func (b Booking) CanBeCancelledBy(name string, now time.Time) error {
	if !strings.EqualFold(strings.TrimSpace(name), strings.TrimSpace(b.BookerName)) {
		return ErrBookerMismatch
	}
	if b.Status == BookingCancelled {
		return nil
	}
	if !now.Before(b.End) {
		return ErrBookingEnded
	}
	return nil
}
