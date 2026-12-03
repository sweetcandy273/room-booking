package gormrepo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/usecase/booking"
)

// BookingRepo implements booking.Repository.
type BookingRepo struct{ db *gorm.DB }

// NewBookingRepo builds a BookingRepo on db.
func NewBookingRepo(db *gorm.DB) *BookingRepo { return &BookingRepo{db: db} }

// Create enforces the no-overlap rule and inserts the booking in one
// READ COMMITTED transaction (3 statements, plus the dialect's lock-timeout
// statement(s): +1 on PostgreSQL, +2 on MySQL, see lockTimeoutSQL):
//
//  1. SELECT id FROM rooms WHERE id = ? FOR UPDATE  (serializes bookers of this room)
//  2. overlap check on active bookings
//  3. INSERT
//
// Deadlocks are retried; lock timeout or exhausted retries return domain.ErrBusy.
func (r *BookingRepo) Create(ctx context.Context, b *domain.Booking) error {
	var m bookingModel
	err := withTx(ctx, r.db, func(tx *gorm.DB) error {
		var locked roomModel
		err := tx.Select("id").Where("id = ?", b.RoomID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&locked).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domain.ErrRoomNotFound
		}
		if err != nil {
			return fmt.Errorf("lock room: %w", err)
		}

		// A stored booking is at most MaxBookingDuration long (domain + CHECK), so
		// anything overlapping [start, end) starts within (start-4h, end): this
		// bounds the index range instead of scanning the room's history.
		start, end := dbTime(b.Start), dbTime(b.End)
		var hit []int64
		err = tx.Model(&bookingModel{}).Select("1").
			Where("room_id = ? AND status = ? AND start_at < ? AND start_at >= ? AND end_at > ?",
				b.RoomID, string(domain.BookingActive), end, start.Add(-domain.MaxBookingDuration), start).
			Limit(1).Scan(&hit).Error
		if err != nil {
			return fmt.Errorf("check overlap: %w", err)
		}
		if len(hit) > 0 {
			return domain.ErrBookingOverlap
		}

		m = toBookingModel(*b)
		m.ID = 0
		if err := tx.Create(&m).Error; err != nil {
			if isForeignKeyViolation(err) {
				return domain.ErrRoomNotFound
			}
			return fmt.Errorf("insert booking: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	b.ID = m.ID
	b.CreatedAt = m.CreatedAt
	return nil
}

const bookingColumns = "id, room_id, booker_name, start_at, end_at, status, cancelled_at, created_at"

// GetByID returns one booking (1 statement).
func (r *BookingRepo) GetByID(ctx context.Context, id int64) (domain.Booking, error) {
	var m bookingModel
	err := r.db.WithContext(ctx).Select(bookingColumns).Where("id = ?", id).Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return domain.Booking{}, domain.ErrBookingNotFound
	}
	if err != nil {
		return domain.Booking{}, fmt.Errorf("get booking: %w", err)
	}
	return m.toDomain(), nil
}

// ListForRoomInRange returns the room's bookings overlapping [From, To) with a
// single LEFT JOIN query: no rows means the room does not exist, one row with
// a NULL booking means it exists without bookings. Limit <= 0 falls back to
// booking.MaxListRows+1 so the query is always bounded.
func (r *BookingRepo) ListForRoomInRange(ctx context.Context, f booking.ListFilter) ([]domain.Booking, error) {
	statuses := []string{string(domain.BookingActive)}
	if f.IncludeCancelled {
		statuses = append(statuses, string(domain.BookingCancelled))
	}
	limit := f.Limit
	if limit <= 0 {
		limit = booking.MaxListRows + 1
	}
	from, to := dbTime(f.From), dbTime(f.To)

	var rows []roomBookingRow
	err := r.db.WithContext(ctx).Table("rooms AS r").
		Select("r.id AS room_id, b.id AS id, b.booker_name AS booker_name, b.start_at AS start_at, "+
			"b.end_at AS end_at, b.status AS status, b.cancelled_at AS cancelled_at, b.created_at AS created_at").
		Joins("LEFT JOIN bookings AS b ON b.room_id = r.id AND b.status IN ? AND b.start_at < ? AND b.start_at >= ? AND b.end_at > ?",
			statuses, to, from.Add(-domain.MaxBookingDuration), from).
		Where("r.id = ?", f.RoomID).
		Order("b.start_at ASC, b.id ASC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list bookings: %w", err)
	}
	if len(rows) == 0 {
		return nil, domain.ErrRoomNotFound
	}
	out := make([]domain.Booking, 0, len(rows))
	for _, row := range rows {
		if bk, ok := row.toDomain(); ok {
			out = append(out, bk)
		}
	}
	return out, nil
}

// MarkCancelled cancels the booking only while it is still active (1 statement).
// The predicate makes concurrent cancels safe: exactly one reports true.
func (r *BookingRepo) MarkCancelled(ctx context.Context, id int64, at time.Time) (bool, error) {
	res := r.db.WithContext(ctx).Model(&bookingModel{}).
		Where("id = ? AND status = ?", id, string(domain.BookingActive)).
		Updates(map[string]any{"status": string(domain.BookingCancelled), "cancelled_at": dbTime(at)})
	if res.Error != nil {
		return false, fmt.Errorf("cancel booking: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}
