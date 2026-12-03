package http

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/testutil"
	"example.com/roombooking/internal/usecase/room"
)

type fakeRoomUC struct {
	room      domain.Room
	list      room.ListOutput
	err       error
	gotCreate room.CreateInput
	gotID     int64
	gotList   room.ListInput
}

func (f *fakeRoomUC) Create(_ context.Context, in room.CreateInput) (domain.Room, error) {
	f.gotCreate = in
	return f.room, f.err
}
func (f *fakeRoomUC) Get(_ context.Context, id int64) (domain.Room, error) {
	f.gotID = id
	return f.room, f.err
}
func (f *fakeRoomUC) List(_ context.Context, in room.ListInput) (room.ListOutput, error) {
	f.gotList = in
	return f.list, f.err
}

// newTestApp builds an app with the real ErrorHandler and a 64 KB body limit.
func newHandlerApp(register func(fiber.Router)) *fiber.App {
	app := fiber.New(fiber.Config{
		ErrorHandler: ErrorHandler(slog.New(slog.NewTextHandler(io.Discard, nil))),
		BodyLimit:    64 * 1024,
	})
	register(app.Group("/api/v1"))
	return app
}

func validation(field, msg string) error {
	v := &domain.ValidationError{}
	v.Add(field, msg)
	return v
}

func doRequest(t *testing.T, app *fiber.App, method, path, body string) (*http.Response, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return resp, string(b)
}

