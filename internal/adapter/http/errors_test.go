package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"

	"example.com/roombooking/internal/domain"
	"example.com/roombooking/internal/testutil"
)

type probe struct {
	Name string `json:"name"`
	N    *int   `json:"n"`
}

func newTestApp(t *testing.T, logBuf *bytes.Buffer) *fiber.App {
	t.Helper()
	w := io.Discard
	if logBuf != nil {
		w = logBuf
	}
	log := slog.New(slog.NewTextHandler(w, nil))
	app := fiber.New(fiber.Config{ErrorHandler: ErrorHandler(log), BodyLimit: 64})
	app.Use(func(c *fiber.Ctx) error { // stands in for the requestid middleware
		c.Set(fiber.HeaderXRequestID, "rid-test-1")
		return c.Next()
	})
	app.Get("/fail", func(c *fiber.Ctx) error {
		switch c.Query("kind") {
		case "validation":
			v := &domain.ValidationError{}
			v.Add("name", "is required")
			v.Add("capacity", "must be between 1 and 1000")
			return fmt.Errorf("wrapped: %w", v)
		case "room-nf":
			return fmt.Errorf("repo: %w", domain.ErrRoomNotFound)
		case "booking-nf":
			return domain.ErrBookingNotFound
		case "name-taken":
			return domain.ErrRoomNameTaken
		case "overlap":
			return fmt.Errorf("repo: %w", domain.ErrBookingOverlap)
		case "ended":
			return domain.ErrBookingEnded
		case "mismatch":
			return domain.ErrBookerMismatch
		case "busy":
			return domain.ErrBusy
		case "deadline":
			return context.DeadlineExceeded
		case "deadline-wrapped":
			return fmt.Errorf("list bookings: %w", context.DeadlineExceeded)
		case "canceled":
			return context.Canceled
		case "canceled-wrapped":
			return fmt.Errorf("find room: %w", context.Canceled)
		case "conflict":
			return domain.ErrConflict
		case "fiber500":
			return fiber.NewError(500, "secret internals")
		default:
			return errors.New("pq: password authentication failed for user secretuser")
		}
	})
	app.Get("/rooms/:id", func(c *fiber.Ctx) error {
		id, err := ParseID(c)
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"id": id})
	})
	app.Post("/probe", func(c *fiber.Ctx) error {
		var p probe
		if err := DecodeJSON(c, &p); err != nil {
			return err
		}
		return c.JSON(p)
	})
	return app
}

func do(t *testing.T, app *fiber.App, method, target, body string) (*nethttp.Response, Problem, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var p Problem
	_ = json.Unmarshal(raw, &p)
	return resp, p, string(raw)
}

func TestErrorHandler_Mapping(t *testing.T) {
	tests := []struct {
		name       string
		kind       string
		wantStatus int
		wantType   string
		wantTitle  string
		wantDetail string
		wantFields int
		retryAfter string
	}{
		{"validation", "validation", 422, "about:blank", "Validation failed", "", 2, ""},
		{"room not found", "room-nf", 404, "about:blank", "Not Found", "room not found", 0, ""},
		{"booking not found", "booking-nf", 404, "about:blank", "Not Found", "booking not found", 0, ""},
		{"room name taken", "name-taken", 409, "/problems/room-name-taken", "Room name already exists", "", 0, ""},
		{"booking conflict", "overlap", 409, "/problems/booking-conflict", "Booking conflict",
			"the requested time overlaps an existing active booking in this room", 0, ""},
		{"booking ended", "ended", 409, "/problems/booking-ended", "Booking already ended", "", 0, ""},
		{"booker mismatch", "mismatch", 403, "/problems/booker-mismatch", "Booker name does not match", "", 0, ""},
		{"busy", "busy", 503, "/problems/busy", "Service busy, retry", "", 0, "1"},
		{"deadline", "deadline", 503, "/problems/busy", "Service busy, retry", "", 0, "1"},
		{"canceled", "canceled", 503, "/problems/busy", "Service busy, retry", "", 0, "1"},
		{"canceled wrapped", "canceled-wrapped", 503, "/problems/busy", "Service busy, retry", "", 0, "1"},
		{"generic conflict", "conflict", 409, "about:blank", "Conflict", "", 0, ""},
		{"unknown error", "other", 500, "about:blank", "Internal Server Error", "", 0, ""},
		{"fiber 500 message hidden", "fiber500", 500, "about:blank", "Internal Server Error", "", 0, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(t, nil)
			resp, p, raw := do(t, app, "GET", "/fail?kind="+tc.kind, "")
			if resp.StatusCode != tc.wantStatus || p.Status != tc.wantStatus {
				t.Fatalf("status = %d/%d, want %d (%s)", resp.StatusCode, p.Status, tc.wantStatus, raw)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
				t.Errorf("content-type = %q", ct)
			}
			if p.Type != tc.wantType || p.Title != tc.wantTitle || p.Detail != tc.wantDetail {
				t.Errorf("problem = %+v", p)
			}
			if len(p.Errors) != tc.wantFields {
				t.Errorf("errors = %+v, want %d", p.Errors, tc.wantFields)
			}
			if got := resp.Header.Get("Retry-After"); got != tc.retryAfter {
				t.Errorf("Retry-After = %q, want %q", got, tc.retryAfter)
			}
		})
	}
}

