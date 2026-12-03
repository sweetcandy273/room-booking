package domain

import (
	"strings"
	"time"
	"unicode/utf8"
)

const (
	MaxRoomNameLen = 100
	MinCapacity    = 1
	MaxCapacity    = 1000
)

// Room is a bookable meeting room.
type Room struct {
	ID   int64
	Name string
	// NameKey is lower(trim(name)); a unique index on it makes names case-insensitively unique.
	NameKey   string
	Capacity  int
	CreatedAt time.Time
}

// NewRoom validates input and builds a room. capacity is a pointer so that a
// missing value can be reported as "is required".
func NewRoom(name string, capacity *int, now time.Time) (Room, error) {
	name = strings.TrimSpace(name)
	v := &ValidationError{}
	switch {
	case name == "":
		v.Add("name", "is required")
	case utf8.RuneCountInString(name) > MaxRoomNameLen:
		v.Add("name", "must be at most 100 characters")
	case hasInvisibleRune(name):
		v.Add("name", errInvisibleChars)
	}
	switch {
	case capacity == nil:
		v.Add("capacity", "is required")
	case *capacity < MinCapacity || *capacity > MaxCapacity:
		v.Add("capacity", "must be between 1 and 1000")
	}
	if err := v.OrNil(); err != nil {
		return Room{}, err
	}
	return Room{Name: name, NameKey: strings.ToLower(name), Capacity: *capacity, CreatedAt: now}, nil
}
