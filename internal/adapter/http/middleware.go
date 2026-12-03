package http

import (
	"context"
	"mime"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
)

// RejectContentEncoding answers 415 when a request carries a Content-Encoding
// other than "identity". The API never accepts compressed bodies: inflating
// untrusted input has no post-decode size limit (decompression bomb), and no
// client of this API needs it.
func RejectContentEncoding() fiber.Handler {
	return func(c *fiber.Ctx) error {
		for _, v := range c.Request().Header.PeekAll(fiber.HeaderContentEncoding) {
			for _, token := range strings.Split(string(v), ",") {
				token = strings.TrimSpace(token)
				if token != "" && !strings.EqualFold(token, "identity") {
					return fiber.NewError(fiber.StatusUnsupportedMediaType,
						"Content-Encoding is not supported; send an uncompressed body")
				}
			}
		}
		return c.Next()
	}
}

// RequireJSON answers 415 to POST, PUT and PATCH requests whose Content-Type is
// not application/json (an optional "; charset=utf-8" is accepted).
func RequireJSON() fiber.Handler {
	return func(c *fiber.Ctx) error {
		switch c.Method() {
		case fiber.MethodPost, fiber.MethodPut, fiber.MethodPatch:
			if !isJSONContentType(c.Get(fiber.HeaderContentType)) {
				return fiber.NewError(fiber.StatusUnsupportedMediaType,
					"Content-Type must be application/json")
			}
		}
		return c.Next()
	}
}

func isJSONContentType(header string) bool {
	mt, params, err := mime.ParseMediaType(header)
	if err != nil || mt != "application/json" {
		return false
	}
	for k, v := range params {
		if k != "charset" || !strings.EqualFold(v, "utf-8") {
			return false
		}
	}
	return true
}

// RequestTimeout bounds every request below it: the user context handed to
// handlers (and from there to the database) expires after d. An expired
// deadline surfaces as context.DeadlineExceeded, which ErrorHandler maps to 503.
func RequestTimeout(d time.Duration) fiber.Handler {
	return func(c *fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.UserContext(), d)
		defer cancel()
		c.SetUserContext(ctx)
		return c.Next()
	}
}