// N-2/N-3: busy, deadline and cancellation are logged at Warn (never Error) with
// distinct messages, and every handler log line carries the request id.
func TestErrorHandler_LogLevelsMessagesAndRequestID(t *testing.T) {
	tests := []struct {
		kind    string
		wantMsg string
		level   string
	}{
		{"busy", "storage busy", "WARN"},
		{"deadline", "request deadline exceeded", "WARN"},
		{"deadline-wrapped", "request deadline exceeded", "WARN"},
		{"canceled", "request canceled", "WARN"},
		{"canceled-wrapped", "request canceled", "WARN"},
		{"overlap", "booking conflict", "INFO"},
		{"other", "unhandled error", "ERROR"},
	}
	for _, tc := range tests {
		t.Run(tc.kind, func(t *testing.T) {
			var logs bytes.Buffer
			app := newTestApp(t, &logs)
			do(t, app, "GET", "/fail?kind="+tc.kind, "")
			out := logs.String()
			for _, want := range []string{"msg=\"" + tc.wantMsg + "\"", "level=" + tc.level, "request_id=rid-test-1"} {
				if !strings.Contains(out, want) {
					t.Errorf("log missing %s: %s", want, out)
				}
			}
			if tc.level != "ERROR" && strings.Contains(out, "level=ERROR") {
				t.Errorf("logged at error level: %s", out)
			}
		})
	}
}

func TestErrorHandler_5xxDoesNotLeak(t *testing.T) {
	var logs bytes.Buffer
	app := newTestApp(t, &logs)
	for _, kind := range []string{"other", "fiber500"} {
		_, _, raw := do(t, app, "GET", "/fail?kind="+kind, "")
		for _, s := range []string{"secretuser", "password", "pq:", "secret internals"} {
			if strings.Contains(raw, s) {
				t.Errorf("kind %s: body leaks %q: %s", kind, s, raw)
			}
		}
	}
	if !strings.Contains(logs.String(), "secretuser") {
		t.Errorf("error not logged server-side: %s", logs.String())
	}
}

func TestErrorHandler_ConflictDoesNotLeakBookers(t *testing.T) {
	app := newTestApp(t, nil)
	_, _, raw := do(t, app, "GET", "/fail?kind=overlap", "")
	if strings.Contains(raw, "booker") || strings.Contains(raw, `"id"`) {
		t.Errorf("conflict body leaks data: %s", raw)
	}
}

func TestErrorHandler_FiberErrors(t *testing.T) {
	testutil.CheckGoroutineLeak(t)
	t.Cleanup(nethttp.DefaultClient.CloseIdleConnections) // runs before the leak check
	app := newTestApp(t, nil)

	resp, p, _ := do(t, app, "GET", "/nope", "")
	if resp.StatusCode != 404 || p.Title != "Not Found" || p.Type != "about:blank" {
		t.Errorf("route 404: %d %+v", resp.StatusCode, p)
	}
	if resp.Header.Get("Content-Type") != "application/problem+json" {
		t.Errorf("content-type = %q", resp.Header.Get("Content-Type"))
	}

	resp, p, _ = do(t, app, "DELETE", "/probe", "")
	if resp.StatusCode != 405 || p.Status != 405 {
		t.Errorf("405: %d %+v", resp.StatusCode, p)
	}

	// AC 413 shape: fasthttp rejects the body while reading, so use a real listener
	// (app.Test cannot observe that response).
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
	big := `{"name":"` + strings.Repeat("a", 200) + `"}`
	r, err := nethttp.Post("http://"+ln.Addr().String()+"/probe", "application/json", strings.NewReader(big))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	var p413 Problem
	if err := json.NewDecoder(r.Body).Decode(&p413); err != nil {
		t.Fatal(err)
	}
	if r.StatusCode != 413 || p413.Status != 413 || p413.Title != "Request Entity Too Large" || p413.Type != "about:blank" {
		t.Errorf("413: %d %+v", r.StatusCode, p413)
	}
	if r.Header.Get("Content-Type") != "application/problem+json" {
		t.Errorf("413 content-type = %q", r.Header.Get("Content-Type"))
	}
}

