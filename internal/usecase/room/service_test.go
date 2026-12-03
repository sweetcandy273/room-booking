package room

import (
	"context"
	"errors"
	"testing"
	"time"

	"example.com/roombooking/internal/domain"
)

var fixedNow = time.Date(2026, 11, 21, 3, 4, 5, 123456789, time.UTC)

type fakeRepo struct {
	rooms     []domain.Room
	createErr error
	getErr    error
	listErr   error

	created    []domain.Room
	gotOffset  int
	gotLimit   int
	listCalled bool
}

func (f *fakeRepo) Create(_ context.Context, r *domain.Room) error {
	if f.createErr != nil {
		return f.createErr
	}
	r.ID = int64(len(f.rooms) + 1)
	f.rooms = append(f.rooms, *r)
	f.created = append(f.created, *r)
	return nil
}

func (f *fakeRepo) GetByID(_ context.Context, id int64) (domain.Room, error) {
	if f.getErr != nil {
		return domain.Room{}, f.getErr
	}
	for _, r := range f.rooms {
		if r.ID == id {
			return r, nil
		}
	}
	return domain.Room{}, domain.ErrRoomNotFound
}

func (f *fakeRepo) List(_ context.Context, offset, limit int) ([]domain.Room, int64, error) {
	f.listCalled = true
	f.gotOffset, f.gotLimit = offset, limit
	if f.listErr != nil {
		return nil, 0, f.listErr
	}
	total := int64(len(f.rooms))
	if offset >= len(f.rooms) {
		return nil, total, nil
	}
	end := min(offset+limit, len(f.rooms))
	return f.rooms[offset:end], total, nil
}

func newSvc(repo *fakeRepo) *Service {
	return NewService(repo, func() time.Time { return fixedNow })
}

func intp(i int) *int { return &i }

func seed(n int) *fakeRepo {
	f := &fakeRepo{}
	for i := 1; i <= n; i++ {
		f.rooms = append(f.rooms, domain.Room{ID: int64(i), Name: "r", Capacity: 1})
	}
	return f
}

func TestService_Create(t *testing.T) {
	boom := errors.New("db down")
	tests := []struct {
		name    string
		in      CreateInput
		repoErr error
		wantErr error
		wantKey string
		wantNil bool // repo must not be called
	}{
		{name: "creates room with trimmed name, key and clock (AC-1.1)", in: CreateInput{Name: "  Alpha ", Capacity: intp(10)}, wantKey: "alpha"},
		{name: "returns validation error without calling repo (AC-1.2)", in: CreateInput{Name: " ", Capacity: intp(10)}, wantErr: domain.ErrInvalidInput, wantNil: true},
		{name: "returns validation error on missing capacity", in: CreateInput{Name: "A"}, wantErr: domain.ErrInvalidInput, wantNil: true},
		{name: "propagates ErrRoomNameTaken (AC-1.6)", in: CreateInput{Name: "Alpha", Capacity: intp(1)}, repoErr: domain.ErrRoomNameTaken, wantErr: domain.ErrRoomNameTaken},
		{name: "propagates unexpected repo error", in: CreateInput{Name: "Alpha", Capacity: intp(1)}, repoErr: boom, wantErr: boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &fakeRepo{createErr: tt.repoErr}
			got, err := newSvc(repo).Create(context.Background(), tt.in)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if tt.wantNil && len(repo.created) != 0 {
					t.Fatalf("repo.Create called on invalid input")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.ID == 0 || got.Name != "Alpha" || got.NameKey != tt.wantKey || got.Capacity != 10 {
				t.Fatalf("got %+v", got)
			}
			want := fixedNow.Truncate(time.Microsecond)
			if !got.CreatedAt.Equal(want) {
				t.Fatalf("CreatedAt = %v, want %v (microsecond truncated)", got.CreatedAt, want)
			}
		})
	}
}

func TestService_Get(t *testing.T) {
	boom := errors.New("db down")
	tests := []struct {
		name    string
		id      int64
		getErr  error
		wantErr error
	}{
		{name: "returns room (AC-2.1)", id: 1},
		{name: "returns ErrRoomNotFound when missing (AC-2.2)", id: 99, wantErr: domain.ErrRoomNotFound},
		{name: "propagates repo error", id: 1, getErr: boom, wantErr: boom},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := seed(1)
			repo.getErr = tt.getErr
			got, err := newSvc(repo).Get(context.Background(), tt.id)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil || got.ID != tt.id {
				t.Fatalf("got %+v err %v", got, err)
			}
		})
	}
}

