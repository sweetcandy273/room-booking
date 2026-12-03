// Package room contains the application business rules (use cases) for rooms.
// It depends only on the domain package and on the ports it defines here.
package room

import (
	"context"

	"example.com/roombooking/internal/domain"
)

// Repository is an output port implemented by the persistence adapter.
type Repository interface {
	// Create inserts the room and sets r.ID. Returns domain.ErrRoomNameTaken
	// when the normalized name already exists.
	Create(ctx context.Context, r *domain.Room) error
	// GetByID returns domain.ErrRoomNotFound when the room does not exist.
	GetByID(ctx context.Context, id int64) (domain.Room, error)
	// List returns one page ordered by name_key, id plus the total row count.
	List(ctx context.Context, offset, limit int) ([]domain.Room, int64, error)
}

// CreateInput is the transport-agnostic input for creating a room.
// Capacity is a pointer so a missing value is reported as "is required".
type CreateInput struct {
	Name     string
	Capacity *int
}

// ListInput carries optional paging parameters; nil means "use the default".
type ListInput struct {
	Page     *int
	PageSize *int
}

// ListOutput is one page of rooms. Items is never nil.
type ListOutput struct {
	Items    []domain.Room
	Page     int
	PageSize int
	Total    int64
}

const (
	DefaultPage     = 1
	MaxPage         = 10000
	DefaultPageSize = 20
	MaxPageSize     = 100
)
