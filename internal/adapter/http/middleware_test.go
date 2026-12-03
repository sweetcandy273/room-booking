package http

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

func gzipBytes(t *testing.T, s string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// guardedApp mounts the three /api/v1 middleware in front of a probe handler.
func guardedApp(t *testing.T, timeout time.Duration) *fiber.App {
	t.Helper()
	app := newTestApp(t, nil)
	g := app.Group("/api/v1", RejectContentEncoding(), RequireJSON(), RequestTimeout(timeout))
	g.Post("/probe", func(c *fiber.Ctx) error {
		var p probe
		if err := DecodeJSON(c, &p); err != nil {
			return err
		}
		return c.JSON(p)
	})
	g.Get("/deadline", func(c *fiber.Ctx) error {
		d, ok := c.UserContext().Deadline()
		return c.JSON(fiber.Map{"has_deadline": ok, "remaining_ms": time.Until(d).Milliseconds()})
	})
	g.Get("/wait", func(c *fiber.Ctx) error {
		<-c.UserContext().Done()
		return c.UserContext().Err()
	})
	return app
}

func send(t *testing.T, app *fiber.App, method, target string, body []byte, headers map[string]string) (int, Problem, string, string) {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	var p Problem
	_ = json.Unmarshal(raw, &p)
	return resp.StatusCode, p, string(raw), resp.Header.Get("Content-Type")
}

// H-1: a compressed body must never be inflated: it is refused with 415.
func TestRejectContentEncoding(t *testing.T) {
	good := []byte(`{"name":"a"}`)
	tests := []struct {
		name     string
		body     []byte
		encoding string // "" = header absent
		want     int
	}{
		{"no header", good, "", 200},
		{"identity", good, "identity", 200},
		{"identity mixed case", good, "Identity", 200},
		{"gzip", gzipBytes(t, `{"name":"a"}`), "gzip", 415},
		{"nested gzip", gzipBytes(t, string(gzipBytes(t, `{"name":"a"}`))), "gzip, gzip", 415},
		{"identity then gzip", gzipBytes(t, `{"name":"a"}`), "identity, gzip", 415},
		{"deflate", good, "deflate", 415},
		{"brotli", good, "br", 415},
		{"zstd", good, "zstd", 415},
		{"unknown", good, "x-custom", 415},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := guardedApp(t, time.Second)
			h := map[string]string{"Content-Type": "application/json"}
			if tc.encoding != "" {
				h["Content-Encoding"] = tc.encoding
			}
			status, p, raw, ct := send(t, app, "POST", "/api/v1/probe", tc.body, h)
			if status != tc.want {
				t.Fatalf("status = %d, want %d (%s)", status, tc.want, raw)
			}
			if tc.want == 415 {
				if ct != "application/problem+json" || p.Status != 415 || p.Title != "Unsupported Media Type" {
					t.Errorf("not a 415 problem: ct=%q %+v", ct, p)
				}
			}
		})
	}
}

// H-1 defence in depth: even without the middleware, DecodeJSON reads the raw
// bytes (c.BodyRaw) and never decodes Content-Encoding itself.
func TestDecodeJSON_DoesNotInflateContentEncoding(t *testing.T) {
	app := newTestApp(t, nil)
	status, _, raw, _ := send(t, app, "POST", "/probe", gzipBytes(t, `{"name":"a"}`),
		map[string]string{"Content-Type": "application/json", "Content-Encoding": "gzip"})
	if status != 400 {
		t.Fatalf("status = %d, want 400 (compressed bytes are not JSON): %s", status, raw)
	}
}

func TestRequireJSON(t *testing.T) {
	body := []byte(`{"name":"a"}`)
	tests := []struct {
		name        string
		method      string
		contentType string
		want        int
	}{
		{"post application/json", "POST", "application/json", 200},
		{"post with utf-8 charset", "POST", "application/json; charset=utf-8", 200},
		{"post charset uppercase", "POST", "Application/JSON; charset=UTF-8", 200},
		{"post missing", "POST", "", 415},
		{"post text/plain", "POST", "text/plain", 415},
		{"post form", "POST", "application/x-www-form-urlencoded", 415},
		{"post json prefix lookalike", "POST", "application/jsonx", 415},
		{"post +json suffix is not accepted", "POST", "application/merge-patch+json", 415},
		{"post other charset", "POST", "application/json; charset=latin1", 415},
		{"post garbage", "POST", "application/json; ;;=", 415},
		{"get needs no content type", "GET", "", 200},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			app := guardedApp(t, time.Second)
			h := map[string]string{}
			if tc.contentType != "" {
				h["Content-Type"] = tc.contentType
			}
			target, b := "/api/v1/probe", body
			if tc.method == "GET" {
				target, b = "/api/v1/deadline", nil
			}
			status, p, raw, ct := send(t, app, tc.method, target, b, h)
			if status != tc.want {
				t.Fatalf("status = %d, want %d (%s)", status, tc.want, raw)
			}
			if tc.want == 415 && (ct != "application/problem+json" || p.Status != 415) {
				t.Errorf("not a 415 problem: ct=%q %+v", ct, p)
			}
		})
	}
}

func TestRequestTimeout_SetsDeadline(t *testing.T) {
	app := guardedApp(t, 2*time.Second)
	status, _, raw, _ := send(t, app, "GET", "/api/v1/deadline", nil, nil)
	if status != 200 {
		t.Fatalf("status = %d: %s", status, raw)
	}
	var got struct {
		Has bool  `json:"has_deadline"`
		Ms  int64 `json:"remaining_ms"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Has || got.Ms <= 0 || got.Ms > 2000 {
		t.Errorf("deadline = %+v, want within (0, 2000] ms", got)
	}
}

// M-1: a request that outlives the deadline ends as 503 busy, never 500.
func TestRequestTimeout_ExpiryIs503(t *testing.T) {
	app := guardedApp(t, 30*time.Millisecond)
	status, p, raw, _ := send(t, app, "GET", "/api/v1/wait", nil, nil)
	if status != 503 || p.Type != "/problems/busy" {
		t.Fatalf("status = %d, want 503 busy: %s", status, raw)
	}
}

func TestErrorHandler_DeadlineExceededIs503(t *testing.T) {
	app := newTestApp(t, nil)
	for _, kind := range []string{"deadline", "deadline-wrapped"} {
		resp, p, raw := do(t, app, "GET", "/fail?kind="+kind, "")
		if resp.StatusCode != 503 || p.Type != "/problems/busy" || resp.Header.Get("Retry-After") != "1" {
			t.Errorf("%s: status = %d %+v retry-after=%q (%s)", kind, resp.StatusCode, p, resp.Header.Get("Retry-After"), raw)
		}
		if strings.Contains(raw, "deadline") {
			t.Errorf("%s: body leaks internals: %s", kind, raw)
		}
	}
}