func TestService_List(t *testing.T) {
	boom := errors.New("db down")
	tests := []struct {
		name       string
		rooms      int
		in         ListInput
		listErr    error
		wantErr    error
		wantFields []string
		wantRepo   bool
		wantOffset int
		wantLimit  int
		wantItems  int
		wantPage   int
		wantSize   int
		wantTotal  int64
	}{
		{name: "defaults to page 1 size 20 (AC-3.1)", rooms: 25, wantRepo: true, wantOffset: 0, wantLimit: 20, wantItems: 20, wantPage: 1, wantSize: 20, wantTotal: 25},
		{name: "page 2 returns remaining 5 (AC-3.2)", rooms: 25, in: ListInput{Page: intp(2), PageSize: intp(20)}, wantRepo: true, wantOffset: 20, wantLimit: 20, wantItems: 5, wantPage: 2, wantSize: 20, wantTotal: 25},
		{name: "page beyond end gives empty non-nil items and real total (AC-3.2)", rooms: 25, in: ListInput{Page: intp(3)}, wantRepo: true, wantOffset: 40, wantLimit: 20, wantItems: 0, wantPage: 3, wantSize: 20, wantTotal: 25},
		{name: "no rooms gives empty items and total 0 (AC-3.4)", rooms: 0, wantRepo: true, wantItems: 0, wantLimit: 20, wantPage: 1, wantSize: 20, wantTotal: 0},
		{name: "page_size 100 is accepted", rooms: 3, in: ListInput{PageSize: intp(100)}, wantRepo: true, wantLimit: 100, wantItems: 3, wantPage: 1, wantSize: 100, wantTotal: 3},
		{name: "page_size 1 and page 10000 accepted", rooms: 1, in: ListInput{Page: intp(10000), PageSize: intp(1)}, wantRepo: true, wantOffset: 9999, wantLimit: 1, wantItems: 0, wantPage: 10000, wantSize: 1, wantTotal: 1},
		{name: "page_size 101 rejected (AC-3.3)", in: ListInput{PageSize: intp(101)}, wantErr: domain.ErrInvalidInput, wantFields: []string{"page_size"}},
		{name: "page_size 0 rejected (AC-3.3)", in: ListInput{PageSize: intp(0)}, wantErr: domain.ErrInvalidInput, wantFields: []string{"page_size"}},
		{name: "page 0 rejected (AC-3.3)", in: ListInput{Page: intp(0)}, wantErr: domain.ErrInvalidInput, wantFields: []string{"page"}},
		{name: "page 10001 rejected", in: ListInput{Page: intp(10001)}, wantErr: domain.ErrInvalidInput, wantFields: []string{"page"}},
		{name: "reports both invalid fields at once", in: ListInput{Page: intp(-1), PageSize: intp(500)}, wantErr: domain.ErrInvalidInput, wantFields: []string{"page", "page_size"}},
		{name: "propagates repo error", listErr: boom, wantErr: boom, wantRepo: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := seed(tt.rooms)
			repo.listErr = tt.listErr
			got, err := newSvc(repo).List(context.Background(), tt.in)
			if repo.listCalled != tt.wantRepo {
				t.Fatalf("repo called = %v, want %v", repo.listCalled, tt.wantRepo)
			}
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				var ve *domain.ValidationError
				if tt.wantFields != nil {
					if !errors.As(err, &ve) || len(ve.Fields) != len(tt.wantFields) {
						t.Fatalf("validation fields = %v, want %v", err, tt.wantFields)
					}
					for i, f := range tt.wantFields {
						if ve.Fields[i].Field != f {
							t.Fatalf("field[%d] = %q, want %q", i, ve.Fields[i].Field, f)
						}
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if repo.gotOffset != tt.wantOffset || repo.gotLimit != tt.wantLimit {
				t.Fatalf("repo offset/limit = %d/%d, want %d/%d", repo.gotOffset, repo.gotLimit, tt.wantOffset, tt.wantLimit)
			}
			if got.Items == nil || len(got.Items) != tt.wantItems {
				t.Fatalf("items = %v (nil=%v), want %d non-nil", got.Items, got.Items == nil, tt.wantItems)
			}
			if got.Page != tt.wantPage || got.PageSize != tt.wantSize || got.Total != tt.wantTotal {
				t.Fatalf("meta = %d/%d/%d, want %d/%d/%d", got.Page, got.PageSize, got.Total, tt.wantPage, tt.wantSize, tt.wantTotal)
			}
		})
	}
}
