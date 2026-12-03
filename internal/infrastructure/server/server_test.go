package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"

	apphttp "example.com/roombooking/internal/adapter/http"
	"example.com/roombooking/internal/testutil"
)

type routes func(fiber.Router)

func (r routes) Register(g fiber.Router) { r(g) }

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func testApp(t *testing.T, log *slog.Logger, ready ReadyFunc) *fiber.App {
	t.Helper()
	return testAppWith(t, log, Options{}, ready)
}

func testAppWith(t *testing.T, log *slog.Logger, opts Options, ready ReadyFunc) *fiber.App {
	t.Helper()
	return New(log, opts, ready, routes(func(g fiber.Router) {
		g.Get("/ping", func(c *fiber.Ctx) error { return c.SendString("pong") })
		g.Get("/wait", func(c *fiber.Ctx) error {
			<-c.UserContext().Done()
			return c.UserContext().Err()
		})
		g.Post("/echo", func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
		g.Get("/boom", func(*fiber.Ctx) error { panic("secret internal detail") })
	}))
}

func do(t *testing.T, app *fiber.App, method, target, body string) (int, string, map[string][]string) {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestServer_Probes(t *testing.T) {
	tests := []struct {
		name           string
		path           string
		readyErr       error
		wantStatus     int
		wantReadyCalls int
	}{
		{"healthz does not touch the db", "/healthz", errors.New("db down"), 204, 0},
		{"readyz ok", "/readyz", nil, 204, 1},
		{"readyz db down", "/readyz", errors.New("dial tcp 10.0.0.1: refused"), 503, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			app := testApp(t, discard(), func(context.Context) error { calls++; return tt.readyErr })
			status, body, h := do(t, app, "GET", tt.path, "")
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %s)", status, tt.wantStatus, body)
			}
			if calls != tt.wantReadyCalls {
				t.Errorf("ready calls = %d, want %d", calls, tt.wantReadyCalls)
			}
			if status == 503 {
				if ct := h["Content-Type"][0]; ct != "application/problem+json" {
					t.Errorf("content-type = %q", ct)
				}
				var p apphttp.Problem
				if err := json.Unmarshal([]byte(body), &p); err != nil || p.Status != 503 {
					t.Errorf("bad problem body %q: %v", body, err)
				}
				if strings.Contains(body, "10.0.0.1") {
					t.Errorf("driver error leaked: %s", body)
				}
			}
		})
	}
}

func TestServer_Behaviour(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		body       string
		wantStatus int
		wantType   string // problem content type expected when non-empty
		notInBody  string
	}{
		{"mounted under /api/v1", "GET", "/api/v1/ping", "", 200, "", ""},
		{"unmounted prefix is 404 problem", "GET", "/ping", "", 404, "application/problem+json", ""},
		{"wrong method is 405 problem", "DELETE", "/api/v1/ping", "", 405, "application/problem+json", ""},
		{"panic is a 500 problem without details", "GET", "/api/v1/boom", "", 500, "application/problem+json", "secret internal detail"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := testApp(t, discard(), func(context.Context) error { return nil })
			status, body, h := do(t, app, tt.method, tt.path, tt.body)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body %.200s)", status, tt.wantStatus, body)
			}
			if tt.wantType != "" && h["Content-Type"][0] != tt.wantType {
				t.Errorf("content-type = %v, want %s", h["Content-Type"], tt.wantType)
			}
			if tt.notInBody != "" && strings.Contains(body, tt.notInBody) {
				t.Errorf("body leaks %q: %s", tt.notInBody, body)
			}
			if h["X-Request-Id"] == nil {
				t.Errorf("missing X-Request-Id header")
			}
			if got := h["X-Content-Type-Options"]; len(got) == 0 || got[0] != "nosniff" {
				t.Errorf("X-Content-Type-Options = %v, want nosniff", got)
			}
		})
	}
}

