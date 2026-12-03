package http

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/testutil"
	"example.com/roombooking/internal/usecase/booking"
)

type fakeBookingUC struct {
	b          domain.Booking
	list       booking.ListOutput
	err        error
	gotCreate  booking.CreateInput
	gotID      int64
	gotList    booking.ListInput
	gotName    string
	cancelCall int
}

func (f *fakeBookingUC) Create(_ context.Context, in booking.CreateInput) (domain.Booking, error) {
	f.gotCreate = in
	return f.b, f.err
}
func (f *fakeBookingUC) Get(_ context.Context, id int64) (domain.Booking, error) {
	f.gotID = id
	return f.b, f.err
}
func (f *fakeBookingUC) List(_ context.Context, in booking.ListInput) (booking.ListOutput, error) {
	f.gotList = in
	return f.list, f.err
}
func (f *fakeBookingUC) Cancel(_ context.Context, id int64, name string) (domain.Booking, error) {
	f.cancelCall++
	f.gotID, f.gotName = id, name
	return f.b, f.err
}

func TestBookingHandler(t *testing.T) {
	testutil.CheckGoroutineLeak(t)
	ict := time.FixedZone("ICT", 7*3600)
	created := time.Date(2026, 11, 21, 10, 4, 5, 123456000, ict)
	active := domain.Booking{
		ID: 7, RoomID: 1, BookerName: "Somchai", Status: domain.BookingActive, CreatedAt: created,
		Start: time.Date(2026, 12, 1, 9, 0, 0, 0, ict), End: time.Date(2026, 12, 1, 10, 0, 0, 0, ict),
	}
	cancelledAt := time.Date(2026, 11, 22, 8, 0, 0, 0, ict)
	cancelled := active
	cancelled.Status, cancelled.CancelledAt = domain.BookingCancelled, &cancelledAt

	const activeJSON = `{"id":7,"room_id":1,"booker_name":"Somchai","start_time":"2026-12-01T02:00:00Z","end_time":"2026-12-01T03:00:00Z","status":"active","cancelled_at":null,"created_at":"2026-11-21T03:04:05.123456Z"}`
	const cancelledJSON = `{"id":7,"room_id":1,"booker_name":"Somchai","start_time":"2026-12-01T02:00:00Z","end_time":"2026-12-01T03:00:00Z","status":"cancelled","cancelled_at":"2026-11-22T01:00:00Z","created_at":"2026-11-21T03:04:05.123456Z"}`
	const createBody = `{"booker_name":"Somchai","start_time":"2026-12-01T09:00:00+07:00","end_time":"2026-12-01T10:00:00+07:00"}`
	const cancelBody = `{"booker_name":"Somchai"}`
	const problem = "application/problem+json"

	tests := []struct {
		name          string
		method, path  string
		body          string
		uc            *fakeBookingUC
		wantStatus    int
		wantCType     string
		wantBody      string
		wantInBody    []string
		wantNotInBody []string
		check         func(t *testing.T, uc *fakeBookingUC, resp *http.Response)
	}{
		// POST /rooms/:id/bookings
		{
			name: "create returns 201 with Location and UTC times", method: http.MethodPost, path: "/api/v1/rooms/1/bookings",
			body: createBody, uc: &fakeBookingUC{b: active}, wantStatus: 201, wantCType: "application/json", wantBody: activeJSON,
			check: func(t *testing.T, uc *fakeBookingUC, resp *http.Response) {
				if loc := resp.Header.Get("Location"); loc != "/api/v1/bookings/7" {
					t.Errorf("Location = %q", loc)
				}
				want := booking.CreateInput{RoomID: 1, BookerName: "Somchai",
					StartTime: "2026-12-01T09:00:00+07:00", EndTime: "2026-12-01T10:00:00+07:00"}
				if uc.gotCreate != want {
					t.Errorf("use case got %+v, want %+v", uc.gotCreate, want)
				}
			},
		},
		{name: "create returns 400 for invalid room id", method: http.MethodPost, path: "/api/v1/rooms/abc/bookings",
			body: createBody, uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem, wantInBody: []string{`"field":"id"`}},
		{name: "create returns 400 for zero room id", method: http.MethodPost, path: "/api/v1/rooms/0/bookings",
			body: createBody, uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem},
		{name: "create returns 400 for malformed JSON", method: http.MethodPost, path: "/api/v1/rooms/1/bookings",
			body: `{"booker_name":`, uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem},
		{name: "create returns 400 for non-string time", method: http.MethodPost, path: "/api/v1/rooms/1/bookings",
			body: `{"booker_name":"A","start_time":123,"end_time":"x"}`, uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem},
		{name: "create returns 400 for unknown field", method: http.MethodPost, path: "/api/v1/rooms/1/bookings",
			body: `{"booker_name":"A","start_time":"x","end_time":"y","note":"z"}`, uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem},
		{name: "create returns 404 when room missing", method: http.MethodPost, path: "/api/v1/rooms/9/bookings",
			body: createBody, uc: &fakeBookingUC{err: domain.ErrRoomNotFound}, wantStatus: 404, wantCType: problem,
			wantInBody: []string{`"detail":"room not found"`}},
		{name: "create returns 409 on overlap without leaking names", method: http.MethodPost, path: "/api/v1/rooms/1/bookings",
			body: createBody, uc: &fakeBookingUC{err: domain.ErrBookingOverlap}, wantStatus: 409, wantCType: problem,
			wantInBody: []string{`"type":"/problems/booking-conflict"`}, wantNotInBody: []string{"Somchai"}},
		{name: "create returns 422 with all field errors", method: http.MethodPost, path: "/api/v1/rooms/1/bookings",
			body: `{"booker_name":"","start_time":"2026-12-01T09:00:00","end_time":"bad"}`,
			uc: &fakeBookingUC{err: func() error {
				v := &domain.ValidationError{}
				v.Add("booker_name", "is required")
				v.Add("start_time", "must be RFC 3339 with an offset")
				v.Add("end_time", "must be RFC 3339 with an offset")
				return v
			}()},
			wantStatus: 422, wantCType: problem,
			wantInBody: []string{`"field":"booker_name"`, `"field":"start_time"`, `"field":"end_time"`}},
		{name: "create returns 503 with Retry-After when busy", method: http.MethodPost, path: "/api/v1/rooms/1/bookings",
			body: createBody, uc: &fakeBookingUC{err: domain.ErrBusy}, wantStatus: 503, wantCType: problem,
			wantInBody: []string{`"type":"/problems/busy"`},
			check: func(t *testing.T, _ *fakeBookingUC, resp *http.Response) {
				if ra := resp.Header.Get("Retry-After"); ra != "1" {
					t.Errorf("Retry-After = %q", ra)
				}
			}},
		{name: "create hides unexpected error text with 500", method: http.MethodPost, path: "/api/v1/rooms/1/bookings",
			body: createBody, uc: &fakeBookingUC{err: errors.New("pq: secret dsn")}, wantStatus: 500, wantCType: problem,
			wantNotInBody: []string{"secret"}},

		// GET /rooms/:id/bookings
		{
			name: "list returns 200 with envelope and passes query", method: http.MethodGet,
			path:       "/api/v1/rooms/1/bookings?date=2026-12-01&tz=Asia/Bangkok&include_cancelled=true",
			uc:         &fakeBookingUC{list: booking.ListOutput{Bookings: []domain.Booking{active, cancelled}, Date: "2026-12-01", TZ: "Asia/Bangkok"}},
			wantStatus: 200, wantCType: "application/json",
			wantBody: `{"data":[` + activeJSON + `,` + cancelledJSON + `],"date":"2026-12-01","tz":"Asia/Bangkok","truncated":false}`,
			check: func(t *testing.T, uc *fakeBookingUC, _ *http.Response) {
				in := uc.gotList
				if in.RoomID != 1 || in.Date != "2026-12-01" || in.TZ == nil || *in.TZ != "Asia/Bangkok" || !in.IncludeCancelled {
					t.Errorf("use case got %+v", in)
				}
			},
		},
		{
			name: "list defaults tz to nil and include_cancelled to false", method: http.MethodGet,
			path:       "/api/v1/rooms/1/bookings?date=2026-12-01",
			uc:         &fakeBookingUC{list: booking.ListOutput{Bookings: nil, Date: "2026-12-01", TZ: "Asia/Bangkok", Truncated: true}},
			wantStatus: 200, wantCType: "application/json",
			wantBody: `{"data":[],"date":"2026-12-01","tz":"Asia/Bangkok","truncated":true}`,
			check: func(t *testing.T, uc *fakeBookingUC, _ *http.Response) {
				if uc.gotList.TZ != nil || uc.gotList.IncludeCancelled {
					t.Errorf("use case got %+v", uc.gotList)
				}
			},
		},
		{
			name: "list passes explicit empty tz so the use case can reject it", method: http.MethodGet,
			path: "/api/v1/rooms/1/bookings?date=2026-12-01&tz=",
			uc:   &fakeBookingUC{err: validation("tz", "invalid")}, wantStatus: 422, wantCType: problem,
			check: func(t *testing.T, uc *fakeBookingUC, _ *http.Response) {
				if uc.gotList.TZ == nil || *uc.gotList.TZ != "" {
					t.Errorf("tz = %v, want pointer to empty string", uc.gotList.TZ)
				}
			},
		},
		{name: "list returns 400 for invalid room id", method: http.MethodGet, path: "/api/v1/rooms/-1/bookings?date=2026-12-01",
			uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem},
		{name: "list returns 404 when room missing", method: http.MethodGet, path: "/api/v1/rooms/9/bookings?date=2026-12-01",
			uc: &fakeBookingUC{err: domain.ErrRoomNotFound}, wantStatus: 404, wantCType: problem},
		{name: "list returns 422 for invalid include_cancelled without calling use case", method: http.MethodGet,
			path: "/api/v1/rooms/1/bookings?date=2026-12-01&include_cancelled=yes",
			uc:   &fakeBookingUC{}, wantStatus: 422, wantCType: problem, wantInBody: []string{`"field":"include_cancelled"`}},
		{name: "list returns 422 from use case for bad date", method: http.MethodGet, path: "/api/v1/rooms/1/bookings?date=01/12/2026",
			uc: &fakeBookingUC{err: validation("date", "must be YYYY-MM-DD")}, wantStatus: 422, wantCType: problem,
			wantInBody: []string{`"field":"date"`}},
		{name: "list returns 422 when date missing", method: http.MethodGet, path: "/api/v1/rooms/1/bookings",
			uc: &fakeBookingUC{err: validation("date", "is required")}, wantStatus: 422, wantCType: problem,
			check: func(t *testing.T, uc *fakeBookingUC, _ *http.Response) {
				if uc.gotList.Date != "" {
					t.Errorf("date = %q", uc.gotList.Date)
				}
			}},

		// GET /bookings/:id
		{name: "get returns 200", method: http.MethodGet, path: "/api/v1/bookings/7",
			uc: &fakeBookingUC{b: active}, wantStatus: 200, wantCType: "application/json", wantBody: activeJSON,
			check: func(t *testing.T, uc *fakeBookingUC, _ *http.Response) {
				if uc.gotID != 7 {
					t.Errorf("id = %d", uc.gotID)
				}
			}},
		{name: "get returns 400 for invalid id", method: http.MethodGet, path: "/api/v1/bookings/99999999999999999999",
			uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem},
		{name: "get returns 404 when missing", method: http.MethodGet, path: "/api/v1/bookings/8",
			uc: &fakeBookingUC{err: domain.ErrBookingNotFound}, wantStatus: 404, wantCType: problem,
			wantInBody: []string{`"detail":"booking not found"`}},

		// POST /bookings/:id/cancellation
		{name: "cancel returns 200 with cancelled_at", method: http.MethodPost, path: "/api/v1/bookings/7/cancellation",
			body: cancelBody, uc: &fakeBookingUC{b: cancelled}, wantStatus: 200, wantCType: "application/json", wantBody: cancelledJSON,
			check: func(t *testing.T, uc *fakeBookingUC, _ *http.Response) {
				if uc.gotID != 7 || uc.gotName != "Somchai" {
					t.Errorf("use case got id=%d name=%q", uc.gotID, uc.gotName)
				}
			}},
		{name: "cancel returns 400 for invalid id", method: http.MethodPost, path: "/api/v1/bookings/abc/cancellation",
			body: cancelBody, uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem,
			check: func(t *testing.T, uc *fakeBookingUC, _ *http.Response) {
				if uc.cancelCall != 0 {
					t.Error("use case must not be called")
				}
			}},
		{name: "cancel returns 400 for malformed JSON", method: http.MethodPost, path: "/api/v1/bookings/7/cancellation",
			body: `{`, uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem},
		{name: "cancel returns 400 for unknown field", method: http.MethodPost, path: "/api/v1/bookings/7/cancellation",
			body: `{"booker_name":"A","force":true}`, uc: &fakeBookingUC{}, wantStatus: 400, wantCType: problem},
		{name: "cancel returns 403 on booker mismatch", method: http.MethodPost, path: "/api/v1/bookings/7/cancellation",
			body: `{"booker_name":"Other"}`, uc: &fakeBookingUC{err: domain.ErrBookerMismatch}, wantStatus: 403, wantCType: problem,
			wantInBody: []string{`"type":"/problems/booker-mismatch"`}, wantNotInBody: []string{"Somchai"}},
		{name: "cancel returns 404 when missing", method: http.MethodPost, path: "/api/v1/bookings/8/cancellation",
			body: cancelBody, uc: &fakeBookingUC{err: domain.ErrBookingNotFound}, wantStatus: 404, wantCType: problem},
		{name: "cancel returns 409 when already ended", method: http.MethodPost, path: "/api/v1/bookings/7/cancellation",
			body: cancelBody, uc: &fakeBookingUC{err: domain.ErrBookingEnded}, wantStatus: 409, wantCType: problem,
			wantInBody: []string{`"type":"/problems/booking-ended"`}},
		{name: "cancel returns 422 when booker_name blank", method: http.MethodPost, path: "/api/v1/bookings/7/cancellation",
			body: `{"booker_name":" "}`, uc: &fakeBookingUC{err: validation("booker_name", "is required")}, wantStatus: 422, wantCType: problem,
			wantInBody: []string{`"field":"booker_name"`}},
		{name: "cancel returns 503 when busy", method: http.MethodPost, path: "/api/v1/bookings/7/cancellation",
			body: cancelBody, uc: &fakeBookingUC{err: domain.ErrBusy}, wantStatus: 503, wantCType: problem},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newHandlerApp(NewBookingHandler(tt.uc).Register)
			resp, body := doRequest(t, app, tt.method, tt.path, tt.body)
			if resp.StatusCode != tt.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, tt.wantStatus, body)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, tt.wantCType) {
				t.Errorf("Content-Type = %q, want %q", ct, tt.wantCType)
			}
			if tt.wantBody != "" && body != tt.wantBody {
				t.Errorf("body = %s\nwant   %s", body, tt.wantBody)
			}
			for _, s := range tt.wantInBody {
				if !strings.Contains(body, s) {
					t.Errorf("body %s missing %s", body, s)
				}
			}
			for _, s := range tt.wantNotInBody {
				if strings.Contains(body, s) {
					t.Errorf("body %s must not contain %s", body, s)
				}
			}
			if tt.check != nil {
				tt.check(t, tt.uc, resp)
			}
		})
	}
}

func TestBookingHandlerBodyTooLarge(t *testing.T) {
	h := NewBookingHandler(&fakeBookingUC{}).Register
	t.Run("create returns 413", func(t *testing.T) { assertBodyTooLarge(t, h, "/api/v1/rooms/1/bookings") })
	t.Run("cancel returns 413", func(t *testing.T) { assertBodyTooLarge(t, h, "/api/v1/bookings/7/cancellation") })
}
