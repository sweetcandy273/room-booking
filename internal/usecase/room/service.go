package room

import (
	"context"
	"time"

	"example.com/roombooking/internal/domain"
)

// Service implements the room use cases.
type Service struct {
	repo Repository
	now  func() time.Time
}

// NewService builds a Service. now is injected so tests are deterministic.
func NewService(repo Repository, now func() time.Time) *Service {
	return &Service{repo: repo, now: now}
}

// Create validates and stores a room.
func (s *Service) Create(ctx context.Context, in CreateInput) (domain.Room, error) {
	r, err := domain.NewRoom(in.Name, in.Capacity, s.now().UTC().Truncate(time.Microsecond))
	if err != nil {
		return domain.Room{}, err
	}
	if err := s.repo.Create(ctx, &r); err != nil {
		return domain.Room{}, err
	}
	return r, nil
}

// Get returns one room.
func (s *Service) Get(ctx context.Context, id int64) (domain.Room, error) {
	return s.repo.GetByID(ctx, id)
}

// List returns one page of rooms. Nil page/page size use the defaults.
func (s *Service) List(ctx context.Context, in ListInput) (ListOutput, error) {
	page, size := DefaultPage, DefaultPageSize
	if in.Page != nil {
		page = *in.Page
	}
	if in.PageSize != nil {
		size = *in.PageSize
	}
	v := &domain.ValidationError{}
	if page < 1 || page > MaxPage {
		v.Add("page", "must be between 1 and 10000")
	}
	if size < 1 || size > MaxPageSize {
		v.Add("page_size", "must be between 1 and 100")
	}
	if err := v.OrNil(); err != nil {
		return ListOutput{}, err
	}
	items, total, err := s.repo.List(ctx, (page-1)*size, size)
	if err != nil {
		return ListOutput{}, err
	}
	if items == nil {
		items = []domain.Room{}
	}
	return ListOutput{Items: items, Page: page, PageSize: size, Total: total}, nil
}
