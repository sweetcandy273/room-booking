package gormrepo

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"example.com/roombooking/internal/domain"
)

// RoomRepo implements room.Repository.
type RoomRepo struct{ db *gorm.DB }

// NewRoomRepo builds a RoomRepo on db.
func NewRoomRepo(db *gorm.DB) *RoomRepo { return &RoomRepo{db: db} }

// Create inserts the room (1 statement). The unique name_key index decides
// duplicates, so concurrent creates of the same name yield ErrRoomNameTaken.
func (r *RoomRepo) Create(ctx context.Context, room *domain.Room) error {
	m := toRoomModel(*room)
	if err := r.db.WithContext(ctx).Create(&m).Error; err != nil {
		if isUniqueViolation(err) {
			return domain.ErrRoomNameTaken
		}
		return fmt.Errorf("insert room: %w", err)
	}
	room.ID = m.ID
	room.CreatedAt = m.CreatedAt
	return nil
}

const roomColumns = "id, name, capacity, created_at"

// GetByID returns one room (1 statement).
func (r *RoomRepo) GetByID(ctx context.Context, id int64) (domain.Room, error) {
	var m roomModel
	err := r.db.WithContext(ctx).Select(roomColumns).Where("id = ?", id).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.Room{}, domain.ErrRoomNotFound
	}
	if err != nil {
		return domain.Room{}, fmt.Errorf("get room: %w", err)
	}
	return m.toDomain(), nil
}

// List returns one page ordered by name_key, id plus the total (2 statements).
func (r *RoomRepo) List(ctx context.Context, offset, limit int) ([]domain.Room, int64, error) {
	db := r.db.WithContext(ctx)
	var total int64
	if err := db.Model(&roomModel{}).Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count rooms: %w", err)
	}
	rooms := make([]domain.Room, 0, max(limit, 0))
	if total == 0 || limit <= 0 {
		return rooms, total, nil
	}
	var rows []roomModel
	err := db.Select(roomColumns).Order("name_key ASC, id ASC").Limit(limit).Offset(offset).Find(&rows).Error
	if err != nil {
		return nil, 0, fmt.Errorf("list rooms: %w", err)
	}
	for _, m := range rows {
		rooms = append(rooms, m.toDomain())
	}
	return rooms, total, nil
}