func TestRoomHandler(t *testing.T) {
	testutil.CheckGoroutineLeak(t)
	created := time.Date(2026, 11, 21, 10, 4, 5, 123456000, time.FixedZone("ICT", 7*3600))
	sample := domain.Room{ID: 5, Name: "Alpha", Capacity: 10, CreatedAt: created}
	const sampleJSON = `{"id":5,"name":"Alpha","capacity":10,"created_at":"2026-11-21T03:04:05.123456Z"}`

	tests := []struct {
		name         string
		method, path string
		body         string
		uc           *fakeRoomUC
		wantStatus   int
		wantCType    string
		wantBody     string // exact body when set
		wantInBody   []string
		check        func(t *testing.T, uc *fakeRoomUC, resp *http.Response)
	}{
		{
			name: "create returns 201 with Location and UTC time", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":"Alpha","capacity":10}`, uc: &fakeRoomUC{room: sample},
			wantStatus: 201, wantCType: "application/json", wantBody: sampleJSON,
			check: func(t *testing.T, uc *fakeRoomUC, resp *http.Response) {
				if loc := resp.Header.Get("Location"); loc != "/api/v1/rooms/5" {
					t.Errorf("Location = %q", loc)
				}
				if uc.gotCreate.Name != "Alpha" || uc.gotCreate.Capacity == nil || *uc.gotCreate.Capacity != 10 {
					t.Errorf("use case got %+v", uc.gotCreate)
				}
			},
		},
		{
			name: "create without capacity passes nil capacity", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":"Alpha"}`, uc: &fakeRoomUC{err: validation("capacity", "is required")},
			wantStatus: 422, wantCType: "application/problem+json",
			wantInBody: []string{`"field":"capacity"`, `"title":"Validation failed"`},
			check: func(t *testing.T, uc *fakeRoomUC, _ *http.Response) {
				if uc.gotCreate.Capacity != nil {
					t.Errorf("capacity = %v, want nil", *uc.gotCreate.Capacity)
				}
			},
		},
		{
			name: "create returns 400 on malformed JSON", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":`, uc: &fakeRoomUC{}, wantStatus: 400, wantCType: "application/problem+json",
			wantInBody: []string{`"title":"Bad Request"`},
		},
		{
			name: "create returns 400 on string capacity", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":"A","capacity":"ten"}`, uc: &fakeRoomUC{}, wantStatus: 400, wantCType: "application/problem+json",
		},
		{
			name: "create returns 400 on fractional capacity", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":"A","capacity":10.5}`, uc: &fakeRoomUC{}, wantStatus: 400, wantCType: "application/problem+json",
		},
		{
			name: "create returns 400 on unknown field", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":"A","capacity":1,"floor":3}`, uc: &fakeRoomUC{}, wantStatus: 400, wantCType: "application/problem+json",
		},
		{
			name: "create returns 409 when name taken", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":"Alpha","capacity":10}`, uc: &fakeRoomUC{err: domain.ErrRoomNameTaken},
			wantStatus: 409, wantCType: "application/problem+json",
			wantInBody: []string{`"type":"/problems/room-name-taken"`},
		},
		{
			name: "create returns 422 with all field errors", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":" ","capacity":0}`, uc: &fakeRoomUC{err: func() error {
				v := &domain.ValidationError{}
				v.Add("name", "is required")
				v.Add("capacity", "must be between 1 and 1000")
				return v
			}()},
			wantStatus: 422, wantCType: "application/problem+json",
			wantInBody: []string{`"field":"name"`, `"field":"capacity"`},
		},
		{
			name: "create hides unexpected error text with 500", method: http.MethodPost, path: "/api/v1/rooms",
			body: `{"name":"A","capacity":1}`, uc: &fakeRoomUC{err: errors.New("pq: secret dsn")},
			wantStatus: 500, wantCType: "application/problem+json",
			wantInBody: []string{`"title":"Internal Server Error"`},
		},
		{
			name: "get returns 200", method: http.MethodGet, path: "/api/v1/rooms/5",
			uc: &fakeRoomUC{room: sample}, wantStatus: 200, wantCType: "application/json", wantBody: sampleJSON,
			check: func(t *testing.T, uc *fakeRoomUC, _ *http.Response) {
				if uc.gotID != 5 {
					t.Errorf("id = %d", uc.gotID)
				}
			},
		},
		{
			name: "get returns 404 when missing", method: http.MethodGet, path: "/api/v1/rooms/99",
			uc: &fakeRoomUC{err: domain.ErrRoomNotFound}, wantStatus: 404, wantCType: "application/problem+json",
			wantInBody: []string{`"detail":"room not found"`},
		},
		{name: "get returns 400 for non-numeric id", method: http.MethodGet, path: "/api/v1/rooms/abc",
			uc: &fakeRoomUC{}, wantStatus: 400, wantCType: "application/problem+json", wantInBody: []string{`"field":"id"`}},
		{name: "get returns 400 for zero id", method: http.MethodGet, path: "/api/v1/rooms/0",
			uc: &fakeRoomUC{}, wantStatus: 400, wantCType: "application/problem+json"},
		{name: "get returns 400 for negative id", method: http.MethodGet, path: "/api/v1/rooms/-1",
			uc: &fakeRoomUC{}, wantStatus: 400, wantCType: "application/problem+json"},
		{name: "get returns 400 for overflow id", method: http.MethodGet, path: "/api/v1/rooms/99999999999999999999",
			uc: &fakeRoomUC{}, wantStatus: 400, wantCType: "application/problem+json"},
		{
			name: "list returns 200 with envelope", method: http.MethodGet, path: "/api/v1/rooms?page=2&page_size=1",
			uc:         &fakeRoomUC{list: room.ListOutput{Items: []domain.Room{sample}, Page: 2, PageSize: 1, Total: 5}},
			wantStatus: 200, wantCType: "application/json",
			wantBody: `{"data":[` + sampleJSON + `],"page":{"page":2,"page_size":1,"total":5}}`,
			check: func(t *testing.T, uc *fakeRoomUC, _ *http.Response) {
				if uc.gotList.Page == nil || *uc.gotList.Page != 2 || uc.gotList.PageSize == nil || *uc.gotList.PageSize != 1 {
					t.Errorf("use case got %+v", uc.gotList)
				}
			},
		},
		{
			name: "list passes nil paging when params absent", method: http.MethodGet, path: "/api/v1/rooms",
			uc:         &fakeRoomUC{list: room.ListOutput{Items: nil, Page: 1, PageSize: 20, Total: 0}},
			wantStatus: 200, wantCType: "application/json",
			wantBody: `{"data":[],"page":{"page":1,"page_size":20,"total":0}}`,
			check: func(t *testing.T, uc *fakeRoomUC, _ *http.Response) {
				if uc.gotList.Page != nil || uc.gotList.PageSize != nil {
					t.Errorf("want nil paging, got %+v", uc.gotList)
				}
			},
		},
		{
			name: "list returns empty data for page beyond end", method: http.MethodGet, path: "/api/v1/rooms?page=10000",
			uc:         &fakeRoomUC{list: room.ListOutput{Items: []domain.Room{}, Page: 10000, PageSize: 20, Total: 25}},
			wantStatus: 200, wantCType: "application/json",
			wantBody: `{"data":[],"page":{"page":10000,"page_size":20,"total":25}}`,
		},
		{name: "list returns 422 for non-numeric page", method: http.MethodGet, path: "/api/v1/rooms?page=abc",
			uc: &fakeRoomUC{}, wantStatus: 422, wantCType: "application/problem+json", wantInBody: []string{`"field":"page"`}},
		{name: "list returns 422 for page below 1", method: http.MethodGet, path: "/api/v1/rooms?page=0",
			uc: &fakeRoomUC{}, wantStatus: 422, wantCType: "application/problem+json"},
		{name: "list returns 422 for page above max", method: http.MethodGet, path: "/api/v1/rooms?page=10001",
			uc: &fakeRoomUC{}, wantStatus: 422, wantCType: "application/problem+json"},
		{name: "list returns 422 for page_size above 100", method: http.MethodGet, path: "/api/v1/rooms?page_size=101",
			uc: &fakeRoomUC{}, wantStatus: 422, wantCType: "application/problem+json", wantInBody: []string{`"field":"page_size"`}},
		{name: "list reports both bad params", method: http.MethodGet, path: "/api/v1/rooms?page=x&page_size=y",
			uc: &fakeRoomUC{}, wantStatus: 422, wantCType: "application/problem+json",
			wantInBody: []string{`"field":"page"`, `"field":"page_size"`}},
		{name: "list returns 422 from use case", method: http.MethodGet, path: "/api/v1/rooms",
			uc: &fakeRoomUC{err: validation("page", "bad")}, wantStatus: 422, wantCType: "application/problem+json"},
		{name: "list returns 503 when storage busy", method: http.MethodGet, path: "/api/v1/rooms",
			uc: &fakeRoomUC{err: domain.ErrBusy}, wantStatus: 503, wantCType: "application/problem+json",
			check: func(t *testing.T, _ *fakeRoomUC, resp *http.Response) {
				if ra := resp.Header.Get("Retry-After"); ra != "1" {
					t.Errorf("Retry-After = %q", ra)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := newHandlerApp(NewRoomHandler(tt.uc).Register)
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
			if tt.wantStatus == 500 && strings.Contains(body, "secret") {
				t.Errorf("internal error leaked: %s", body)
			}
			if tt.check != nil {
				tt.check(t, tt.uc, resp)
			}
		})
	}
}

// assertBodyTooLarge posts an oversized body through a real listener, because
// fasthttp rejects it while reading and app.Test cannot observe that response.
func assertBodyTooLarge(t *testing.T, register func(fiber.Router), path string) {
	t.Helper()
	testutil.CheckGoroutineLeak(t)
	app := newHandlerApp(register)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln) }()
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Errorf("shutdown: %v", err)
		}
	})
	resp := testutil.PostOversizedBody(t, ln.Addr().String(), path, 65*1024)
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("status = %d, want 413", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestRoomHandlerCreateBodyTooLarge(t *testing.T) {
	assertBodyTooLarge(t, NewRoomHandler(&fakeRoomUC{}).Register, "/api/v1/rooms")
}
