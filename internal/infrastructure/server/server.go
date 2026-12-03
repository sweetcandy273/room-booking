// Package server builds the Fiber app: middleware, limits, probes and route mounting.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/helmet"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/fiber/v2/middleware/requestid"

	apphttp "example.com/roombooking/internal/adapter/http"
)

const (
	bodyLimit             = 64 * 1024
	readyTimeout          = time.Second
	defaultRequestTimeout = 5 * time.Second
)

// requestIDPattern is what a client-supplied X-Request-Id must look like to be
// echoed and logged; anything else is replaced by a generated id (log hygiene).
var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// Options tunes the server. The zero value is usable.
type Options struct {
	// RequestTimeout is the deadline of every /api/v1 request (0 = 5s).
	RequestTimeout time.Duration
	// RootRoutes are mounted at the app root (e.g. the web UI), without the /api/v1 guards.
	RootRoutes []Registrar
}

// Registrar mounts a feature's routes (implemented by the HTTP handlers).
type Registrar interface {
	Register(r fiber.Router)
}

// ReadyFunc reports whether the service can take traffic (e.g. pings the database).
type ReadyFunc func(ctx context.Context) error

// New creates the Fiber app with safe defaults. Feature routes are mounted under /api/v1,
// behind three guards: compressed bodies are refused (415), POST needs
// Content-Type application/json (415), and the request context gets a deadline.
// GET /healthz is liveness (no dependencies); GET /readyz is readiness (calls ready, 1 s budget).
func New(log *slog.Logger, opts Options, ready ReadyFunc, routes ...Registrar) *fiber.App {
	if opts.RequestTimeout <= 0 {
		opts.RequestTimeout = defaultRequestTimeout
	}
	app := fiber.New(fiber.Config{
		AppName:               "room-booking",
		DisableStartupMessage: true, // startup is logged by slog in main
		ErrorHandler:          apphttp.ErrorHandler(log),
		BodyLimit:             bodyLimit,
		ReadTimeout:           5 * time.Second,
		WriteTimeout:          10 * time.Second,
		IdleTimeout:           60 * time.Second,
	})
	app.Use(sanitizeRequestID)
	app.Use(requestid.New())
	app.Use(accessLog(log))
	app.Use(recover.New())
	app.Use(helmet.New())

	app.Get("/healthz", func(c *fiber.Ctx) error { return c.SendStatus(fiber.StatusNoContent) })
	app.Get("/readyz", func(c *fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.UserContext(), readyTimeout)
		defer cancel()
		if err := ready(ctx); err != nil {
			log.WarnContext(ctx, "not ready", "err", err)
			c.Set(fiber.HeaderRetryAfter, "1")
			return c.Status(http.StatusServiceUnavailable).JSON(apphttp.Problem{
				Type:   "about:blank",
				Title:  "Service Unavailable",
				Status: http.StatusServiceUnavailable,
			}, "application/problem+json")
		}
		return c.SendStatus(fiber.StatusNoContent)
	})

	for _, r := range opts.RootRoutes {
		r.Register(app)
	}

	v1 := app.Group("/api/v1",
		apphttp.RejectContentEncoding(),
		apphttp.RequireJSON(),
		apphttp.RequestTimeout(opts.RequestTimeout),
	)
	for _, r := range routes {
		r.Register(v1)
	}
	return app
}

// sanitizeRequestID drops a client X-Request-Id that is not a safe token, so the
// requestid middleware that runs next generates a fresh one.
func sanitizeRequestID(c *fiber.Ctx) error {
	if id := c.Get(fiber.HeaderXRequestID); id != "" && !requestIDPattern.MatchString(id) {
		c.Request().Header.Del(fiber.HeaderXRequestID)
	}
	return c.Next()
}

// accessLog writes one structured line per request (request_id, method, path, status,
// duration). Errors are rendered by the ErrorHandler first so the real status is logged.
// Query strings are not logged. Probe requests log at debug level.
func accessLog(log *slog.Logger) fiber.Handler {
	return func(c *fiber.Ctx) error {
		start := time.Now()
		chainErr := c.Next()
		if chainErr != nil {
			if err := c.App().ErrorHandler(c, chainErr); err != nil {
				// The error handler itself failed, so the response is already broken; the
				// SendStatus error is ignored because nothing more can be done for this request.
				_ = c.SendStatus(fiber.StatusInternalServerError)
			}
		}
		level := slog.LevelInfo
		if p := c.Path(); p == "/healthz" || p == "/readyz" {
			level = slog.LevelDebug
		}
		log.Log(c.UserContext(), level, "request",
			"request_id", c.GetRespHeader(fiber.HeaderXRequestID),
			"method", c.Method(),
			"path", c.Path(),
			"status", c.Response().StatusCode(),
			"duration_ms", time.Since(start).Milliseconds(),
		)
		return nil
	}
}
