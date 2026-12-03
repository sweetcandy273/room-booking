package web

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v2"

	"example.com/roombooking/internal/testutil"
)

const wantCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

func newApp(t *testing.T) *fiber.App {
	t.Helper()
	app := fiber.New()
	NewHandler().Register(app)
	return app
}

func get(t *testing.T, app *fiber.App, path string, hdr ...string) (int, string, map[string][]string) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

func TestHandler_Serves(t *testing.T) {
	testutil.CheckGoroutineLeak(t)
	tests := []struct {
		name       string
		path       string
		wantStatus int
		wantCT     string
		wantCache  string
		wantCSP    bool
		wantBody   string
	}{
		{"index", "/", 200, "text/html", "no-cache", true, "<!doctype html>"},
		{"index.html alias", "/static/index.html", 200, "text/html", "no-cache", true, "<!doctype html>"},
		{"js", "/static/app.js", 200, "text/javascript", "no-cache", true, "fetch"},
		{"css", "/static/app.css", 200, "text/css", "no-cache", true, "prefers-color-scheme"},
		{"missing", "/static/missing", 404, "", "", false, ""},
		{"traversal", "/static/../go.mod", 404, "", "", false, ""},
		{"directory", "/static/", 404, "", "", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status, body, h := get(t, newApp(t), tt.path)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", status, tt.wantStatus)
			}
			if tt.wantStatus != 200 {
				return
			}
			if ct := h["Content-Type"][0]; !strings.HasPrefix(ct, tt.wantCT) {
				t.Errorf("content-type = %q, want prefix %q", ct, tt.wantCT)
			}
			if cc := h["Cache-Control"]; len(cc) == 0 || cc[0] != tt.wantCache {
				t.Errorf("cache-control = %v", cc)
			}
			if csp := h["Content-Security-Policy"]; len(csp) == 0 || csp[0] != wantCSP {
				t.Errorf("csp = %v", csp)
			}
			if !strings.Contains(body, tt.wantBody) {
				t.Errorf("body missing %q", tt.wantBody)
			}
		})
	}
}

func TestHandler_IndexHasNoInlineCode(t *testing.T) {
	_, body, _ := get(t, newApp(t), "/")
	for _, bad := range []string{"<style", "onclick=", "style="} {
		if strings.Contains(body, bad) {
			t.Errorf("index.html contains %q, which a strict CSP blocks", bad)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Error("inline <script> found")
	}
	for _, ref := range []string{`/static/app.css`, `/static/app.js`} {
		if !strings.Contains(body, ref) {
			t.Errorf("index.html does not reference %s", ref)
		}
	}
}

func TestHandler_ETag(t *testing.T) {
	app := newApp(t)
	_, _, h := get(t, app, "/static/app.js")
	etag := h["Etag"]
	if len(etag) == 0 {
		t.Fatal("no ETag")
	}
	status, body, _ := get(t, app, "/static/app.js", "If-None-Match", etag[0])
	if status != 304 || body != "" {
		t.Errorf("conditional get = %d %q, want 304 empty", status, body)
	}
}

func TestHandler_OnlyGET(t *testing.T) {
	app := newApp(t)
	resp, err := app.Test(httptest.NewRequest("POST", "/", nil), -1)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 405 && resp.StatusCode != 404 {
		t.Errorf("POST / = %d", resp.StatusCode)
	}
}
