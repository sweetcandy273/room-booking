package http

import (
	"time"

	"example.com/roombooking/internal/domain"
)

// createRoomRequest is the POST /rooms body. Capacity is a pointer so a missing
// value becomes a 422 "is required" instead of a silent zero.
type createRoomRequest struct {
	Name     string `json:"name"`
	Capacity *int   `json:"capacity"`
}

// roomResponse is the Room JSON (times in UTC, RFC 3339).
type roomResponse struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Capacity  int    `json:"capacity"`
	CreatedAt string `json:"created_at"`
}

func toRoomResponse(r domain.Room) roomResponse {
	return roomResponse{
		ID:        r.ID,
		Name:      r.Name,
		Capacity:  r.Capacity,
		CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
}