func TestServer_RequestIDIsHonouredAndLogged(t *testing.T) {
	var buf bytes.Buffer
	app := testApp(t, slog.New(slog.NewJSONHandler(&buf, nil)), func(context.Context) error { return nil })
	req := httptest.NewRequest("GET", "/api/v1/ping", nil)
	req.Header.Set("X-Request-Id", "req-123")
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("X-Request-Id"); got != "req-123" {
		t.Errorf("X-Request-Id = %q, want req-123", got)
	}
	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatalf("log line not JSON: %q: %v", buf.String(), err)
	}
	if rec["request_id"] != "req-123" || rec["status"] != float64(200) || rec["path"] != "/api/v1/ping" {
		t.Errorf("unexpected access log: %v", rec)
	}
}

func TestServer_AccessLogRecordsErrorStatus(t *testing.T) {
	var buf bytes.Buffer
	app := testApp(t, slog.New(slog.NewJSONHandler(&buf, nil)), func(context.Context) error { return nil })
	status, _, _ := do(t, app, "GET", "/api/v1/nope", "")
	if status != 404 {
		t.Fatalf("status = %d", status)
	}
	if !strings.Contains(buf.String(), `"status":404`) {
		t.Errorf("access log missing status 404: %s", buf.String())
	}
}

// fasthttp rejects an oversized body before app.Test can return a response, so
// this case goes through a real listener.
func TestServer_BodyOver64KBIs413Problem(t *testing.T) {
	testutil.CheckGoroutineLeak(t)
	t.Cleanup(http.DefaultClient.CloseIdleConnections) // runs before the leak check
	app := testApp(t, discard(), func(context.Context) error { return nil })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- app.Listener(ln) }()
	t.Cleanup(func() {
		if err := app.Shutdown(); err != nil {
			t.Errorf("shutdown: %v", err)
		}
		<-done
	})

	url := "http://" + ln.Addr().String() + "/api/v1/echo"
	resp := testutil.PostOversizedBody(t, ln.Addr().String(), "/api/v1/echo", 64*1024+1)
	if resp.StatusCode != 413 {
		t.Fatalf("status = %d, want 413", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("content-type = %q", ct)
	}

	resp2, err := http.Post(url, "application/json", strings.NewReader(strings.Repeat("x", 64*1024)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode != 200 {
		t.Errorf("64KB body status = %d, want 200", resp2.StatusCode)
	}
}

func postJSON(t *testing.T, app *fiber.App, target string, body []byte, headers map[string]string) (int, string, http.Header) {
	t.Helper()
	req := httptest.NewRequest("POST", target, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

// H-1 and M-3 at the server level: the guards are mounted on /api/v1.
func TestServer_RequestGuards(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	_, _ = zw.Write([]byte(`{"a":1}`))
	_ = zw.Close()

	tests := []struct {
		name    string
		body    []byte
		headers map[string]string
		want    int
	}{
		{"json ok", []byte(`{}`), map[string]string{"Content-Type": "application/json"}, 200},
		{"json with charset ok", []byte(`{}`), map[string]string{"Content-Type": "application/json; charset=utf-8"}, 200},
		{"gzip body is 415", gz.Bytes(), map[string]string{"Content-Type": "application/json", "Content-Encoding": "gzip"}, 415},
		{"no content type is 415", []byte(`{}`), nil, 415},
		{"text/plain is 415", []byte(`{}`), map[string]string{"Content-Type": "text/plain"}, 415},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := testApp(t, discard(), func(context.Context) error { return nil })
			status, body, h := postJSON(t, app, "/api/v1/echo", tt.body, tt.headers)
			if status != tt.want {
				t.Fatalf("status = %d, want %d (%s)", status, tt.want, body)
			}
			if tt.want == 415 && h.Get("Content-Type") != "application/problem+json" {
				t.Errorf("content-type = %q, want problem+json", h.Get("Content-Type"))
			}
		})
	}
}

// W-A: the Content-Type guard is a group middleware, so it runs before routing
// inside /api/v1. A POST with a non-JSON body gets 415 even when the path is not
// routed, or the route only exists for GET. Intentional: the guard is the first
// answer for any body-carrying request below the prefix (no 404/405 probing).
func TestServer_ContentTypeGuardRunsBeforeRouting(t *testing.T) {
	tests := []struct {
		name, target string
	}{
		{"unrouted path", "/api/v1/unknown"},
		{"GET-only route", "/api/v1/ping"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := testApp(t, discard(), func(context.Context) error { return nil })
			status, body, h := postJSON(t, app, tt.target, []byte(`x`), map[string]string{"Content-Type": "text/plain"})
			if status != 415 {
				t.Fatalf("status = %d, want 415 (%s)", status, body)
			}
			if h.Get("Content-Type") != "application/problem+json" {
				t.Errorf("content-type = %q, want problem+json", h.Get("Content-Type"))
			}
		})
	}
}

// M-1: the request deadline turns a stuck call into 503, not 500 or a hang.
func TestServer_RequestTimeoutIs503(t *testing.T) {
	app := testAppWith(t, discard(), Options{RequestTimeout: 40 * time.Millisecond}, func(context.Context) error { return nil })
	status, body, h := do(t, app, "GET", "/api/v1/wait", "")
	if status != 503 {
		t.Fatalf("status = %d, want 503: %s", status, body)
	}
	if h["Retry-After"] == nil {
		t.Errorf("missing Retry-After")
	}
}

// L-3: a client-supplied X-Request-Id is used only when it is a safe token.
func TestServer_RequestIDValidation(t *testing.T) {
	safe := regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	tests := []struct {
		name     string
		in       string
		wantKept bool
	}{
		{"simple", "req-123", true},
		{"all allowed chars", "aZ09._-", true},
		{"64 chars", strings.Repeat("a", 64), true},
		{"65 chars is replaced", strings.Repeat("a", 65), false},
		{"space is replaced", "req 123", false},
		{"log injection quote is replaced", `x"} {"level":"ERROR`, false},
		{"slash is replaced", "a/b", false},
		{"non ascii is replaced", "คำขอ", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			app := testApp(t, discard(), func(context.Context) error { return nil })
			req := httptest.NewRequest("GET", "/api/v1/ping", nil)
			req.Header.Set("X-Request-Id", tt.in)
			resp, err := app.Test(req, -1)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			got := resp.Header.Get("X-Request-Id")
			if tt.wantKept && got != tt.in {
				t.Errorf("X-Request-Id = %q, want it kept", got)
			}
			if !tt.wantKept && got == tt.in {
				t.Errorf("unsafe X-Request-Id %q was echoed", got)
			}
			if !safe.MatchString(got) {
				t.Errorf("response X-Request-Id %q does not match the safe pattern", got)
			}
		})
	}
}

