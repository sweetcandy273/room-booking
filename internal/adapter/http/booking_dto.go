package http

import (
	"time"

	"example.com/roombooking/internal/domain"
)

// createBookingRequest is the POST /rooms/:id/bookings body. Times stay raw
// strings; the domain parses and validates them (422 on bad format).
type createBookingRequest struct {
	BookerName string `json:"booker_name"`
	StartTime  string `json:"start_time"`
	EndTime    string `json:"end_time"`
}

// cancelBookingRequest is the POST /bookings/:id/cancellation body.
type cancelBookingRequest struct {
	BookerName string `json:"booker_name"`
}

// bookingResponse is the Booking JSON. Times are explicit UTC strings.
type bookingResponse struct {
	ID          int64   `json:"id"`
	RoomID      int64   `json:"room_id"`
	BookerName  string  `json:"booker_name"`
	StartTime   string  `json:"start_time"`
	EndTime     string  `json:"end_time"`
	Status      string  `json:"status"`
	CancelledAt *string `json:"cancelled_at"`
	CreatedAt   string  `json:"created_at"`
}

// bookingListResponse is the day listing envelope; data is never null.
type bookingListResponse struct {
	Data      []bookingResponse `json:"data"`
	Date      string            `json:"date"`
	TZ        string            `json:"tz"`
	Truncated bool              `json:"truncated"`
}

func toBookingResponse(b domain.Booking) bookingResponse {
	var cancelled *string
	if b.CancelledAt != nil {
		s := b.CancelledAt.UTC().Format(time.RFC3339Nano)
		cancelled = &s
	}
	return bookingResponse{
		ID:          b.ID,
		RoomID:      b.RoomID,
		BookerName:  b.BookerName,
		StartTime:   b.Start.UTC().Format(time.RFC3339),
		EndTime:     b.End.UTC().Format(time.RFC3339),
		Status:      string(b.Status),
		CancelledAt: cancelled,
		CreatedAt:   b.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}
