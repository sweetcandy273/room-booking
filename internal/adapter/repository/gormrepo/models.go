// Package gormrepo implements the use case output ports with GORM.
// GORM models live here and are mapped to/from domain entities; the domain
// package never sees gorm tags. Queries are portable across PostgreSQL and
// MySQL/MariaDB; the only dialect switch is txOptions in tx.go.
package gormrepo

import (
	"strings"
	"time"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/usecase/booking"
	"example.com/roombooking/internal/usecase/room"
)

// Compile-time port checks.
var (
	_ room.Repository    = (*RoomRepo)(nil)
	_ booking.Repository = (*BookingRepo)(nil)
)

// roomModel tags are used for the SQLite AutoMigrate in unit tests only; the
// production schema comes from migrations/{postgres,mysql}.
type roomModel struct {
	ID        int64     `gorm:"primaryKey"`
	Name      string    `gorm:"size:100;not null"`
	NameKey   string    `gorm:"size:255;not null;uniqueIndex:uq_rooms_name_key"`
	Capacity  int       `gorm:"not null"`
	CreatedAt time.Time `gorm:"not null"`
}

func (roomModel) TableName() string { return "rooms" }

type bookingModel struct {
	ID          int64     `gorm:"primaryKey"`
	RoomID      int64     `gorm:"not null;index:idx_bookings_room_status_start,priority:1"`
	BookerName  string    `gorm:"size:100;not null"`
	Status      string    `gorm:"size:16;not null;default:active;index:idx_bookings_room_status_start,priority:2"`
	StartAt     time.Time `gorm:"not null;index:idx_bookings_room_status_start,priority:3"`
	EndAt       time.Time `gorm:"not null;index:idx_bookings_room_status_start,priority:4"`
	CancelledAt *time.Time
	CreatedAt   time.Time `gorm:"not null"`
}

func (bookingModel) TableName() string { return "bookings" }

// roomBookingRow is the LEFT JOIN projection of the day list: the booking
// columns are nil when the room exists but has no matching booking.
type roomBookingRow struct {
	RoomID      int64
	ID          *int64
	BookerName  *string
	StartAt     *time.Time
	EndAt       *time.Time
	Status      *string
	CancelledAt *time.Time
	CreatedAt   *time.Time
}

// AutoMigrateForTests creates tables for SQLite unit tests. Production schema
// changes go through versioned SQL migrations.
func AutoMigrateForTests(db interface{ AutoMigrate(...any) error }) error {
	return db.AutoMigrate(&roomModel{}, &bookingModel{})
}

// dbTime normalizes a time to what the database stores: UTC, microsecond
// precision (DATETIME(6) rounds, so truncate ourselves to keep read == write).
func dbTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

func toRoomModel(r domain.Room) roomModel {
	key := r.NameKey
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(r.Name))
	}
	return roomModel{ID: r.ID, Name: r.Name, NameKey: key, Capacity: r.Capacity, CreatedAt: dbTime(r.CreatedAt)}
}

func (m roomModel) toDomain() domain.Room {
	return domain.Room{
		ID: m.ID, Name: m.Name, NameKey: strings.ToLower(m.Name),
		Capacity: m.Capacity, CreatedAt: m.CreatedAt.UTC(),
	}
}

func toBookingModel(b domain.Booking) bookingModel {
	m := bookingModel{
		ID: b.ID, RoomID: b.RoomID, BookerName: b.BookerName, Status: string(b.Status),
		StartAt: dbTime(b.Start), EndAt: dbTime(b.End), CreatedAt: dbTime(b.CreatedAt),
	}
	if b.CancelledAt != nil {
		t := dbTime(*b.CancelledAt)
		m.CancelledAt = &t
	}
	return m
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (m bookingModel) toDomain() domain.Booking {
	return domain.Booking{
		ID: m.ID, RoomID: m.RoomID, BookerName: m.BookerName,
		Start: m.StartAt.UTC(), End: m.EndAt.UTC(), Status: domain.BookingStatus(m.Status),
		CancelledAt: utcPtr(m.CancelledAt), CreatedAt: m.CreatedAt.UTC(),
	}
}

// toDomain maps a joined row; ok is false when the room matched without a booking.
func (r roomBookingRow) toDomain() (domain.Booking, bool) {
	if r.ID == nil || r.BookerName == nil || r.StartAt == nil || r.EndAt == nil || r.Status == nil || r.CreatedAt == nil {
		return domain.Booking{}, false
	}
	return domain.Booking{
		ID: *r.ID, RoomID: r.RoomID, BookerName: *r.BookerName,
		Start: r.StartAt.UTC(), End: r.EndAt.UTC(), Status: domain.BookingStatus(*r.Status),
		CancelledAt: utcPtr(r.CancelledAt), CreatedAt: r.CreatedAt.UTC(),
	}, true
}