func TestServer_RootRoutesAreUnguardedAndAPIUnchanged(t *testing.T) {
	testutil.CheckGoroutineLeak(t)
	ui := routes(func(r fiber.Router) {
		r.Get("/", func(c *fiber.Ctx) error {
			c.Set("Content-Security-Policy", "default-src 'self'")
			return c.SendString("ui")
		})
		r.Post("/form", func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
	})
	app := New(discard(), Options{RootRoutes: []Registrar{ui}}, func(context.Context) error { return nil },
		routes(func(g fiber.Router) {
			g.Get("/ping", func(c *fiber.Ctx) error { return c.SendString("pong") })
			g.Post("/echo", func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusOK) })
		}))

	tests := []struct {
		name, method, path string
		wantStatus         int
		wantCSP            bool
	}{
		{"root route served", "GET", "/", 200, true},
		{"root POST has no JSON guard", "POST", "/form", 200, false},
		{"api route still served without CSP", "GET", "/api/v1/ping", 200, false},
		{"api POST keeps JSON guard", "POST", "/api/v1/echo", 415, false},
		{"unknown path is 404", "GET", "/nope", 404, false},
		{"probe unchanged", "GET", "/healthz", 204, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body, h := do(t, app, tt.method, tt.path, "")
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d (%.100s)", status, tt.wantStatus, body)
			}
			if got := len(h["Content-Security-Policy"]) > 0 && h["Content-Security-Policy"][0] == "default-src 'self'"; got != tt.wantCSP {
				t.Errorf("UI CSP present = %v, want %v", got, tt.wantCSP)
			}
		})
	}
}
