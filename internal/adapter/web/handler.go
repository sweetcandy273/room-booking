// Package web serves the embedded single-page UI (HTML, CSS and JS, no build step).
// It is a delivery adapter: it knows nothing about use cases, the page talks to /api/v1.
package web

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"path"

	"github.com/gofiber/fiber/v2"
)

//go:embed static
var staticFS embed.FS

// contentSecurityPolicy is strict on purpose: the UI has no inline script or style,
// no external origin, and cannot be framed.
const contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

// contentTypes is explicit so the result does not depend on the host mime database.
var contentTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
}

type asset struct {
	body        []byte
	contentType string
	etag        string
}

// Handler serves GET / and GET /static/*. Assets are read once at construction.
type Handler struct {
	assets map[string]asset // key: file name inside static/
}

// NewHandler loads the embedded assets. It panics only if the embedded tree is
// unreadable, which is a build-time defect rather than a runtime condition.
func NewHandler() *Handler {
	h := &Handler{assets: map[string]asset{}}
	entries, err := fs.ReadDir(staticFS, "static")
	if err != nil {
		panic("web: embedded static dir: " + err.Error())
	}
	for _, e := range entries {
		ct, ok := contentTypes[path.Ext(e.Name())]
		if e.IsDir() || !ok {
			continue
		}
		b, err := staticFS.ReadFile("static/" + e.Name())
		if err != nil {
			panic("web: read " + e.Name() + ": " + err.Error())
		}
		sum := sha256.Sum256(b)
		h.assets[e.Name()] = asset{body: b, contentType: ct, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
	}
	return h
}

// Register mounts the UI routes on r (the app root).
func (h *Handler) Register(r fiber.Router) {
	r.Get("/", h.serve("index.html"))
	r.Get("/static/:name", func(c *fiber.Ctx) error { return h.serve(c.Params("name"))(c) })
}

func (h *Handler) serve(name string) fiber.Handler {
	return func(c *fiber.Ctx) error {
		a, ok := h.assets[name]
		if !ok {
			return fiber.ErrNotFound
		}
		c.Set(fiber.HeaderContentType, a.contentType)
		// Files are not fingerprinted, so clients must revalidate (cheap 304 via ETag).
		c.Set(fiber.HeaderCacheControl, "no-cache")
		c.Set(fiber.HeaderContentSecurityPolicy, contentSecurityPolicy)
		c.Set(fiber.HeaderETag, a.etag)
		if c.Get(fiber.HeaderIfNoneMatch) == a.etag {
			return c.SendStatus(fiber.StatusNotModified)
		}
		return c.Send(a.body)
	}
}