func TestParseID(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		wantStatus int
	}{
		{"valid", "/rooms/42", 200},
		{"max int64", "/rooms/9223372036854775807", 200},
		{"zero", "/rooms/0", 400},
		{"negative", "/rooms/-1", 400},
		{"non numeric", "/rooms/abc", 400},
		{"float", "/rooms/1.5", 400},
		{"overflow", "/rooms/9223372036854775808", 400},
		{"plus sign", "/rooms/+5x", 400},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(t, nil)
			resp, p, raw := do(t, app, "GET", tc.path, "")
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, tc.wantStatus, raw)
			}
			if tc.wantStatus == 400 {
				if p.Title != "Bad Request" || p.Type != "about:blank" || p.Detail != "id must be a positive integer" {
					t.Errorf("problem = %+v", p)
				}
				if len(p.Errors) != 1 || p.Errors[0].Field != "id" || p.Errors[0].Message != "must be a positive integer" {
					t.Errorf("errors = %+v", p.Errors)
				}
			}
		})
	}
}

func TestDecodeJSON(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		wantStatus int
	}{
		{"ok", `{"name":"a","n":3}`, 200},
		{"malformed", `{"name":`, 400},
		{"empty body", ``, 400},
		{"unknown field", `{"name":"a","extra":1}`, 400},
		{"wrong type", `{"n":"ten"}`, 400},
		{"float for int", `{"n":10.5}`, 400},
		{"trailing data", `{"name":"a"}{"name":"b"}`, 400},
		{"not an object", `[1]`, 400},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := newTestApp(t, nil)
			resp, p, raw := do(t, app, "POST", "/probe", tc.body)
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", resp.StatusCode, tc.wantStatus, raw)
			}
			if tc.wantStatus == 400 && (p.Title != "Bad Request" || p.Detail == "") {
				t.Errorf("problem = %+v", p)
			}
		})
	}
}

func TestQueryHelpers(t *testing.T) {
	run := func(t *testing.T, target string, fn func(c *fiber.Ctx, v *domain.ValidationError)) *domain.ValidationError {
		t.Helper()
		app := fiber.New()
		v := &domain.ValidationError{}
		app.Get("/q", func(c *fiber.Ctx) error { fn(c, v); return c.SendStatus(204) })
		if _, err := app.Test(httptest.NewRequest("GET", target, nil), -1); err != nil {
			t.Fatal(err)
		}
		return v
	}

	t.Run("int default", func(t *testing.T) {
		var got int
		v := run(t, "/q", func(c *fiber.Ctx, v *domain.ValidationError) { got = QueryInt(c, v, "page", 1, 1, 10000) })
		if got != 1 || v.OrNil() != nil {
			t.Errorf("got %d, %v", got, v.OrNil())
		}
	})
	t.Run("int value", func(t *testing.T) {
		var got int
		_ = run(t, "/q?page_size=50", func(c *fiber.Ctx, v *domain.ValidationError) { got = QueryInt(c, v, "page_size", 20, 1, 100) })
		if got != 50 {
			t.Errorf("got %d", got)
		}
	})
	for _, raw := range []string{"0", "101", "abc", "", "1.5", "-3"} {
		t.Run("int invalid "+raw, func(t *testing.T) {
			v := run(t, "/q?page_size="+raw, func(c *fiber.Ctx, v *domain.ValidationError) { QueryInt(c, v, "page_size", 20, 1, 100) })
			if v.OrNil() == nil || v.Fields[0].Field != "page_size" {
				t.Errorf("want field error, got %+v", v.Fields)
			}
		})
	}
	t.Run("bool", func(t *testing.T) {
		tests := []struct {
			q    string
			want bool
			bad  bool
		}{{"", false, false}, {"?b=true", true, false}, {"?b=false", false, false}, {"?b=yes", false, true}, {"?b=", false, true}, {"?b=TRUE", false, true}}
		for _, tc := range tests {
			var got bool
			v := run(t, "/q"+tc.q, func(c *fiber.Ctx, v *domain.ValidationError) { got = QueryBool(c, v, "b", false) })
			if got != tc.want || (v.OrNil() != nil) != tc.bad {
				t.Errorf("%q: got %v bad=%v", tc.q, got, v.OrNil() != nil)
			}
		}
	})
	t.Run("optional string presence", func(t *testing.T) {
		var s string
		var ok bool
		_ = run(t, "/q?tz=", func(c *fiber.Ctx, v *domain.ValidationError) { s, ok = QueryString(c, "tz") })
		if !ok || s != "" {
			t.Errorf("explicit empty: %q %v", s, ok)
		}
		_ = run(t, "/q", func(c *fiber.Ctx, v *domain.ValidationError) { s, ok = QueryString(c, "tz") })
		if ok {
			t.Errorf("absent reported present")
		}
	})
}
